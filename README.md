# AssetShelf

VRChat 向けに所有しているアセットを一覧で見せる Web ページを作り、Cloudflare Workers に公開するツールです。アセットの情報は KonoAsset の登録データから読み込みます。ギフトを贈ってくれる人に URL を渡して、だぶりを防ぐ用途などに使えます。

`AssetShelf.exe` だけで動きます。Node.js などは不要です。

## ダウンロード

[Releases](https://github.com/Tayu0404/AssetShelf/releases) から最新の `AssetShelf.exe` をダウンロードしてください（Windows 64bit 用）。

VRChat と KonoAsset の公式ツールではありません。

## 必要なもの

- KonoAsset（登録データを読むだけで、変更はしません）
- Cloudflare のアカウント（無料プランで使えます）と API トークン

## 使い方

1. `AssetShelf.exe` をダブルクリックします。黒いウィンドウが開き、ブラウザに管理画面が表示されます。
2. 公開したくないアセットの「公開」のチェックを外します。変更はその場で保存され、次回も引き継がれます。
3. 初回だけ、管理画面の「？ 公開方法のヘルプ」に沿って、Cloudflare の API トークンを作って保存します。
4. 必要なら「Worker 名」（最初は `assetshelf`）や「独自ドメイン」を入れて、「Cloudflare に公開」を押します。
5. 終わったら、黒いウィンドウを閉じます。

公開 URL は `https://（Worker 名）.（あなたの workers.dev サブドメイン）.workers.dev/` です。アセットを追加したら、もう一度「Cloudflare に公開」を押すと更新されます。

## KonoAsset のデータフォルダ

起動時に KonoAsset の設定から保存先を自動で探します（通常は `ドキュメント\KonoAsset`）。保存先を変えている場合は、管理画面の「KonoAsset のデータフォルダ」で指定してください。

- 「参照…」でフォルダを選べます。直接入力もできます。
- 「自動検出」で、KonoAsset の設定にある保存先に戻せます。
- 正しく読めると件数が、読めないとエラーが表示されます。

## 独自ドメイン（任意）

「独自ドメイン」欄が空なら `workers.dev` の URL で公開します。`gift.example.com` のように入れると、そのドメインでも公開します。

- 使えるのは Cloudflare で管理しているドメインだけです（ネームサーバーを Cloudflare に切り替えたもの）。ドメインそのもの（`example.com`）とサブドメインのどちらも使えます。
- API トークンに「ゾーン：読み取り」の権限と、対象ドメインのゾーン リソースが必要です。
- 「workers.dev の URL を閉じる」にチェックを入れると、独自ドメインだけで公開します。
- 欄を空にして公開し直すと、このツールが割り当てた独自ドメインは外れます。ダッシュボードで手動で割り当てたものには触れません。

## 自動で非公開にする語

商品名に「無料」「free」が入っているアセットは、最初から非公開になります。大文字・小文字、全角・半角の違いは無視します。

- 語は管理画面の「自動で非公開にする語」で増やしたり消したりできます。
- 自動で非公開になったものも、「公開」にチェックを入れれば個別に公開できます。

## 公開されるもの・されないもの

| 公開される | 公開されない |
|---|---|
| 商品名、ショップ名、ジャンル、サムネイル画像、BOOTH のリンク、タグと対応アバター（検索用） | 非公開にしたアセットのすべての情報、メモ、ファイルの中身、PC 内の保存場所、API トークン |

- URL を知っている人は誰でも見られます。検索エンジンには載らないように設定しています。
- 非公開にしたアセットは、ページのデータにも画像にも含めません。公開のたびに作り直します。

## ジャンル

| ジャンル | 元のカテゴリ |
|---|---|
| アバター素体 | アバター素体 |
| 服 | Costume |
| 髪 | Hair |
| アクセサリ | Accessory、Pets、Avater_Asset |
| ギミック | ギミック、Modular Avatar、Avater_Addon |
| テクスチャ・マテリアル | Texture、Material、Face |
| ツール・シェーダー | Tools、Shader、もちふぃった～、Avater、髪ピタ、その他アセット |
| ワールド | ワールドアセット |
| その他 | 上記以外 |

各アセットのジャンルは管理画面で変えられます。

## 保存場所

- 設定: `%APPDATA%\AssetShelf\config.json`
- API トークン: 上の設定ファイルに、Windows の機能（DPAPI）で暗号化して保存します。同じ Windows ユーザーでしか復号できません。
- 公開用に作ったページ: `%APPDATA%\AssetShelf\site`

## 以前の名前（KonoAsset Gift List）からの引き継ぎ

初めて起動したとき、`%APPDATA%\KonoAssetGiftList\config.json` があれば新しい保存先にコピーして引き継ぎます（非公開の一覧、自動で非公開にする語、ジャンルの変更、API トークンなど）。古いフォルダは残るので、不要になったら削除してください。

## ビルド方法

WSL（Ubuntu）に Go 1.26 以上を入れて（`sudo apt install golang-go`）、このフォルダで次を実行します。

```sh
sh build.sh
```

外部ライブラリは使わないので、ビルド時のネットワーク接続は不要です。

| ファイル | 内容 |
|---|---|
| `main.go` | 設定、KonoAsset データの読み込み、ページ作成、管理画面のサーバー |
| `cloudflare.go` | Cloudflare Workers への公開（公式の Direct Upload API） |
| `dpapi_windows.go` | API トークンの暗号化 |
| `stub_other.go` | Windows 以外でテストだけ動かすための代替 |
| `main_test.go` | テスト（`go test ./...` で実行） |
| `admin.html` | 管理画面 |
| `site.html` | 公開ページ |

## ライセンス

[MIT License](LICENSE)（Copyright (c) 2026 Tayu）
