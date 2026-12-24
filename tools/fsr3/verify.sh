#!/usr/bin/env bash
# Run on an explicitly selected physical Vulkan device. Capture diagnostics
# outside Go's test process because the loader can report errors after PASS.
set -euo pipefail
cd "$(dirname "$0")/../.."
export TROGON_FSR3=$(realpath "${1:?pass the path of libtrogon_fsr3.so}")
test -f "$TROGON_FSR3"
case "${2:-both}" in
 both) unset TROGON_FSR3_UPSCALE_ONLY ;;
 upscale) export TROGON_FSR3_UPSCALE_ONLY=1 ;;
 *) echo "Use both or upscale" >&2; exit 2 ;;
esac
export CGO_ENABLED=0 GOD3_GFX_BACKEND=vulkan
export VK_INSTANCE_LAYERS=VK_LAYER_KHRONOS_validation VK_LAYER_VALIDATE_SYNC=1
vulkaninfo --summary 2>/dev/null | grep 'VK_LAYER_KHRONOS_validation'
log=$(mktemp)
trap 'rm -f "$log"' EXIT
go test -count=1 -v -run '^TestFidelityFXNative$' . 2>&1 | tee "$log"
grep -q '^--- PASS: TestFidelityFXNative ' "$log"
if grep -E 'Validation (Error|Warning)|VUID-|SYNC-HAZARD|--- SKIP' "$log"; then exit 1; fi
