"""plugins/hivemill/scripts/install.sh hands every argument to the verifier shim next to it and keeps its output
and exit code; the installer itself is go/internal/install, tested there. Also the herdr pin."""
import importlib.util
import os
import re
import shutil
import subprocess
import tempfile
import unittest

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SCRIPT = os.path.join(ROOT, "plugins", "hivemill", "scripts", "install.sh")
FRESHBOX = os.path.join(ROOT, "ci", "freshbox_test.py")
GO_INSTALL = os.path.join(ROOT, "go", "internal", "install", "install.go")

# stands in for the verifier shim: it shows what install.sh passed to it
FAKE_SHIM = """#!/bin/sh
for a in "$@"; do echo "arg=$a"; done
echo "self=$0"
echo "to stderr" >&2
exit "${FAKE_RC:-0}"
"""


class InstallShTest(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.mkdtemp(prefix="hivemill-install-sh-")
        self.addCleanup(shutil.rmtree, self.dir, True)
        self.scripts = os.path.join(self.dir, "a plugin", "scripts")
        os.makedirs(self.scripts)
        shutil.copy(SCRIPT, self.scripts)
        with open(os.path.join(self.scripts, "install"), "w") as f:
            f.write(FAKE_SHIM)  # not executable on purpose: install.sh runs it with /bin/sh

    def run_sh(self, *args, rc="0"):
        return subprocess.run([os.path.join(self.scripts, "install.sh")] + list(args), cwd=self.dir,
                              env={"PATH": os.defpath, "FAKE_RC": rc}, capture_output=True, text=True, timeout=30)

    def test_passes_arguments_unchanged(self):
        p = self.run_sh("--yes", "--ref", "v1 2", "", "*")
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(p.stdout.splitlines(), ["arg=--yes", "arg=--ref", "arg=v1 2", "arg=", "arg=*",
                                                 "self=" + os.path.join(self.scripts, "install")])
        self.assertEqual(p.stderr, "to stderr\n")

    def test_keeps_the_exit_code(self):
        for rc in (1, 2, 3, 4):
            self.assertEqual(self.run_sh("--check", rc=str(rc)).returncode, rc)

    def test_is_executable(self):
        self.assertTrue(os.access(SCRIPT, os.X_OK))


class TestPins(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        with open(GO_INSTALL) as f:
            cls.go = f.read()

    def assets(self, name):
        """-> {arch: (url expression, size, sha256)} of the Go map `name`."""
        block = re.search(r"%s\s*=\s*map\[string\][^{]*\{(.*?)\n\t?\}" % name, self.go, re.S).group(1)
        found = re.findall(r'"(x86_64|aarch64)":\s*\{(.*?),\s*(\d+),\s*"([0-9a-f]{64})"\}', block, re.S)
        return {arch: (url, int(size), sha) for arch, url, size, sha in found}

    def test_herdr_pin_equals_freshbox_and_setup_doc(self):
        spec = importlib.util.spec_from_file_location("freshbox_pin", FRESHBOX)
        fb = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(fb)
        version = re.search(r'herdrVersion\s*=\s*"(v[\d.]+)"', self.go).group(1)
        self.assertEqual(version, fb.HERDR_VERSION)
        go = self.assets("HerdrAssets")
        self.assertEqual({a: v[1:] for a, v in go.items()}, {a: tuple(v[1:]) for a, v in fb.HERDR_ASSETS.items()})
        with open(os.path.join(ROOT, "docs", "SETUP.md")) as f:
            doc = f.read()
        self.assertIn(go["x86_64"][2], doc)
        self.assertIn(go["aarch64"][2], doc)
        self.assertIn("/" + version + "/", doc)


if __name__ == "__main__":
    unittest.main()
