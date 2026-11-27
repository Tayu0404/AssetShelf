package main

import (
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	t.Setenv("USERNAME", "taro")
	t.Setenv("USERPROFILE", `C:\Users\taro`)
	c := Config{
		AccountID: "0123456789abcdef0123456789abcdef", CustomDomain: "gift.example.com",
		WorkerName: "my-shelf", LastURL: "https://gift.example.com/", DataDir: `D:\Data\KonoAsset`,
	}
	in := strings.Join([]string{
		"HTTP 403: https://api.cloudflare.com/client/v4/accounts/0123456789abcdef0123456789abcdef/workers/scripts/my-shelf?x=1",
		"公開しました: https://gift.example.com/",
		"workers.dev の URL も使えます: https://my-shelf.someone.workers.dev/",
		`open D:\Data\KonoAsset\metadata\avatars.json: アクセスが拒否されました`,
		`open C:\Users\taro\AppData\Roaming\AssetShelf\config.json: x`,
		`open E:\Other\Secret Folder\x.json: x`,
		"連絡先 someone@example.com",
		"jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abcDEF123",
		"token AbCdEfGhIjKlMnOpQrStUvWxYz0123456789",
	}, "\n")
	out := redact(in, c)
	for _, leak := range []string{
		"0123456789abcdef", "gift.example.com", "my-shelf", "someone", "taro", `D:\Data`, "Other",
		"eyJ", "AbCdEfGh", "x=1",
	} {
		if strings.Contains(out, leak) {
			t.Errorf("redact leaked %q:\n%s", leak, out)
		}
	}
	// 調べるのに必要な部分は残す
	for _, keep := range []string{"HTTP 403", "https://api.cloudflare.com/client/v4/accounts/", "avatars.json", "アクセスが拒否されました"} {
		if !strings.Contains(out, keep) {
			t.Errorf("redact removed %q:\n%s", keep, out)
		}
	}
}

func TestDebugInfoHasNoSecrets(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("USERNAME", "taro")
	c := Config{
		DataDir: dir, AccountID: "0123456789abcdef0123456789abcdef", CustomDomain: "gift.example.com",
		WorkerName: "my-shelf", LastURL: "https://gift.example.com/", TokenEnc: "c2VjcmV0LXRva2VuLWJsb2I=",
		Excluded: []string{"id-1"}, AutoHideKeywords: []string{"秘密の語"},
	}
	job.start()
	job.logf("  %s  %s", "fedcba9876543210fedcba9876543210", "Taro's Account")
	job.logf("公開しました: %s", "https://gift.example.com/")
	job.mu.Lock()
	job.running = false
	job.mu.Unlock()

	out := debugInfo(c)
	for _, leak := range []string{
		"0123456789abcdef", "fedcba98", "Taro's", "gift.example.com", "my-shelf", "c2VjcmV0", "秘密の語", "id-1", dir,
	} {
		if strings.Contains(out, leak) {
			t.Errorf("debugInfo leaked %q:\n%s", leak, out)
		}
	}
	for _, keep := range []string{"AssetShelf:", "手動で非公開: 1", "独自ドメイン: あり", "公開しました: <伏せ字>"} {
		if !strings.Contains(out, keep) {
			t.Errorf("debugInfo missing %q:\n%s", keep, out)
		}
	}
}
