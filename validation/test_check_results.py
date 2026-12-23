import base64
import hashlib
import json
from pathlib import Path
import tempfile
import unittest
import zipfile

import check_results
import native


# Reference triangle from the 64 x 32 Vulkan builtin parity test.
TRIANGLE = base64.b64decode(
    "iVBORw0KGgoAAAANSUhEUgAAAEAAAAAgCAIAAAAt/+nTAAAAbUlEQVR4nOzSsQ3AQAhDUeT950SMkSa3"
    "Qewc0nflDj0Z1fIAAAAAAAAAAF7AzJy6E1BV3X3qToCk8A4fA/K/ZAEkDS5AzGAEZAxeQMBgB7gNCYDV"
    "EAL4DDmAyRAF+HZYHP1zFgAAAAAAXAJ4BgByYCOXY4IujAAAAABJRU5ErkJggg==")


class ReturnedEvidence(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.archive = self.root / "native.zip"

    def fixture(self, target="windows-amd64", adapter="Test GPU", changed=False):
        backend, prefix = native.TARGETS[target]
        windows = target.startswith("windows")
        system = {"linux-amd64": "Linux", "darwin-arm64": "macOS", "windows-amd64": "Windows"}[target]
        names = ["native.py"] + [name + (".exe" if windows else "") for name in native.PACKAGES]
        bundle = {"target": target, "go": "go version test",
                  "files": {n: hashlib.sha256(n.encode()).hexdigest() for n in names}}
        with zipfile.ZipFile(self.archive, "w") as z:
            z.writestr("manifest.json", json.dumps(bundle))
            for n in names:
                z.writestr(n, n if not changed else "changed")
        for key in native.PACKAGES:
            test = "Test" + prefix + key
            output = (f"=== RUN   {test}\n"
                      f' backend={backend} type=discrete-gpu adapter="{adapter}" driver="D" clamped=0\n'
                      f"--- PASS: {test} (1.03s)\nPASS\n")
            (self.root / (key + ".log")).write_text(output, newline="\r\n" if windows else "\n")
        for name in ("spirv.png", "wgsl.png"):
            (self.root / name).write_bytes(TRIANGLE)
        report = {"bundle": bundle, "device": native.identify(output, test, backend),
                  "check": "hardware parity", "os": system + "-test",
                  "images": {n: native.digest(self.root / n) for n in ("spirv.png", "wgsl.png")}}
        (self.root / "report.json").write_text(json.dumps(report))

    def test_targets(self):
        for target in native.TARGETS:
            with self.subTest(target=target):
                self.fixture(target)
                self.assertEqual(check_results.check(self.archive, self.root)["target"], target)

    def test_reject_software_and_changed_archive(self):
        self.fixture(adapter="Microsoft Basic Render Driver")
        with self.assertRaisesRegex(ValueError, "physical GPU"):
            check_results.check(self.archive, self.root)
        self.fixture(target="darwin-arm64", adapter="Apple Paravirtual device")
        with self.assertRaisesRegex(ValueError, "physical GPU"):
            check_results.check(self.archive, self.root)
        self.fixture(changed=True)
        with self.assertRaisesRegex(ValueError, "archive checksum"):
            check_results.check(self.archive, self.root)

    def test_reject_inconsistent_evidence(self):
        for filename, old, new in [("BuiltinParity.log", b"PASS:", b"SKIP:"),
                                   ("CrossBitCount.log", b"Test GPU", b"Other GPU"),
                                   ("wgsl.png", b"IHDR", b"ihdr"),
                                   ("report.json", b"go version test", b"other"),
                                   ("report.json", b"hardware parity", b"diagnostic"),
                                   ("report.json", b"Windows-", b"Linux-")]:
            with self.subTest(filename=filename, new=new):
                self.fixture()
                path = self.root / filename
                path.write_bytes(path.read_bytes().replace(old, new))
                with self.assertRaises(ValueError):
                    check_results.check(self.archive, self.root)
