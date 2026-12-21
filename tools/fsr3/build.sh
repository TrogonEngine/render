#!/usr/bin/env bash
# Build from a checked-out source dependency. No downloads or system installs.
set -euo pipefail
src=$(realpath "${1:?pass a UniversalScalers-Vulkan checkout and an output directory}")
out=$(realpath -m "${2:?missing output directory}")
here=$(cd "$(dirname "$0")" && pwd)
rev=35cc0a591a5d828b374d198f2c12801883043bed
if [[ $(git -C "$src" rev-parse HEAD) != "$rev" ]]; then
  echo "Expected UniversalScalers-Vulkan $rev" >&2
  exit 1
fi
cmake -S "$src" -B "$out" -DCMAKE_BUILD_TYPE=Release -DCMAKE_POSITION_INDEPENDENT_CODE=ON \
  -DUSVK_BUILD_TESTS=OFF -DUSVK_BUILD_PROBE=OFF -DUSVK_BUILD_DLSS_NR=OFF
cmake --build "$out" --target usvk_vulkan -j 4
c++ -std=c++20 -O2 -fPIC -fvisibility=hidden -shared -Wl,-z,defs -Wl,--wrap=vkCmdClearColorImage -Wl,--exclude-libs,ALL \
  -I"$src/include" "$here/provider.cpp" "$out/libusvk_vulkan.a" "$out/libusvk_catalog.a" \
  -lvulkan -pthread -o "$out/libtrogon_fsr3.so"
