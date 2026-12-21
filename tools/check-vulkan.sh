#!/usr/bin/env bash
# Example: tools/check-vulkan.sh /usr/share/vulkan/icd.d/radeon_icd.x86_64.json 'AMD|Radeon'
# Use a single ICD, and verify the adapter opened by the renderer itself.
set -euo pipefail
if [[ $# != 2 || ! -r $1 || -z $2 ]]; then
  echo "usage: $0 ICD_FILE ADAPTER_REGEX" >&2
  exit 2
fi
export VK_DRIVER_FILES="$(realpath "$1")" GOD3_GFX_BACKEND=vulkan GOWORK=off
cd "$(dirname "$0")/.."
probe=$(go test -count=1 -v -tags trogon_rayquery -run '^TestVulkanBuiltinParity$' .) || { echo "$probe"; exit 1; }
echo "$probe"
if ! grep 'backend=vulkan' <<<"$probe" | grep -Eiq "adapter=\"[^\"]*($2)" || ! grep -q '^--- PASS: TestVulkanBuiltinParity ' <<<"$probe"; then
  echo "The selected renderer adapter does not match $2" >&2
  exit 1
fi
# Serialize packages to avoid competition for device memory.
results=$(go test -count=1 -p=1 -v -tags trogon_rayquery -run '^Test(Vulkan|NativeRay)' . ./dynamicgi ./dynamicgi/cmd/room) || { echo "$results"; exit 1; }
echo "$results"
for test in SceneMotionHistory SceneSparse CameraLODSecondaryPasses MixedTransparency PoseProcedural SkinProbeTree AutomaticRoom; do
  if ! grep -q "^--- PASS: TestVulkan$test " <<<"$results"; then
    echo "Required Vulkan case $test did not run" >&2
    exit 1
  fi
done
