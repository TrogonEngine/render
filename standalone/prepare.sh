#!/usr/bin/env bash
# Reproduce the standalone vendor tree and compare it with the checkout.
# Install a new tree only when the checkout has none.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off
if [[ -L vendor || ( -e vendor && ! -d vendor ) ]]; then
  echo "Expected vendor to be a directory." >&2
  exit 1
fi
tmp=$(mktemp -d vendor.tmp.XXXXXXXX)
trap 'rm -rf -- "$tmp"' EXIT
go mod vendor -o "$tmp/vendor"
if [[ -d vendor ]]; then
  diff -qr "$tmp/vendor" vendor
  echo "Vendor tree matches go.mod and go.sum."
else
  mv "$tmp/vendor" vendor
fi
