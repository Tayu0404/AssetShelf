package main

import "testing"

// 期待値は、公式ドキュメントの Node.js の例と同じ計算で出したもの
func TestAssetHash(t *testing.T) {
	cases := []struct {
		content []byte
		path    string
		want    string
	}{
		{[]byte("<h1>hello</h1>"), "/index.html", "632526710f3c5cea871474ceab30ff6d"},
		{[]byte{0, 1, 2, 255}, "/img/1.jpg", "ea5d106a73084f9d717f0e41b71f7dec"},
		{[]byte("x"), "/.env", "5e21d86b709b6aa2d5fff6d7cfed56ab"},
		{[]byte("User-agent: *"), "/robots.txt", "b37008c658371587776747268e1ca7cc"},
	}
	for _, c := range cases {
		if got := assetHash(c.content, c.path); got != c.want {
			t.Errorf("assetHash(%q) = %s, want %s", c.path, got, c.want)
		}
	}
}

func TestNormText(t *testing.T) {
	if got := normText("ＦＲＥＥ　Ｈair"); got != "free hair" {
		t.Errorf("normText = %q", got)
	}
	if autoHideHit("【無料】ごろ寝システム", DefaultAutoHide) != "無料" {
		t.Error("無料 should hit")
	}
	if autoHideHit("♥ＦＲＥＥ♥Melty", DefaultAutoHide) != "free" {
		t.Error("full-width FREE should hit")
	}
	if autoHideHit("発売記念セール", DefaultAutoHide) != "" {
		t.Error("セール should not hit by default")
	}
}

func TestDefaultGenre(t *testing.T) {
	cases := map[string]string{"Costume": "服", "Ｈair": "髪", "もちふぃった～": "ツール・シェーダー", "Avater": "ツール・シェーダー", "": "その他"}
	for cat, want := range cases {
		if got := defaultGenre(Asset{Type: "avatarWearable", Category: cat}); got != want {
			t.Errorf("defaultGenre(%q) = %s, want %s", cat, got, want)
		}
	}
}

func TestImageName(t *testing.T) {
	a := imageName([]byte("same"), ".JPG")
	b := imageName([]byte("same"), ".jpg")
	c := imageName([]byte("other"), ".jpg")
	if a != b || a == c || len(a) != len("img/")+16+len(".jpg") {
		t.Errorf("imageName: %s %s %s", a, b, c)
	}
}

func TestNormalizeHostname(t *testing.T) {
	cases := map[string]string{
		"https://Gift.Example.com/path": "gift.example.com",
		" example.jp. ":                 "example.jp",
	}
	for in, want := range cases {
		if got := normalizeHostname(in); got != want {
			t.Errorf("normalizeHostname(%q) = %q, want %q", in, got, want)
		}
		if !hostnameRe.MatchString(want) {
			t.Errorf("hostnameRe should match %q", want)
		}
	}
	if hostnameRe.MatchString("localhost") || hostnameRe.MatchString("a..b.com") {
		t.Error("hostnameRe matched invalid host")
	}
}
