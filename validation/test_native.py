import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import native


class Parity(unittest.TestCase):
    def test_required_test(self):
        name = "TestDX12BuiltinParity"
        adapter = 'backend=dx12 type=discrete-gpu adapter="A B" driver="D" clamped=0'
        log = f"{adapter}\n--- PASS: {name} (1.23s)\nPASS\n"
        self.assertEqual(native.identify(log, name, "dx12")["kind"], "discrete-gpu")
        self.assertEqual(native.identify(log, name, "dx12")["adapter"], "A B")
        for invalid in (log.replace("PASS:", "SKIP:"), log.replace(name, name + "Other"),
                        log.replace("dx12", "vulkan"), log.replace(adapter, "")):
            with self.assertRaises(ValueError):
                native.identify(invalid, name, "dx12")

    def test_offline_runner(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            files = ["native.py", *native.PACKAGES]
            for name in files:
                (root / name).write_bytes(name.encode())
            (root / "manifest.json").write_text(json.dumps({
                "target": "linux-amd64",
                "files": {name: native.digest(root / name) for name in files}
            }))
            def fake(cmd, env, **kwargs):
                test = cmd[2].split("^")[1].strip("$")
                dest = Path(env["TROGON_PARITY_DIR"])
                for name in ("wgsl.png", "spirv.png"):
                    (dest / name).write_bytes(b"image")
                adapter = 'backend=vulkan type=cpu adapter="llvmpipe" driver="Mesa" clamped=0'
                return native.subprocess.CompletedProcess(cmd, 0, f"{adapter}\n--- PASS: {test} (0s)\n")
            with patch.object(native, "ROOT", root), patch.object(native.platform, "machine", return_value="x86_64"), \
                    patch.object(native.platform, "system", return_value="Linux"), \
                    patch.object(native.platform, "platform", return_value="test"), \
                    patch.object(native.subprocess, "run", side_effect=fake):
                with self.assertRaisesRegex(ValueError, "physical GPU"):
                    native.run(root / "hardware", False)
                self.assertFalse((root / "hardware/report.json").exists())
                native.run(root / "local", True)
                report = json.loads((root / "local/report.json").read_text())
                self.assertEqual(report["check"], "diagnostic")
                (root / "BuiltinParity").write_bytes(b"changed")
                with self.assertRaisesRegex(ValueError, "manifest"):
                    native.run(root / "bad", True)
