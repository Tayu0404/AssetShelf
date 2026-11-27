#!/bin/sh
# Windows 用の AssetShelf.exe を作る（Linux、macOS、WSL、Git Bash で実行できる）。
# 外部ライブラリは使わないので、ネットワーク接続は不要。
# バージョンは git のタグから付ける（VERSION=v1.2.3 sh build.sh で指定もできる）。
set -eu
cd "$(dirname "$0")"
export GOOS=windows GOARCH=amd64 CGO_ENABLED=0 GOFLAGS=-mod=mod GOTOOLCHAIN=local
OUT=${OUT:-AssetShelf.exe}
VERSION=${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}
go vet ./...
go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$OUT" .
echo "作成しました: $(pwd)/$OUT（$VERSION）"
