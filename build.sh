#!/bin/sh
# WSL（Ubuntu）で実行すると、Windows 用の AssetShelf.exe を作る。
# 外部ライブラリは使わないので、ネットワーク接続は不要。
set -eu
cd "$(dirname "$0")"
export GOOS=windows GOARCH=amd64 CGO_ENABLED=0 GOFLAGS=-mod=mod GOTOOLCHAIN=local
go vet ./...
go build -trimpath -ldflags "-s -w" -o AssetShelf.exe .
echo "作成しました: $(pwd)/AssetShelf.exe"
