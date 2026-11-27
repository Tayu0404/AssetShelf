// AssetShelf
// VRChat 向けに所有しているアセットを一覧で見せる Web ページを、
// KonoAsset の登録データから作り、Cloudflare Workers へ公開するローカルツール。外部ツールは不要。
package main

import (
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed admin.html
var adminHTML string

//go:embed site.html
var siteHTML string

var (
	appDir     = filepath.Join(os.Getenv("APPDATA"), "AssetShelf")
	configPath = filepath.Join(appDir, "config.json")
	siteDir    = filepath.Join(appDir, "site")
	// 旧名（KonoAsset Gift List）の設定。新しい設定がないときだけ引き継ぐ
	legacyConfigPath = filepath.Join(os.Getenv("APPDATA"), "KonoAssetGiftList", "config.json")
)

// 旧名の設定を新しい保存先へコピーする（旧ファイルは残す）。
// API トークンは同じ Windows ユーザーなら、そのまま復号できる。
func migrateLegacyConfig() (bool, error) {
	if _, err := os.Stat(configPath); err == nil {
		return false, nil
	}
	b, err := os.ReadFile(legacyConfigPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	var probe map[string]any
	if err := json.Unmarshal(b, &probe); err != nil {
		return false, fmt.Errorf("旧設定を読めません: %w", err)
	}
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		return false, err
	}
	return true, os.WriteFile(configPath, b, 0o600)
}

var Genres = []string{
	"アバター素体", "服", "髪", "アクセサリ", "ギミック",
	"テクスチャ・マテリアル", "モーション・アニメーション", "ツール・シェーダー", "ワールド", "その他",
}

var DefaultAutoHide = []string{"無料", "free"}

// Worker 名を空欄にしたときに使う名前
const DefaultWorkerName = "assetshelf"

// ---------- 設定 ----------

type Config struct {
	DataDir          string            `json:"dataDir"`
	Title            string            `json:"title"`
	WorkerName       string            `json:"workerName"`
	AccountID        string            `json:"accountId"`
	CustomDomain     string            `json:"customDomain"`       // 空なら独自ドメインを使わない
	HideWorkersDev   bool              `json:"hideWorkersDev"`     // 独自ドメインがあるとき workers.dev の URL を閉じる
	AttachedDomain   string            `json:"attachedDomain"`     // 前回このツールが割り当てた独自ドメイン
	Excluded         []string          `json:"excluded"`           // 手動で非公開
	Included         []string          `json:"included"`           // 自動非公開の対象だが手動で公開
	AutoHideKeywords []string          `json:"autoHideKeywords"`   // 商品名にあれば自動で非公開
	GenreOverride    map[string]string `json:"genreOverride"`      // アセットごとのジャンル
	CategoryGenre    map[string]string `json:"categoryGenre"`      // カテゴリ（種類|カテゴリ）ごとのジャンル
	TokenEnc         string            `json:"tokenEnc,omitempty"` // DPAPI で暗号化した API トークン
	LastURL          string            `json:"lastUrl"`
}

var (
	cfgMu sync.Mutex
	cfg   Config
)

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func detectDataDir() string {
	var pref struct {
		Data struct {
			DataDirPath string `json:"dataDirPath"`
		} `json:"data"`
	}
	if err := readJSON(filepath.Join(os.Getenv("LOCALAPPDATA"), "dev.konoasset.app", "preference.json"), &pref); err == nil && pref.Data.DataDirPath != "" {
		return pref.Data.DataDirPath
	}
	return filepath.Join(os.Getenv("USERPROFILE"), "Documents", "KonoAsset")
}

func loadConfig() Config {
	var c Config
	var raw map[string]json.RawMessage
	_ = readJSON(configPath, &c)
	_ = readJSON(configPath, &raw)
	if c.DataDir == "" {
		c.DataDir = detectDataDir()
	}
	if c.Title == "" {
		c.Title = "持っているアセット一覧"
	}
	if c.WorkerName == "" {
		c.WorkerName = DefaultWorkerName
	}
	if _, ok := raw["autoHideKeywords"]; !ok {
		c.AutoHideKeywords = append([]string{}, DefaultAutoHide...)
	}
	if c.Excluded == nil {
		c.Excluded = []string{}
	}
	if c.Included == nil {
		c.Included = []string{}
	}
	if c.AutoHideKeywords == nil {
		c.AutoHideKeywords = []string{}
	}
	if c.CategoryGenre == nil {
		c.CategoryGenre = map[string]string{}
	}
	if c.GenreOverride == nil {
		c.GenreOverride = map[string]string{}
	}
	return c
}

func saveConfig(c Config) error {
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := configPath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, configPath)
}

func (c Config) token() (string, error) {
	if c.TokenEnc == "" {
		return "", errors.New("Cloudflare の API トークンが保存されていません。")
	}
	enc, err := base64.StdEncoding.DecodeString(c.TokenEnc)
	if err != nil {
		return "", err
	}
	plain, err := unprotect(enc)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// ---------- KonoAsset データ ----------

type Asset struct {
	ID           string   `json:"id"`
	Type         string   `json:"type"`
	Name         string   `json:"name"`
	Creator      string   `json:"creator"`
	Category     string   `json:"category"`
	Image        string   `json:"image"`
	BoothItemID  int64    `json:"boothItemId"`
	Tags         []string `json:"tags"`
	Avatars      []string `json:"avatars"`
	CreatedAt    int64    `json:"createdAt"`
	Genre        string   `json:"genre"`
	DefaultGenre string   `json:"defaultGenre"` // 個別変更がないときのジャンル（カテゴリ対応表の結果）
	CatKey       string   `json:"catKey"`       // カテゴリ対応表のキー（種類|カテゴリ）
	BuiltinGenre string   `json:"builtinGenre"` // 組み込みの対応表によるジャンル
}

var assetFiles = []struct{ typ, file string }{
	{"avatar", "avatars.json"},
	{"avatarWearable", "avatarWearables.json"},
	{"worldObject", "worldObjects.json"},
	{"otherAsset", "otherAssets.json"},
}

type rawFile struct {
	Data []struct {
		ID          string   `json:"id"`
		Category    *string  `json:"category"`
		Avatars     []string `json:"supportedAvatars"`
		Description struct {
			Name          string   `json:"name"`
			Creator       string   `json:"creator"`
			ImageFilename *string  `json:"imageFilename"`
			Tags          []string `json:"tags"`
			BoothItemID   *int64   `json:"boothItemId"`
			CreatedAt     int64    `json:"createdAt"`
		} `json:"description"`
	} `json:"data"`
}

func loadAssets(dataDir string) ([]Asset, error) {
	var out []Asset
	found := 0
	for _, f := range assetFiles {
		var r rawFile
		if err := readJSON(filepath.Join(dataDir, "metadata", f.file), &r); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("%s を読めません: %w", f.file, err)
		}
		found++
		for _, x := range r.Data {
			if x.ID == "" {
				continue
			}
			a := Asset{
				ID:        x.ID,
				Type:      f.typ,
				Name:      x.Description.Name,
				Creator:   x.Description.Creator,
				Tags:      nonNil(x.Description.Tags),
				Avatars:   nonNil(x.Avatars),
				CreatedAt: x.Description.CreatedAt,
			}
			if x.Category != nil {
				a.Category = *x.Category
			}
			if x.Description.ImageFilename != nil {
				a.Image = *x.Description.ImageFilename
			}
			if x.Description.BoothItemID != nil && *x.Description.BoothItemID > 0 {
				a.BoothItemID = *x.Description.BoothItemID
			}
			out = append(out, a)
		}
	}
	if found == 0 {
		return nil, fmt.Errorf("KonoAsset のデータが見つかりません: %s", dataDir)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// ---------- ジャンル・非公開の判定 ----------

// 全角英数字・記号を半角に、全角スペースを半角に、大文字を小文字にそろえる。
// 管理画面（admin.html の fold）と同じ規則にしておくこと。
func normText(s string) string {
	return strings.ToLower(strings.Map(func(r rune) rune {
		switch {
		case r >= 0xFF01 && r <= 0xFF5E:
			return r - 0xFEE0
		case r == 0x3000:
			return ' '
		}
		return r
	}, s))
}

// 組み込みの対応表。よく使われるカテゴリ名をジャンルに割り当てる。
// README の「組み込みの対応表」と同じ内容にしておくこと。
var builtinCategories = map[string][]string{
	"服": {"衣装", "服", "洋服", "衣服", "トップス", "ボトムス", "ワンピース", "水着", "下着", "インナー",
		"靴", "シューズ", "靴下", "ソックス", "costume", "costumes", "outfit", "clothes", "clothing", "wear", "shoes"},
	"髪": {"髪", "髪型", "ヘア", "ヘアスタイル", "ウィッグ", "hair", "hairstyle"},
	"アクセサリ": {"アクセサリ", "アクセサリー", "装飾品", "小物", "小道具", "帽子", "メガネ", "眼鏡", "ピアス",
		"イヤリング", "ネックレス", "武器", "尻尾", "しっぽ", "耳", "ケモミミ", "ペット",
		"accessory", "accessories", "prop", "props", "pet", "pets"},
	"ギミック": {"ギミック", "システム", "gimmick", "system", "modular avatar"},
	"テクスチャ・マテリアル": {"テクスチャ", "マテリアル", "メイク", "ネイル", "瞳", "目", "アイ", "タトゥー",
		"texture", "textures", "material", "eye", "eyes"},
	"モーション・アニメーション": {"モーション", "アニメーション", "ポーズ", "表情", "エモート", "ダンス",
		"motion", "animation", "pose", "emote"},
	"ツール・シェーダー": {"ツール", "シェーダー", "エディタ拡張", "スクリプト",
		"tool", "tools", "shader", "shaders", "editor", "script"},
}

var categoryGenre = func() map[string]string {
	m := map[string]string{}
	for g, names := range builtinCategories {
		for _, k := range names {
			m[strings.TrimSpace(normText(k))] = g
		}
	}
	return m
}()

// カテゴリ対応表のキー。種類ごとに分ける（空欄のカテゴリが種類で意味が違うため）
func categoryKey(a Asset) string {
	return a.Type + "|" + strings.TrimSpace(normText(a.Category))
}

// 組み込みの対応表によるジャンル
func builtinGenre(a Asset) string {
	switch a.Type {
	case "avatar":
		return "アバター素体"
	case "worldObject":
		return "ワールド"
	}
	if g, ok := categoryGenre[strings.TrimSpace(normText(a.Category))]; ok {
		return g
	}
	if a.Type == "otherAsset" {
		return "ツール・シェーダー"
	}
	return "その他"
}

func isGenre(g string) bool {
	for _, x := range Genres {
		if x == g {
			return true
		}
	}
	return false
}

// 個別変更がないときのジャンル: 管理画面の対応表 → 組み込みの対応表
func defaultGenre(a Asset, c Config) string {
	if g := c.CategoryGenre[categoryKey(a)]; isGenre(g) {
		return g
	}
	return builtinGenre(a)
}

// ジャンル: アセットごとの変更 → 管理画面の対応表 → 組み込みの対応表
func genreOf(a Asset, c Config) string {
	if g := c.GenreOverride[a.ID]; isGenre(g) {
		return g
	}
	return defaultGenre(a, c)
}

type categoryInfo struct {
	Key      string `json:"key"`
	Type     string `json:"type"`
	Category string `json:"category"`
	Count    int    `json:"count"`
	Builtin  string `json:"builtin"`
	Genre    string `json:"genre"`
}

var typeOrder = map[string]int{"avatar": 0, "avatarWearable": 1, "worldObject": 2, "otherAsset": 3}

// データにあるカテゴリの一覧（管理画面の対応表用）
func listCategories(assets []Asset, c Config) []categoryInfo {
	idx := map[string]int{}
	out := []categoryInfo{}
	for _, a := range assets {
		k := categoryKey(a)
		if i, ok := idx[k]; ok {
			out[i].Count++
			continue
		}
		idx[k] = len(out)
		out = append(out, categoryInfo{Key: k, Type: a.Type, Category: strings.TrimSpace(a.Category),
			Count: 1, Builtin: builtinGenre(a), Genre: defaultGenre(a, c)})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if typeOrder[out[i].Type] != typeOrder[out[j].Type] {
			return typeOrder[out[i].Type] < typeOrder[out[j].Type]
		}
		return out[i].Count > out[j].Count
	})
	return out
}

func autoHideHit(name string, keywords []string) string {
	n := normText(name)
	for _, k := range keywords {
		if kk := strings.TrimSpace(normText(k)); kk != "" && strings.Contains(n, kk) {
			return k
		}
	}
	return ""
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func isHidden(a Asset, c Config) bool {
	if contains(c.Excluded, a.ID) {
		return true
	}
	if contains(c.Included, a.ID) {
		return false
	}
	return autoHideHit(a.Name, c.AutoHideKeywords) != ""
}

// ---------- サイト生成 ----------

var safeImage = regexp.MustCompile(`(?i)^[A-Za-z0-9._-]+\.(jpe?g|png|webp|gif)$`)

func imagePath(dataDir, file string) string {
	if !safeImage.MatchString(file) {
		return ""
	}
	return filepath.Join(dataDir, "images", file)
}

// 画像は中身から決まる名前なので、変わらない限り同じ URL。見る人のブラウザに長く保存させる。
const headersFile = "/*\n  X-Robots-Tag: noindex, nofollow\n  Referrer-Policy: no-referrer\n" +
	"/data.json\n  Cache-Control: no-cache\n" +
	"/img/*\n  Cache-Control: public, max-age=31536000, immutable\n"

// 画像の公開用ファイル名: 中身の SHA-256 の先頭16文字 + 拡張子
func imageName(content []byte, ext string) string {
	sum := sha256.Sum256(content)
	return "img/" + hex.EncodeToString(sum[:8]) + strings.ToLower(ext)
}

type siteItem struct {
	N string   `json:"n"`
	C string   `json:"c"`
	G string   `json:"g"`
	B *int64   `json:"b"`
	I *string  `json:"i"`
	T []string `json:"t"`
	A []string `json:"a"`
	D int64    `json:"d"`
}

func buildSite(c Config) (count, excluded int, err error) {
	assets, err := loadAssets(c.DataDir)
	if err != nil {
		return 0, 0, err
	}
	// 除外したアセットが残らないよう、毎回作り直す
	if err := os.RemoveAll(siteDir); err != nil {
		return 0, 0, err
	}
	if err := os.MkdirAll(filepath.Join(siteDir, "img"), 0o700); err != nil {
		return 0, 0, err
	}
	items := []siteItem{}
	for _, a := range assets {
		if isHidden(a, c) {
			excluded++
			continue
		}
		it := siteItem{N: a.Name, C: a.Creator, G: genreOf(a, c), T: a.Tags, A: a.Avatars, D: a.CreatedAt}
		if a.BoothItemID > 0 {
			id := a.BoothItemID
			it.B = &id
		}
		if src := imagePath(c.DataDir, a.Image); src != "" {
			if b, err := os.ReadFile(src); err == nil {
				rel := imageName(b, filepath.Ext(src))
				dst := filepath.Join(siteDir, filepath.FromSlash(rel))
				if _, err := os.Stat(dst); err != nil { // 同じ画像は1回だけ書く
					if err := os.WriteFile(dst, b, 0o600); err != nil {
						return 0, 0, err
					}
				}
				it.I = &rel
			}
		}
		items = append(items, it)
	}
	data, _ := json.Marshal(map[string]any{
		"title": c.Title, "updatedAt": time.Now().UnixMilli(), "genres": Genres, "items": items,
	})
	page := strings.ReplaceAll(siteHTML, "{{TITLE}}", html.EscapeString(c.Title))
	files := map[string]string{
		"index.html": page,
		"data.json":  string(data),
		"robots.txt": "User-agent: *\nDisallow: /\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(siteDir, name), []byte(body), 0o600); err != nil {
			return 0, 0, err
		}
	}
	return len(items), excluded, nil
}

// ---------- ローカル管理画面 ----------

var token = func() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}()

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func errJSON(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// 画面に返す設定（暗号化したトークンは返さない）
func publicConfig(c Config) map[string]any {
	return map[string]any{
		"dataDir": c.DataDir, "title": c.Title, "workerName": c.WorkerName, "accountId": c.AccountID,
		"customDomain": c.CustomDomain, "hideWorkersDev": c.HideWorkersDev, "attachedDomain": c.AttachedDomain,
		"excluded": c.Excluded, "included": c.Included, "autoHideKeywords": c.AutoHideKeywords,
		"genreOverride": c.GenreOverride, "categoryGenre": c.CategoryGenre,
		"lastUrl": c.LastURL, "hasToken": c.TokenEnc != "",
	}
}

func dedupe(in []string, maxLen, maxCount int) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if maxLen > 0 && len([]rune(s)) > maxLen {
			s = string([]rune(s)[:maxLen])
		}
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
		if maxCount > 0 && len(out) >= maxCount {
			break
		}
	}
	return out
}

func handler(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if strings.HasPrefix(p, "/preview/") {
		servePreview(w, r)
		return
	}
	// 他のサイトから操作されないよう、起動ごとの合言葉を確認する
	t := r.URL.Query().Get("t")
	if t == "" {
		t = r.Header.Get("X-Token")
	}
	if t != token {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	switch {
	case p == "/" && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, strings.Replace(adminHTML, "{{TOKEN}}", token, 1))

	case p == "/api/assets" && r.Method == http.MethodGet:
		cfgMu.Lock()
		c := cfg
		cfgMu.Unlock()
		assets, err := loadAssets(c.DataDir)
		if err != nil {
			writeJSON(w, 500, map[string]any{"config": publicConfig(c), "genres": Genres, "error": err.Error()})
			return
		}
		for i := range assets {
			assets[i].Genre = genreOf(assets[i], c)
			assets[i].DefaultGenre = defaultGenre(assets[i], c)
			assets[i].CatKey = categoryKey(assets[i])
			assets[i].BuiltinGenre = builtinGenre(assets[i])
		}
		writeJSON(w, 200, map[string]any{
			"config": publicConfig(c), "genres": Genres, "defaultAutoHide": DefaultAutoHide, "assets": assets,
			"categories": listCategories(assets, c),
		})

	case p == "/api/image" && r.Method == http.MethodGet:
		cfgMu.Lock()
		dir := cfg.DataDir
		cfgMu.Unlock()
		path := imagePath(dir, r.URL.Query().Get("f"))
		if path == "" {
			http.Error(w, "Bad request", 400)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFile(w, r, path)

	case p == "/api/config" && r.Method == http.MethodPost:
		if job.isRunning() {
			errJSON(w, 409, errors.New("公開中は変更できません。"))
			return
		}
		var body struct {
			Title            *string           `json:"title"`
			WorkerName       *string           `json:"workerName"`
			AccountID        *string           `json:"accountId"`
			CustomDomain     *string           `json:"customDomain"`
			HideWorkersDev   *bool             `json:"hideWorkersDev"`
			DataDir          *string           `json:"dataDir"`
			Excluded         []string          `json:"excluded"`
			Included         []string          `json:"included"`
			AutoHideKeywords []string          `json:"autoHideKeywords"`
			GenreOverride    map[string]string `json:"genreOverride"`
			CategoryGenre    map[string]string `json:"categoryGenre"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&body); err != nil {
			errJSON(w, 400, errors.New("bad request"))
			return
		}
		cfgMu.Lock()
		if body.Title != nil {
			if t := strings.TrimSpace(*body.Title); t != "" {
				cfg.Title = string([]rune(t)[:min(len([]rune(t)), 80)])
			}
		}
		if body.WorkerName != nil {
			cfg.WorkerName = strings.ToLower(strings.TrimSpace(*body.WorkerName))
			if cfg.WorkerName == "" {
				cfg.WorkerName = DefaultWorkerName
			}
		}
		if body.AccountID != nil {
			cfg.AccountID = strings.TrimSpace(*body.AccountID)
		}
		if body.CustomDomain != nil {
			cfg.CustomDomain = normalizeHostname(*body.CustomDomain)
		}
		if body.HideWorkersDev != nil {
			cfg.HideWorkersDev = *body.HideWorkersDev
		}
		if body.DataDir != nil && strings.TrimSpace(*body.DataDir) != "" {
			cfg.DataDir = strings.TrimSpace(*body.DataDir)
		}
		if body.Excluded != nil {
			cfg.Excluded = dedupe(body.Excluded, 0, 0)
		}
		if body.Included != nil {
			cfg.Included = dedupe(body.Included, 0, 0)
		}
		if body.AutoHideKeywords != nil {
			cfg.AutoHideKeywords = dedupe(body.AutoHideKeywords, 40, 50)
		}
		if body.GenreOverride != nil {
			m := map[string]string{}
			for k, v := range body.GenreOverride {
				if isGenre(v) {
					m[k] = v
				}
			}
			cfg.GenreOverride = m
		}
		if body.CategoryGenre != nil {
			m := map[string]string{}
			for k, v := range body.CategoryGenre {
				if isGenre(v) && strings.Contains(k, "|") && len(k) <= 200 {
					m[k] = v
				}
			}
			cfg.CategoryGenre = m
		}
		err := saveConfig(cfg)
		c := cfg
		cfgMu.Unlock()
		if err != nil {
			errJSON(w, 500, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "config": publicConfig(c)})

	case p == "/api/datadir" && r.Method == http.MethodGet:
		// 自動検出したフォルダと、指定フォルダの読み込み状態
		q := r.URL.Query().Get("dir")
		if q == "" {
			cfgMu.Lock()
			q = cfg.DataDir
			cfgMu.Unlock()
		}
		res := map[string]any{"detected": detectDataDir(), "dir": q}
		if assets, err := loadAssets(q); err != nil {
			res["error"] = err.Error()
		} else {
			res["count"] = len(assets)
		}
		writeJSON(w, 200, res)

	case p == "/api/pickdir" && r.Method == http.MethodPost:
		cfgMu.Lock()
		start := cfg.DataDir
		cfgMu.Unlock()
		dir, err := pickFolder(start)
		if err != nil {
			errJSON(w, 500, err)
			return
		}
		writeJSON(w, 200, map[string]any{"dir": dir})

	case p == "/api/token" && r.Method == http.MethodPost:
		var body struct {
			Token string `json:"token"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil {
			errJSON(w, 400, errors.New("bad request"))
			return
		}
		tk := strings.TrimSpace(body.Token)
		if tk == "" || len(tk) > 1024 || strings.ContainsAny(tk, " \r\n\t") {
			errJSON(w, 400, errors.New("API トークンの形式が正しくありません。"))
			return
		}
		enc, err := protect([]byte(tk))
		if err != nil {
			errJSON(w, 500, err)
			return
		}
		cfgMu.Lock()
		cfg.TokenEnc = base64.StdEncoding.EncodeToString(enc)
		err = saveConfig(cfg)
		cfgMu.Unlock()
		if err != nil {
			errJSON(w, 500, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})

	case p == "/api/token" && r.Method == http.MethodDelete:
		cfgMu.Lock()
		cfg.TokenEnc = ""
		err := saveConfig(cfg)
		cfgMu.Unlock()
		if err != nil {
			errJSON(w, 500, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})

	case p == "/api/build" && r.Method == http.MethodPost:
		if job.isRunning() {
			errJSON(w, 409, errors.New("公開中です。"))
			return
		}
		cfgMu.Lock()
		c := cfg
		cfgMu.Unlock()
		n, ex, err := buildSite(c)
		if err != nil {
			errJSON(w, 500, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "count": n, "excluded": ex})

	case p == "/api/deploy" && r.Method == http.MethodPost:
		if !job.start() {
			errJSON(w, 409, errors.New("公開中です。"))
			return
		}
		go deploy()
		writeJSON(w, 200, map[string]any{"ok": true})

	case p == "/api/job" && r.Method == http.MethodGet:
		writeJSON(w, 200, job.snapshot())

	case p == "/api/debuginfo" && r.Method == http.MethodGet:
		// 問題の報告に添付するデバッグ情報（機密は入れない）
		cfgMu.Lock()
		c := cfg
		cfgMu.Unlock()
		writeJSON(w, 200, map[string]any{
			"version": appVersion(), "text": debugInfo(c),
			"issueUrl": repoURL + "/issues/new?template=" + issueTemplate,
		})

	default:
		http.NotFound(w, r)
	}
}

func servePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", 405)
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, "/preview/")
	if rel == "" {
		rel = "index.html"
	}
	root, _ := filepath.Abs(siteDir)
	full, _ := filepath.Abs(filepath.Join(root, filepath.FromSlash(rel)))
	if !strings.HasPrefix(full, root+string(filepath.Separator)) {
		http.Error(w, "Forbidden", 403)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, full)
}

func startDetached(name string, args ...string) error {
	return exec.Command(name, args...).Start()
}

// Windows 標準のフォルダ選択ダイアログを開く（キャンセル時は空文字）
const pickFolderScript = `
Add-Type -AssemblyName System.Windows.Forms
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$d = New-Object System.Windows.Forms.FolderBrowserDialog
$d.Description = 'KonoAsset のデータフォルダ（metadata と images が入っているフォルダ）を選んでください'
$d.ShowNewFolderButton = $false
if ($env:KGL_START -and (Test-Path -LiteralPath $env:KGL_START)) { $d.SelectedPath = $env:KGL_START }
$owner = New-Object System.Windows.Forms.Form -Property @{ TopMost = $true }
if ($d.ShowDialog($owner) -eq [System.Windows.Forms.DialogResult]::OK) { $d.SelectedPath }
`

func pickFolder(start string) (string, error) {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-STA", "-Command", pickFolderScript)
	cmd.Env = append(os.Environ(), "KGL_START="+start)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("フォルダ選択の画面を開けませんでした: %w", err)
	}
	return strings.TrimSpace(strings.TrimPrefix(string(out), "\xef\xbb\xbf")), nil
}

func main() {
	migrated, merr := migrateLegacyConfig()
	cfg = loadConfig()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Println("起動できませんでした:", err)
		waitEnter()
		return
	}
	url := fmt.Sprintf("http://%s/?t=%s", ln.Addr().String(), token)
	fmt.Println("AssetShelf - VRChat 向け所有アセット一覧")
	if migrated {
		fmt.Println("以前の設定（KonoAsset Gift List）を引き継ぎました。")
	} else if merr != nil {
		fmt.Println("注意: 以前の設定を引き継げませんでした:", merr)
	}
	fmt.Println("管理画面:", url)
	fmt.Println("設定の保存先:", configPath)
	fmt.Println("終了するときは、このウィンドウを閉じてください。")
	noOpen := false
	for _, a := range os.Args[1:] {
		if a == "--no-open" {
			noOpen = true
		}
	}
	if !noOpen {
		openBrowser(url)
	}
	srv := &http.Server{Handler: http.HandlerFunc(handler), ReadHeaderTimeout: 10 * time.Second}
	if err := srv.Serve(ln); err != nil {
		fmt.Println("エラー:", err)
		waitEnter()
	}
}

func waitEnter() {
	fmt.Println("Enter キーで終了します。")
	_, _ = fmt.Scanln()
}
