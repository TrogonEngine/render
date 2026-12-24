"""Build portable, offline diagnostics or run them on the target machine."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import subprocess
import tempfile
import zipfile

TARGETS = {
    "windows-amd64": ("dx12", "DX12"),
    "darwin-arm64": ("metal", "Metal"),
    "linux-amd64": ("vulkan", "Vulkan"),
}
ROOT = Path(__file__).resolve().parent
PACKAGES = {"BuiltinParity": ".", "CrossBitCount": "./wgpu"}


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def build(target, output):
    goos, arch = target.split("-")
    env = dict(os.environ, GOOS=goos, GOARCH=arch, CGO_ENABLED="0")
    exe = ".exe" if goos == "windows" else ""
    with tempfile.TemporaryDirectory() as tmp:
        files = [Path(__file__).resolve()]
        for name, package in PACKAGES.items():
            path = Path(tmp) / (name + exe)
            subprocess.run(["go", "test", "-c", "-trimpath", "-buildvcs=false",
                            "-o", path, package], cwd=ROOT.parent, env=env, check=True)
            files.append(path)
        manifest = {"target": target, "files": {f.name: digest(f) for f in files},
                    "go": subprocess.check_output(["go", "version"], cwd=ROOT.parent, text=True).strip()}
        with zipfile.ZipFile(output, "x") as z:
            for f in files:
                info = zipfile.ZipInfo(f.name)
                info.create_system = 3
                info.external_attr = 0o100755 << 16
                z.writestr(info, f.read_bytes(), compress_type=zipfile.ZIP_DEFLATED)
            z.writestr(zipfile.ZipInfo("manifest.json"), json.dumps(manifest, sort_keys=True))
    print(digest(output), output)


def identify(log, test, backend):
    if not re.search(r"^--- PASS: " + re.escape(test) + r" \(", log, re.M):
        raise ValueError(f"missing pass for {test}")
    match = re.search(r'backend=(\S+) type=(\S+) adapter=(".*?") driver=(".*?") clamped=', log)
    if not match or match[1] != backend:
        raise ValueError(f"no matching adapter for {test}")
    return dict(backend=backend, kind=match[2], adapter=json.loads(match[3]), driver=json.loads(match[4]))


def physical_device(gpu):
    return (gpu["kind"] in {"discrete-gpu", "integrated-gpu"} and bool(gpu["adapter"].strip()) and
            not re.search("paravirtual|virtual gpu|virtualbox|vmware|warp|basic render|llvmpipe|lavapipe|swiftshader",
                          gpu["adapter"], re.I))


def run(output, software):
    manifest = json.loads((ROOT / "manifest.json").read_text())
    target = manifest["target"]
    backend, prefix = TARGETS[target]
    goos, arch = target.split("-")
    machine = {"aarch64": "arm64", "x86_64": "amd64"}.get(platform.machine().lower(), platform.machine().lower())
    if (platform.system().lower(), machine) != (goos, arch):
        raise ValueError(f"expected {target} host")
    exe = ".exe" if goos == "windows" else ""
    names = {"native.py"} | {n + exe for n in PACKAGES}
    if set(manifest["files"]) != names or any(digest(ROOT / n) != manifest["files"][n] for n in names):
        raise ValueError("bundle contents differ from manifest")
    output.mkdir(parents=True, exist_ok=False)
    env = dict(os.environ, GOD3_GFX_BACKEND=backend, TROGON_PARITY_DIR=str(output.resolve()))
    adapters = []
    for key in PACKAGES:
        test = "Test" + prefix + key
        result = subprocess.run([ROOT / (key + exe), "-test.v", "-test.run=^" + test + "$",
                                 "-test.timeout=3m"], env=env, stdout=subprocess.PIPE,
                                stderr=subprocess.STDOUT, text=True, errors="replace", timeout=200)
        (output / (key + ".log")).write_text(result.stdout, encoding="utf-8")
        result.check_returncode()
        adapters.append(identify(result.stdout, test, backend))
    if adapters[0] != adapters[1]:
        raise ValueError("different adapters used for the two tests")
    gpu = adapters[0]
    if not software and not physical_device(gpu):
        raise ValueError("hardware check requires a physical GPU")
    images = {name: digest(output / name) for name in ("wgsl.png", "spirv.png")}
    if len(set(images.values())) != 1:
        raise ValueError("reference and native images differ")
    report = dict(bundle=manifest, os=platform.platform(), device=gpu, images=images,
                  check="diagnostic" if software else "hardware parity")
    (output / "report.json").write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    print(report["check"], gpu)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path)
    parser.add_argument("--build", choices=TARGETS)
    parser.add_argument("--diagnostic", action="store_true", help="accept software drivers for a diagnostic run")
    args = parser.parse_args()
    if args.build:
        build(args.build, args.output)
    else:
        run(args.output, args.diagnostic)
