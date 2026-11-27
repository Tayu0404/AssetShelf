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
	cases := map[string]string{
		"Costume": "服", "衣装": "服", "Ｈair": "髪", "アクセサリー": "アクセサリ", "Modular Avatar": "ギミック",
		"テクスチャ": "テクスチャ・マテリアル", "Motion": "モーション・アニメーション", "表情": "モーション・アニメーション",
		"Shader": "ツール・シェーダー", "": "その他", "知らないカテゴリ": "その他",
	}
	for cat, want := range cases {
		if got := builtinGenre(Asset{Type: "avatarWearable", Category: cat}); got != want {
			t.Errorf("builtinGenre(%q) = %s, want %s", cat, got, want)
		}
	}
	if got := builtinGenre(Asset{Type: "otherAsset", Category: "知らないカテゴリ"}); got != "ツール・シェーダー" {
		t.Errorf("otherAsset fallback = %s", got)
	}
}

// 同じカテゴリ名が 2 つのジャンルに入っていないこと、ジャンル名が一覧にあること
func TestBuiltinCategories(t *testing.T) {
	seen := map[string]string{}
	valid := map[string]bool{}
	for _, g := range Genres {
		valid[g] = true
	}
	for g, names := range builtinCategories {
		if !valid[g] {
			t.Errorf("unknown genre %q", g)
		}
		for _, n := range names {
			k := normText(n)
			if prev, ok := seen[k]; ok {
				t.Errorf("%q is in both %s and %s", n, prev, g)
			}
			seen[k] = g
		}
	}
}

func TestCategoryMapping(t *testing.T) {
	c := Config{
		CategoryGenre: map[string]string{"avatarWearable|my衣装": "服", "avatarWearable|": "服", "otherAsset|": "その他"},
		GenreOverride: map[string]string{"x": "髪"},
	}
	cases := []struct {
		a    Asset
		want string
	}{
		{Asset{ID: "1", Type: "avatarWearable", Category: "ＭＹ衣装"}, "服"},      // 全角・大文字でも同じカテゴリ
		{Asset{ID: "2", Type: "avatarWearable", Category: ""}, "服"},          // 空欄も紐づけられる
		{Asset{ID: "3", Type: "otherAsset", Category: ""}, "その他"},            // 種類ごとに別扱い
		{Asset{ID: "4", Type: "avatarWearable", Category: "Costume"}, "服"},   // 対応表になければ組み込み
		{Asset{ID: "x", Type: "avatarWearable", Category: "my衣装"}, "髪"},      // アセットごとの変更が最優先
		{Asset{ID: "5", Type: "avatarWearable", Category: "unknown"}, "その他"}, // どれにもなければその他
	}
	for _, tc := range cases {
		if got := genreOf(tc.a, c); got != tc.want {
			t.Errorf("genreOf(%+v) = %s, want %s", tc.a, got, tc.want)
		}
	}
	cats := listCategories([]Asset{
		{Type: "avatarWearable", Category: "Costume"}, {Type: "avatarWearable", Category: "costume"},
		{Type: "avatar"}, {Type: "otherAsset", Category: ""},
	}, c)
	if len(cats) != 3 || cats[0].Type != "avatar" || cats[1].Count != 2 || cats[2].Genre != "その他" {
		t.Errorf("listCategories = %+v", cats)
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
