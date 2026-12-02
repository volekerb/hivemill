"""Remaining repository-asset checks for the legacy scanner and shipped allowlist."""
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
import _gitenv  # noqa: F401  (hermetic git: tests/_gitenv.py)
import harness

ROOT = Path(__file__).resolve().parent.parent
SCAN = ROOT / "ci" / "scrub_scan.py"


GIT_ENV = {
    "GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1",
    "GIT_AUTHOR_NAME": "Dev", "GIT_AUTHOR_EMAIL": "dev@example.com",
    "GIT_COMMITTER_NAME": "Dev", "GIT_COMMITTER_EMAIL": "dev@example.com",
}


def git(cwd, *args, env=None):
    return harness.git(*args, cwd=cwd, env={**GIT_ENV, **(env or {})})


def scan(*args, terms_env=None, env_extra=None):
    env = {k: v for k, v in os.environ.items() if k != "SCRUB_TERMS_FILE"}
    env.update(env_extra or {})
    if terms_env:
        env["SCRUB_TERMS_FILE"] = str(terms_env)
    return subprocess.run([sys.executable, str(SCAN), *map(str, args)], capture_output=True, text=True, env=env)


class Base(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._tmp.cleanup)
        self.tmp = Path(self._tmp.name)

    def repo(self, name="r", files=None):
        d = self.tmp / name
        d.mkdir()
        git(d, "init", "-q", "-b", "main")
        for rel, text in (files or {}).items():
            self.write(d, rel, text)
        return d

    def write(self, d, rel, text):
        (d / rel).parent.mkdir(parents=True, exist_ok=True)
        (d / rel).write_text(text)

    def commit(self, d, msg="c", env=None):
        git(d, "add", "-A")
        git(d, "-c", "commit.gpgsign=false", "commit", "-q", "-m", msg, env=env)
        return git(d, "rev-parse", "HEAD")


class AllowlistTests(Base):
    def test_shipped_allowlist_parses(self):
        d = self.repo(files={"a.txt": "x\n"})
        self.commit(d)
        self.assertEqual(scan("--tree", d).returncode, 0)

    def test_shipped_allowlist_uses_new_form_only(self):
        r = scan("--path", SCAN)  # loads the shipped file; a legacy entry would warn
        self.assertNotIn("deprecated", r.stderr)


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
