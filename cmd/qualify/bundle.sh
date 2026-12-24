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
trap 'rm -f -- "$tmp/"*.test"$ext" "$tmp/qualify$ext" "$tmp/trogon-$GOOS-$GOARCH.zip"; rmdir "$tmp"' EXIT
export GOOS="$1" GOARCH="$arch" CGO_ENABLED=0 LC_ALL=C
if command -v sha256sum >/dev/null; then
  checksum=(sha256sum)
else
  checksum=(shasum -a 256)
fi
go test -trimpath -ldflags="-s -w" -c -o "$tmp/" . ./wgpu ./dynamicgi ./dynamicgi/cmd/room ./scene2d ./scenerender ./geometrypages ./virtualtexture
revision=${TROGON_REVISION:-$(git describe --long --always --dirty 2>/dev/null || echo unversioned)}
digest=$(cat "$tmp/"*.test"$ext" | "${checksum[@]}")
go build -trimpath -ldflags="-s -w -X main.bundled=yes -X main.revision=$revision -X main.testDigest=${digest%% *}" -o "$tmp/qualify$ext" ./cmd/qualify
name="trogon-$GOOS-$GOARCH.zip"
(cd "$tmp" && zip -q "$name" "qualify$ext" *.test"$ext")
mv "$tmp/$name" "$out/$name"
echo "$out/$name"
