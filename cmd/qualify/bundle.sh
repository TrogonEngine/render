#!/usr/bin/env bash
# Build a native suite that doesn't need a Go checkout on the target host.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
cd "$here/../.."
case "${1:-}" in
 windows) arch=amd64; ext=.exe ;;
 darwin) arch=arm64; ext= ;;
 linux) arch=amd64; ext= ;;
 *) echo 'Usage: bundle.sh windows|darwin|linux [output-directory]' >&2; exit 2 ;;
esac
out=${2:-$(mktemp -d)}
mkdir -p "$out"
out=$(cd "$out" && pwd)
tmp=$(mktemp -d)
trap 'rm -f -- "$tmp/render.test$ext" "$tmp/wgpu.test$ext" "$tmp/qualify$ext" "$tmp/trogon-$GOOS-$GOARCH.zip"; rmdir "$tmp"' EXIT
export GOOS="$1" GOARCH="$arch" CGO_ENABLED=0
go test -trimpath -ldflags="-s -w" -c -o "$tmp/render.test$ext" .
go test -trimpath -ldflags="-s -w" -c -o "$tmp/wgpu.test$ext" ./wgpu
go build -trimpath -ldflags="-s -w -X main.bundled=yes" -o "$tmp/qualify$ext" "$here/main.go"
name="trogon-$GOOS-$GOARCH.zip"
(cd "$tmp" && zip -q "$name" "qualify$ext" "render.test$ext" "wgpu.test$ext")
mv "$tmp/$name" "$out/$name"
echo "$out/$name"
