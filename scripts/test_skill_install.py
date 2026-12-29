"""Offline regression checks for Skill version selection."""
import json
import tempfile
import sys
import unittest
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] /
                       "skills/install-micro-service-harness/scripts"))
import install


class InstallerTest(unittest.TestCase):
    def test_release_redirect(self):
        with patch.object(install.urllib.request, "urlopen") as request:
            result = request.return_value.__enter__.return_value
            base = "https://" + install.MODULE + "/releases/tag/"
            result.geturl.return_value = base + "v1.10.0"
            self.assertEqual(install.latest_release(), "v1.10.0")
            for bad in ("v1.2.0", "v1.4.0-rc1", "latest"):
                result.geturl.return_value = base + bad
                with self.assertRaises(SystemExit):
                    install.latest_release()

    def test_no_stale_fallback(self):
        with patch.object(install, "latest_release", return_value="v1.4.0"), \
             patch.object(install.subprocess, "run") as run, \
             patch.object(install, "version", return_value="v1.3.0"):
            with self.assertRaises(SystemExit):
                install.install_release("/tmp", {})
            self.assertEqual(run.call_count, 1)
            self.assertEqual(run.call_args[0][0][-1], install.PACKAGE + "@v1.4.0")

    def test_bundle_version_requires_matching_inputs(self):
        with tempfile.TemporaryDirectory() as tmp:
            source = Path(tmp) / "source"
            source.mkdir()
            mod = source / "go.mod"
            mod.write_text("module example.org/demo")
            digest, tag, commit = install.bundle_info(source)
            self.assertEqual((tag, commit), ("", ""))
            info = dict(fingerprint=digest, tag="v1.3.0", commit="a" * 40)
            (source.parent / "build.json").write_text(json.dumps(info))
            self.assertEqual(install.bundle_info(source), (digest, info["tag"], info["commit"]))
            mod.write_text("module example.org/changed")
            with self.assertRaises(SystemExit):
                install.bundle_info(source)

    def test_unknown_bundle_is_not_a_release(self):
        with patch.object(install, "version", return_value="(devel)"), \
             patch.object(install, "run", return_value="main.harnessSource=" + "a" * 64):
            self.assertIn("未标注版本", install.describe("harness"))
            self.assertNotIn("(devel)", install.describe("harness"))

    def test_build_inputs(self):
        base = [("go.mod", "1"), ("cmd/harness/main.go", "2")]
        old = install.fingerprint(base)
        for path in ("README.md", "skills/a/scripts/install.py", "internal/a_test.go"):
            self.assertEqual(old, install.fingerprint(base + [(path, "3")]))
        for path in ("go.sum", "internal/a.go", "internal/b.gotmpl"):
            self.assertNotEqual(old, install.fingerprint(base + [(path, "3")]))
        self.assertNotEqual(old, install.fingerprint(base[:1]))


if __name__ == "__main__":
    unittest.main()
