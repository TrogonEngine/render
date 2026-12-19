"""Cross-check returned GPU evidence against a trusted native test archive."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import struct
import zipfile
import zlib

import native


def require(condition, message):
    if not condition:
        raise ValueError(message)


def bundle(archive):
    with zipfile.ZipFile(archive) as z:
        require(len(z.infolist()) == 4 and z.getinfo("manifest.json").file_size <= 65536,
                "unexpected archive layout")
        manifest = json.loads(z.read("manifest.json"))
        target = manifest["target"]
        suffix = ".exe" if target == "windows-amd64" else ""
        files = {"native.py"} | {n + suffix for n in native.PACKAGES}
        require(target in native.TARGETS and set(manifest["files"]) == files
                and set(z.namelist()) == files | {"manifest.json"}, "invalid archive manifest")
        for name in files:
            require(0 < z.getinfo(name).file_size <= 512 << 20, f"invalid file size for {name}")
            with z.open(name) as f:
                actual = hashlib.file_digest(f, "sha256").hexdigest()
            require(actual == manifest["files"][name], f"archive checksum mismatch for {name}")
        return manifest


def evidence(path):
    require(not path.is_symlink() and path.is_file() and path.stat().st_size <= 4 << 20,
            f"expected a regular evidence file up to 4 MiB: {path.name}")
    return path.read_bytes()


def image_hash(data):
    # The Go parity test writes a non-interlaced 64 x 32 RGB or RGBA PNG.
    require(data.startswith(b"\x89PNG\r\n\x1a\n"), "invalid PNG")
    offset, channels, compressed = 8, 0, bytearray()
    while offset + 12 <= len(data):
        length, kind = struct.unpack_from(">I4s", data, offset)
        end = offset + 12 + length
        require(end <= len(data) and zlib.crc32(data[offset+4:end-4]) ==
                struct.unpack_from(">I", data, end-4)[0], "damaged PNG")
        chunk = data[offset+8:end-4]
        if kind == b"IHDR" and offset == 8 and length == 13:
            channels = {2: 3, 6: 4}.get(chunk[9], 0)
            require(channels and chunk[:9] == struct.pack(">IIB", 64, 32, 8)
                    and chunk[10:] == bytes(3), "unexpected PNG dimensions or format")
        elif kind == b"IDAT" and channels:
            compressed.extend(chunk)
        elif kind == b"IEND" and end == len(data) and length == 0 and compressed:
            size = 32 * (64 * channels + 1)
            decoder = zlib.decompressobj()
            rows = decoder.decompress(compressed, size + 1)
            require(len(rows) == size and decoder.eof and not decoder.unused_data
                    and max(rows[::64 * channels + 1]) <= 4, "invalid PNG rows")
            return hashlib.sha256(data).hexdigest()
        else:
            raise ValueError("unexpected parity PNG chunk")
        offset = end
    raise ValueError("incomplete PNG")


def check(archive, results, diagnostic=False):
    manifest = bundle(archive)
    target = manifest["target"]
    backend, prefix = native.TARGETS[target]
    report = json.loads(evidence(results / "report.json"))
    require(report["bundle"] == manifest, "report comes from a different test bundle")
    systems = {"windows-amd64": ("Windows-",), "linux-amd64": ("Linux-",),
               "darwin-arm64": ("macOS-", "Darwin-")}
    require(report["os"].startswith(systems[target]), "unexpected host OS")
    mode = "diagnostic" if diagnostic else "hardware parity"
    require(report["check"] == mode, f"expected a {mode} report")
    for key in native.PACKAGES:
        test = "Test" + prefix + key
        log = evidence(results / (key + ".log")).decode("utf-8").replace("\r\n", "\n")
        require(re.findall(r"^=== RUN +(.+)$", log, re.M) == [test]
                and re.findall(r"^--- (PASS|SKIP|FAIL): (\S+)", log, re.M) == [("PASS", test)]
                and log.rstrip().endswith("\nPASS") and log.count(" clamped=") == 1,
                f"incomplete or ambiguous result for {test}")
        device = native.identify(log, test, backend)
        require(device == report["device"], f"adapter mismatch in {key}")
    if not diagnostic:
        require(device["kind"] in {"integrated-gpu", "discrete-gpu"} and device["adapter"].strip()
                and not re.search("warp|basic render|llvmpipe|lavapipe|swiftshader",
                                  device["adapter"], re.I), "expected a physical GPU")
    images = {n: image_hash(evidence(results / n)) for n in ("wgsl.png", "spirv.png")}
    require(report["images"] == images and len(set(images.values())) == 1, "image mismatch")
    return {"check": mode, "target": target, "device": device, "archive_sha256": native.digest(archive)}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("archive", type=Path)
    parser.add_argument("results", type=Path)
    parser.add_argument("--diagnostic", action="store_true", help="check a diagnostic report only")
    args = parser.parse_args()
    try:
        print(json.dumps(check(args.archive, args.results, args.diagnostic), sort_keys=True))
    except (OSError, KeyError, ValueError, TypeError, AttributeError, zipfile.BadZipFile,
            RuntimeError, zlib.error) as err:
        raise SystemExit(f"invalid GPU evidence: {err}")
