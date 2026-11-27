package main

// 問題の報告に添付するデバッグ情報。
// GitHub の issue は誰でも見られるので、機密になりうる情報は入れない。
// 入れないもの: API トークン（暗号化したものも）、アカウント ID、Worker 名、独自ドメイン、
// 公開 URL、workers.dev のサブドメイン、アセット名、PC のユーザー名やフォルダの場所、メールアドレス。
// 件数や「設定あり／なし」だけを出し、エラー文とログは伏せ字にしてから入れる。

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

// リリース時に build.sh が -ldflags "-X main.version=..." で入れる
var version = "dev"

func appVersion() string {
	if strings.TrimSpace(version) == "" {
		return "dev"
	}
	return version
}

const (
	repoURL       = "https://github.com/Tayu0404/AssetShelf"
	issueTemplate = "bug_report.yml"
)

var (
	reEmail   = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	reJWT     = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`)
	reHex32   = regexp.MustCompile(`(?i)\b[0-9a-f]{32,}\b`)
	reLongKey = regexp.MustCompile(`[A-Za-z0-9_\-]{30,}`)
	reDevHost = regexp.MustCompile(`(?i)\b[a-z0-9-]+(\.[a-z0-9-]+)?\.workers\.dev\b`)
	reURL     = regexp.MustCompile(`(?i)https?://[^\s)」』）]+`)
	// ドライブ名の後のパスには ":" が入らないので、次の ":" か行末までをパスとみなす（空白入りのフォルダ名も含める）
	reWinPath = regexp.MustCompile(`(?i)\b[a-z]:\\[^:"'\r\n]*`)
	reFileExt = regexp.MustCompile(`(?i)^[A-Za-z0-9._-]+\.[a-z0-9]{1,5}$`)
	reUser    = regexp.MustCompile(`(?i)\\users\\[^\\\s"']+`)
)

// 伏せ字にする文字列（設定や環境から集めた、その人に固有の値）
func secretValues(c Config) []string {
	vals := []string{c.AccountID, c.CustomDomain, c.AttachedDomain, c.LastURL, token}
	if c.WorkerName != DefaultWorkerName {
		vals = append(vals, c.WorkerName)
	}
	for _, k := range []string{"USERNAME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "COMPUTERNAME", "USERDOMAIN"} {
		vals = append(vals, os.Getenv(k))
	}
	vals = append(vals, c.DataDir)
	out := []string{}
	for _, v := range vals {
		if v = strings.TrimSpace(v); len(v) >= 3 {
			out = append(out, v)
		}
	}
	// 長いものから置き換える（短い値が長い値の一部を先に壊さないように）
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

// エラー文やログから機密になりうる部分を伏せる
func redact(s string, c Config) string {
	for _, v := range secretValues(c) {
		s = replaceFold(s, v, "<伏せ字>")
	}
	s = reEmail.ReplaceAllString(s, "<メール>")
	s = reJWT.ReplaceAllString(s, "<伏せ字>")
	s = reHex32.ReplaceAllString(s, "<ID>")
	s = reDevHost.ReplaceAllString(s, "<伏せ字>.workers.dev")
	s = reURL.ReplaceAllStringFunc(s, func(u string) string {
		if strings.HasPrefix(strings.ToLower(u), "https://api.cloudflare.com/") {
			if i := strings.IndexAny(u, "?#"); i >= 0 {
				u = u[:i]
			}
			return u
		}
		return "<URL>"
	})
	s = reUser.ReplaceAllString(s, `\Users\<ユーザー>`)
	s = reWinPath.ReplaceAllStringFunc(s, func(p string) string {
		// ファイル名（avatars.json など）だけ残す。フォルダ名は個人の名前が入りうるので残さない
		p = strings.TrimRight(p, " ")
		name := p[strings.LastIndex(p, `\`)+1:]
		if reFileExt.MatchString(name) {
			return `<フォルダ>\` + name
		}
		return "<フォルダ>"
	})
	s = reLongKey.ReplaceAllString(s, "<伏せ字>")
	return s
}

// 大文字・小文字を区別せずに置き換える
func replaceFold(s, old, repl string) string {
	if old == "" {
		return s
	}
	lower, lo := strings.ToLower(s), strings.ToLower(old)
	var b strings.Builder
	for {
		i := strings.Index(lower, lo)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		b.WriteString(repl)
		s, lower = s[i+len(old):], lower[i+len(lo):]
	}
}

func yesNo(b bool) string {
	if b {
		return "あり"
	}
	return "なし"
}

func debugInfo(c Config) string {
	var b strings.Builder
	line := func(k string, v any) { fmt.Fprintf(&b, "%s: %v\n", k, v) }

	line("AssetShelf", appVersion())
	line("OS", osVersion()+" ("+runtime.GOOS+"/"+runtime.GOARCH+")")
	line("Go", runtime.Version())

	b.WriteString("\n[KonoAsset]\n")
	detected := detectDataDir()
	_, prefErr := os.Stat(filepath.Join(os.Getenv("LOCALAPPDATA"), "dev.konoasset.app", "preference.json"))
	line("KonoAsset の設定ファイル", yesNo(prefErr == nil))
	if strings.EqualFold(filepath.Clean(c.DataDir), filepath.Clean(detected)) {
		line("データフォルダ", "自動検出と同じ")
	} else {
		line("データフォルダ", "手動で指定")
	}
	assets, err := loadAssets(c.DataDir)
	if err != nil {
		line("読み込み", "失敗: "+redact(err.Error(), c))
	} else {
		byType := map[string]int{}
		noImage, missing := 0, 0
		for _, a := range assets {
			byType[a.Type]++
			if a.Image == "" {
				noImage++
			} else if p := imagePath(c.DataDir, a.Image); p == "" {
				missing++
			} else if _, err := os.Stat(p); err != nil {
				missing++
			}
		}
		line("読み込み", fmt.Sprintf("成功 %d 件（アバター素体 %d、アバター関連 %d、ワールド %d、その他 %d）",
			len(assets), byType["avatar"], byType["avatarWearable"], byType["worldObject"], byType["otherAsset"]))
		line("画像", fmt.Sprintf("なし %d 件、見つからない %d 件", noImage, missing))
		hidden := 0
		for _, a := range assets {
			if isHidden(a, c) {
				hidden++
			}
		}
		line("非公開になるもの", fmt.Sprintf("%d 件", hidden))
	}

	b.WriteString("\n[設定]\n")
	line("手動で非公開", len(c.Excluded))
	line("手動で公開", len(c.Included))
	kw := "既定のまま"
	if strings.Join(c.AutoHideKeywords, "\n") != strings.Join(DefaultAutoHide, "\n") {
		kw = fmt.Sprintf("変更あり（%d 語）", len(c.AutoHideKeywords))
	}
	line("自動で非公開にする語", kw)
	line("アセットごとのジャンル変更", len(c.GenreOverride))
	line("カテゴリとジャンルの対応", len(c.CategoryGenre))

	b.WriteString("\n[Cloudflare]\n")
	line("API トークン", yesNo(c.TokenEnc != ""))
	if c.TokenEnc != "" {
		if _, err := c.token(); err != nil {
			line("API トークンの復号", "失敗")
		} else {
			line("API トークンの復号", "成功")
		}
	}
	line("アカウント ID の入力", yesNo(c.AccountID != ""))
	if c.AccountID != "" {
		line("アカウント ID の形式", map[bool]string{true: "正しい", false: "正しくない"}[accountIDRe.MatchString(c.AccountID)])
	}
	wn := "既定（" + DefaultWorkerName + "）"
	if c.WorkerName != DefaultWorkerName {
		wn = "変更あり（形式: " + map[bool]string{true: "正しい", false: "正しくない"}[workerNameRe.MatchString(c.WorkerName)] + "）"
	}
	line("Worker 名", wn)
	line("独自ドメイン", yesNo(c.CustomDomain != ""))
	line("workers.dev の URL を閉じる", yesNo(c.HideWorkersDev))
	line("前回の公開", yesNo(c.LastURL != ""))

	b.WriteString("\n[公開用のページ]\n")
	if files, err := collectSite(); err != nil {
		line("状態", "未作成または読めない")
	} else {
		var size int64
		for _, f := range files {
			size += f.size
		}
		line("ファイル", fmt.Sprintf("%d 個、%.1f MB", len(files), float64(size)/(1<<20)))
	}

	b.WriteString("\n[直近の公開]\n")
	snap := job.snapshot()
	logs, _ := snap["log"].([]string)
	switch {
	case snap["running"] == true:
		line("状態", "実行中")
	case snap["error"] != "":
		line("状態", "失敗")
		line("エラー", redact(fmt.Sprint(snap["error"]), c))
	case len(logs) > 0:
		line("状態", "成功")
	default:
		line("状態", "この起動中は未実行")
	}
	// アカウント一覧（ID と名前）の行は入れない
	kept := []string{}
	for _, l := range logs {
		if strings.HasPrefix(l, "  ") {
			continue
		}
		kept = append(kept, redact(l, c))
	}
	if len(kept) > 15 {
		kept = kept[len(kept)-15:]
	}
	if len(kept) > 0 {
		b.WriteString("ログ（最後の 15 行まで）:\n")
		for _, l := range kept {
			b.WriteString("  " + l + "\n")
		}
	}
	return b.String()
}

func fmtVersion(major, minor, build uint32) string {
	return fmt.Sprintf("Windows %d.%d.%d", major, minor, build)
}
