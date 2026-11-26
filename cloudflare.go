package main

// Cloudflare Workers（静的アセット）への公開。
// 手順は公式の「Direct Uploads」に沿う:
//   https://developers.cloudflare.com/workers/static-assets/direct-upload/
//   1. ファイル一覧（manifest）を登録してアップロード用の JWT を受け取る
//   2. 指示されたファイルだけを送る
//   3. 完了 JWT を付けて Worker を公開し、workers.dev の URL を有効にする

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	apiBase           = "https://api.cloudflare.com/client/v4"
	compatibilityDate = "2026-11-01"
	workerModule      = "export default {\n  async fetch(request, env) {\n    return env.ASSETS.fetch(request);\n  },\n};\n"
)

var workerNameRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var accountIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ---------- 公開の進み具合 ----------

type jobState struct {
	mu      sync.Mutex
	running bool
	log     []string
	url     string
	err     string
}

var job jobState

func (j *jobState) start() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.running {
		return false
	}
	j.running, j.log, j.url, j.err = true, nil, "", ""
	return true
}

func (j *jobState) isRunning() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.running
}

func (j *jobState) logf(format string, a ...any) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.log = append(j.log, fmt.Sprintf(format, a...))
	if len(j.log) > 400 {
		j.log = j.log[len(j.log)-400:]
	}
}

func (j *jobState) snapshot() map[string]any {
	j.mu.Lock()
	defer j.mu.Unlock()
	return map[string]any{"running": j.running, "log": append([]string{}, j.log...), "url": j.url, "error": j.err}
}

// ---------- API 呼び出し ----------

var httpClient = &http.Client{Timeout: 5 * time.Minute}

type apiError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type apiResponse struct {
	Success  bool            `json:"success"`
	Errors   []apiError      `json:"errors"`
	Messages json.RawMessage `json:"messages"`
	Result   json.RawMessage `json:"result"`
}

func callAPI(method, url, bearer, contentType string, body io.Reader, out any) error {
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("Cloudflare に接続できません: %w", err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	var r apiResponse
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("Cloudflare の応答を読めません（HTTP %d）: %s", res.StatusCode, truncate(string(raw), 300))
	}
	if !r.Success || res.StatusCode >= 400 {
		msgs := []string{}
		for _, e := range r.Errors {
			msgs = append(msgs, fmt.Sprintf("[%d] %s", e.Code, e.Message))
		}
		if len(msgs) == 0 {
			msgs = append(msgs, truncate(string(raw), 300))
		}
		return &httpError{Status: res.StatusCode, Msg: strings.Join(msgs, " / ")}
	}
	if out != nil && len(r.Result) > 0 && string(r.Result) != "null" {
		if err := json.Unmarshal(r.Result, out); err != nil {
			return fmt.Errorf("Cloudflare の応答を読めません: %w", err)
		}
	}
	return nil
}

type httpError struct {
	Status int
	Msg    string
}

func (e *httpError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Status, e.Msg) }

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// ---------- ファイル一覧 ----------

type siteFile struct {
	path string // "/img/1.jpg"
	full string
	hash string
	size int64
}

// 公式ドキュメントの例と同じ: sha256(base64(中身) + 拡張子（ドットなし）) の先頭32文字
func assetHash(content []byte, rel string) string {
	ext := strings.TrimPrefix(path.Ext(rel), ".")
	if strings.HasPrefix(path.Base(rel), ".") && strings.Count(path.Base(rel), ".") == 1 {
		ext = "" // Node の extname と同じく、".env" のようなファイルは拡張子なし
	}
	sum := sha256.Sum256([]byte(base64.StdEncoding.EncodeToString(content) + ext))
	return hex.EncodeToString(sum[:])[:32]
}

func collectSite() ([]siteFile, error) {
	var files []siteFile
	err := filepath.WalkDir(siteDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(siteDir, p)
		if err != nil {
			return err
		}
		rel = "/" + filepath.ToSlash(rel)
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if len(b) > 25<<20 {
			return fmt.Errorf("%s が 25MB を超えています", rel)
		}
		files = append(files, siteFile{path: rel, full: p, hash: assetHash(b, rel), size: int64(len(b))})
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].path < files[j].path })
	return files, err
}

// ---------- 公開 ----------

func deploy() {
	defer func() {
		job.mu.Lock()
		job.running = false
		job.mu.Unlock()
	}()
	url, err := runDeploy()
	if err != nil {
		job.mu.Lock()
		job.err = err.Error()
		job.mu.Unlock()
		job.logf("エラー: %s", err)
		return
	}
	job.mu.Lock()
	job.url = url
	job.mu.Unlock()
}

func runDeploy() (string, error) {
	cfgMu.Lock()
	c := cfg
	cfgMu.Unlock()

	if !workerNameRe.MatchString(c.WorkerName) {
		return "", errors.New("Worker 名を、半角英小文字・数字・ハイフン（63文字まで、先頭と末尾はハイフン以外）で入力してください。")
	}
	tk, err := c.token()
	if err != nil {
		return "", err
	}

	job.logf("ページを作成しています…")
	n, ex, err := buildSite(c)
	if err != nil {
		return "", err
	}
	job.logf("%d 件を掲載（%d 件を非公開）", n, ex)

	// アカウント
	accountID := c.AccountID
	if accountID == "" {
		var accounts []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := callAPI("GET", apiBase+"/accounts?per_page=50", tk, "", nil, &accounts); err != nil {
			return "", fmt.Errorf("アカウントを取得できません。API トークンを確認してください（%w）", err)
		}
		switch len(accounts) {
		case 0:
			return "", errors.New("API トークンで使えるアカウントがありません。トークンの「アカウント リソース」を確認してください。")
		case 1:
			accountID = accounts[0].ID
		default:
			for _, a := range accounts {
				job.logf("  %s  %s", a.ID, a.Name)
			}
			return "", errors.New("使えるアカウントが複数あります。上の一覧から使う方のアカウント ID を「アカウント ID」欄に入れてください。")
		}
	}
	if !accountIDRe.MatchString(accountID) {
		return "", errors.New("アカウント ID の形式が正しくありません（半角英数字32文字）。")
	}
	acct := apiBase + "/accounts/" + accountID

	// workers.dev のサブドメイン（アカウントで最初に一度決める必要がある）
	var sub struct {
		Subdomain string `json:"subdomain"`
	}
	if err := callAPI("GET", acct+"/workers/subdomain", tk, "", nil, &sub); err != nil || sub.Subdomain == "" {
		if err == nil {
			err = errors.New("未設定")
		}
		return "", fmt.Errorf("workers.dev のサブドメインを取得できません。Cloudflare のダッシュボードで「Workers & Pages」を一度開き、サブドメインを決めてください（%w）", err)
	}

	// 1. ファイル一覧を登録
	files, err := collectSite()
	if err != nil {
		return "", err
	}
	manifest := map[string]map[string]any{}
	byHash := map[string]siteFile{}
	for _, f := range files {
		manifest[f.path] = map[string]any{"hash": f.hash, "size": f.size}
		byHash[f.hash] = f
	}
	mb, _ := json.Marshal(map[string]any{"manifest": manifest})
	var session struct {
		JWT     string     `json:"jwt"`
		Buckets [][]string `json:"buckets"`
	}
	job.logf("ファイル一覧を登録しています（%d 個）…", len(files))
	if err := callAPI("POST", acct+"/workers/scripts/"+c.WorkerName+"/assets-upload-session", tk,
		"application/json", bytes.NewReader(mb), &session); err != nil {
		return "", fmt.Errorf("アップロードを始められません: %w", err)
	}

	// 2. 必要なファイルだけ送る
	completion := session.JWT
	total := 0
	for _, b := range session.Buckets {
		total += len(b)
	}
	if total == 0 {
		job.logf("変更されたファイルはありません。")
	}
	sent := 0
	for i, bucket := range session.Buckets {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for _, h := range bucket {
			f, ok := byHash[h]
			if !ok {
				return "", fmt.Errorf("Cloudflare から不明なファイルを求められました: %s", h)
			}
			b, err := os.ReadFile(f.full)
			if err != nil {
				return "", err
			}
			ct := mime.TypeByExtension(path.Ext(f.path))
			if ct == "" {
				ct = "application/octet-stream"
			}
			hdr := textproto.MIMEHeader{}
			hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, h, h))
			hdr.Set("Content-Type", ct)
			pw, err := mw.CreatePart(hdr)
			if err != nil {
				return "", err
			}
			if _, err := io.WriteString(pw, base64.StdEncoding.EncodeToString(b)); err != nil {
				return "", err
			}
		}
		if err := mw.Close(); err != nil {
			return "", err
		}
		var up struct {
			JWT string `json:"jwt"`
		}
		if err := callAPI("POST", acct+"/workers/assets/upload?base64=true", session.JWT,
			mw.FormDataContentType(), &buf, &up); err != nil {
			return "", fmt.Errorf("ファイルを送れませんでした: %w", err)
		}
		sent += len(bucket)
		job.logf("ファイルを送信中… %d / %d（%d/%d 回目）", sent, total, i+1, len(session.Buckets))
		if up.JWT != "" {
			completion = up.JWT
		}
	}

	// 3. Worker を公開
	meta, _ := json.Marshal(map[string]any{
		"main_module":        "worker.js",
		"compatibility_date": compatibilityDate,
		"bindings":           []map[string]string{{"type": "assets", "name": "ASSETS"}},
		"assets": map[string]any{
			"jwt": completion,
			"config": map[string]any{
				"html_handling":      "auto-trailing-slash",
				"not_found_handling": "none",
				"_headers":           headersFile,
			},
		},
	})
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("metadata", string(meta)); err != nil {
		return "", err
	}
	hdr := textproto.MIMEHeader{}
	hdr.Set("Content-Disposition", `form-data; name="worker.js"; filename="worker.js"`)
	hdr.Set("Content-Type", "application/javascript+module")
	pw, err := mw.CreatePart(hdr)
	if err != nil {
		return "", err
	}
	_, _ = io.WriteString(pw, workerModule)
	_ = mw.Close()
	job.logf("Worker を公開しています…")
	if err := callAPI("PUT", acct+"/workers/scripts/"+c.WorkerName, tk, mw.FormDataContentType(), &buf, nil); err != nil {
		return "", fmt.Errorf("Worker を公開できませんでした: %w", err)
	}

	devURL := fmt.Sprintf("https://%s.%s.workers.dev/", c.WorkerName, sub.Subdomain)
	url := devURL
	attached := c.AttachedDomain

	// 独自ドメイン（任意）
	if c.CustomDomain != "" {
		if err := attachDomain(acct, accountID, tk, c.CustomDomain, c.WorkerName); err != nil {
			return "", err
		}
		attached = c.CustomDomain
		url = "https://" + c.CustomDomain + "/"
		job.logf("独自ドメイン %s に割り当てました。", c.CustomDomain)
	}
	// 前回このツールが割り当てた独自ドメインが不要になったら外す
	if c.AttachedDomain != "" && c.AttachedDomain != c.CustomDomain {
		if err := detachDomain(acct, tk, c.AttachedDomain, c.WorkerName); err != nil {
			job.logf("注意: 以前の独自ドメイン %s を外せませんでした（%s）。ダッシュボードで外してください。", c.AttachedDomain, err)
		} else {
			job.logf("以前の独自ドメイン %s を外しました。", c.AttachedDomain)
			attached = c.CustomDomain
		}
	}

	// workers.dev の URL（独自ドメインがあり「閉じる」設定なら無効にする）
	devOn := !(c.CustomDomain != "" && c.HideWorkersDev)
	eb, _ := json.Marshal(map[string]bool{"enabled": devOn, "previews_enabled": false})
	if err := callAPI("POST", acct+"/workers/scripts/"+c.WorkerName+"/subdomain", tk,
		"application/json", bytes.NewReader(eb), nil); err != nil {
		if devOn {
			job.logf("注意: workers.dev の URL を有効にできませんでした（%s）。ダッシュボードで Worker の「設定」→「ドメインとルート」から有効にしてください。", err)
		} else {
			job.logf("注意: workers.dev の URL を閉じられませんでした（%s）。", err)
		}
	} else if devOn && c.CustomDomain != "" {
		job.logf("workers.dev の URL も使えます: %s", devURL)
	}

	cfgMu.Lock()
	cfg.LastURL = url
	cfg.AttachedDomain = attached
	if cfg.AccountID == "" {
		cfg.AccountID = accountID
	}
	_ = saveConfig(cfg)
	cfgMu.Unlock()
	job.logf("公開しました: %s", url)
	job.logf("初回は反映まで数分かかることがあります（独自ドメインは証明書の発行に十数分かかる場合があります）。")
	return url, nil
}

// ---------- 独自ドメイン ----------

var hostnameRe = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)

// 入力された URL やドメインから、ホスト名だけを取り出す
func normalizeHostname(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSuffix(s, ".")
}

// ホスト名を含むゾーン（Cloudflare で管理しているドメイン）を探す
func findZone(accountID, tk, host string) (id, name string, err error) {
	labels := strings.Split(host, ".")
	for i := 0; i < len(labels)-1; i++ {
		cand := strings.Join(labels[i:], ".")
		var zones []struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Status string `json:"status"`
		}
		q := apiBase + "/zones?name=" + cand + "&account.id=" + accountID
		if err := callAPI("GET", q, tk, "", nil, &zones); err != nil {
			return "", "", err
		}
		for _, z := range zones {
			if z.Name == cand {
				if z.Status != "active" {
					return "", "", fmt.Errorf("ドメイン %s は Cloudflare 上で有効になっていません（状態: %s）。ネームサーバーの切り替えが終わるまで待ってください。", z.Name, z.Status)
				}
				return z.ID, z.Name, nil
			}
		}
	}
	return "", "", fmt.Errorf("ドメイン %s は、この Cloudflare アカウントで管理されていません。独自ドメインを使うには、そのドメインを Cloudflare に追加し、ネームサーバーを Cloudflare に切り替える必要があります（ヘルプ参照）。", host)
}

func attachDomain(acct, accountID, tk, host, worker string) error {
	if !hostnameRe.MatchString(host) {
		return fmt.Errorf("独自ドメイン「%s」の形式が正しくありません（例: gift.example.com）。", host)
	}
	body := map[string]any{"hostname": host, "service": worker, "enabled": true}
	zoneID, zoneName, err := findZone(accountID, tk, host)
	var he *httpError
	switch {
	case err == nil:
		body["zone_id"], body["zone_name"] = zoneID, zoneName
	case errors.As(err, &he) && (he.Status == 401 || he.Status == 403):
		// ゾーンを読む権限がないときは、ホスト名だけで割り当てを試す
		job.logf("注意: ドメインの一覧を読めませんでした（API トークンに「ゾーン：読み取り」がない可能性）。ホスト名だけで割り当てを試します。")
	default:
		return err
	}
	b, _ := json.Marshal(body)
	if err := callAPI("PUT", acct+"/workers/domains", tk, "application/json", bytes.NewReader(b), nil); err != nil {
		return fmt.Errorf("独自ドメイン %s を割り当てられませんでした。同じ名前の DNS レコード（CNAME など）が既にある場合は、ダッシュボードで削除してから再度公開してください（%w）", host, err)
	}
	return nil
}

func detachDomain(acct, tk, host, worker string) error {
	var domains []struct {
		ID       string `json:"id"`
		Hostname string `json:"hostname"`
		Service  string `json:"service"`
	}
	if err := callAPI("GET", acct+"/workers/domains?hostname="+host, tk, "", nil, &domains); err != nil {
		return err
	}
	for _, d := range domains {
		if d.Hostname == host && d.Service == worker {
			if err := callAPI("DELETE", acct+"/workers/domains/"+d.ID, tk, "", nil, nil); err != nil {
				return err
			}
		}
	}
	return nil
}
