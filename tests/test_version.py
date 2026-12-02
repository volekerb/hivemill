"""Legacy factory --version contracts pending runtime retirement."""
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent


def run(cmd, env=None, cwd=None):
    return subprocess.run(cmd, capture_output=True, text=True, env=env, cwd=cwd, timeout=60)


def clean_env(**extra):
    env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_") and k != "FACTORY_ROLE"}
    env.update(extra)
    return env


def copy_bin(dest):
    """A copy of bin/ plus web/ (factory_cli imports web.dbpath) without any .git."""
    for sub in ("bin", "web"):
        shutil.copytree(ROOT / sub, dest / sub, ignore=shutil.ignore_patterns("__pycache__"))


class TestVersionFile(unittest.TestCase):
    def test_content(self):
        self.assertEqual((ROOT / "VERSION").read_text(), "0.5.0\n")


class TestFactoryVersion(unittest.TestCase):
    def test_with_git_and_no_db(self):
        with tempfile.TemporaryDirectory() as home:
            p = run([sys.executable, str(ROOT / "bin" / "factory"), "--version"], env=clean_env(FACTORY_HOME=home))
            self.assertEqual(p.returncode, 0, p.stderr)
            self.assertRegex(p.stdout, r"^hivemill 0\.5\.0 \(git [0-9a-f]{12}\)\n$")
            self.assertEqual(os.listdir(home), [])

    def test_without_git_binary(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp = Path(tmp)
            copy_bin(tmp)
            shutil.copy(ROOT / "VERSION", tmp / "VERSION")
            empty_path = tmp / "nopath"
            empty_path.mkdir()
            p = run([sys.executable, str(tmp / "bin" / "factory"), "--version"],
                    env=clean_env(PATH=str(empty_path), FACTORY_HOME=str(tmp / "home")))
            self.assertEqual((p.returncode, p.stdout), (0, "hivemill 0.5.0\n"), p.stderr)

    def test_non_git_copy(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp = Path(tmp)
            copy_bin(tmp)
            shutil.copy(ROOT / "VERSION", tmp / "VERSION")
            p = run([sys.executable, str(tmp / "bin" / "factory"), "--version"], env=clean_env(GIT_CEILING_DIRECTORIES=str(tmp.parent)))
            self.assertEqual((p.returncode, p.stdout), (0, "hivemill 0.5.0\n"), p.stderr)

    def test_missing_and_empty_version_file(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp = Path(tmp)
            copy_bin(tmp)
            p = run([sys.executable, str(tmp / "bin" / "factory"), "--version"], env=clean_env())
            self.assertEqual((p.returncode, p.stdout), (0, "hivemill unknown\n"), p.stderr)
            (tmp / "VERSION").write_text("\n")
            p = run([sys.executable, str(tmp / "bin" / "factory"), "--version"], env=clean_env())
            self.assertEqual((p.returncode, p.stdout), (0, "hivemill unknown\n"), p.stderr)

    def test_help_still_works(self):
        p = run([sys.executable, str(ROOT / "bin" / "factory"), "--help"], env=clean_env())
        self.assertEqual(p.returncode, 0, p.stderr)


if __name__ == "__main__":
    unittest.main()
