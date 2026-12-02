"""Remaining source checks for the legacy Python scanner."""
import os
import subprocess
import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SCAN = ROOT / "ci" / "scrub_scan.py"


def scan(*args):
    env = {k: v for k, v in os.environ.items() if k != "SCRUB_TERMS_FILE"}
    return subprocess.run([sys.executable, str(SCAN), *map(str, args)], capture_output=True, text=True, env=env)


class RepoTests(unittest.TestCase):
    def test_stdlib_only_and_no_third_party_scanners(self):
        src = SCAN.read_text()
        mods = {ln.split()[1].split(".")[0] for ln in src.splitlines() if ln.startswith(("import ", "from "))}
        self.assertLessEqual(mods, set(sys.stdlib_module_names))
        for word in ("gitlea" + "ks", "truffle" + "hog"):
            self.assertNotIn(word, src.lower())

    def test_scanner_source_is_clean_under_itself(self):
        r = scan("--path", SCAN)
        self.assertEqual(r.returncode, 0, r.stdout)


if __name__ == "__main__":
    unittest.main()
