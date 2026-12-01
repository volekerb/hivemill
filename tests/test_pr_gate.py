"""Tests for ci/pr_gate.py: the PR gate's steps, in a temp git repo with a tiny Go module and fake test modules."""
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
import _gitenv  # noqa: F401  (hermetic git: tests/_gitenv.py)
import harness

ROOT = Path(__file__).resolve().parent.parent
GO = os.environ.get("GO") or shutil.which("go") or os.path.expanduser("~/.local/go/bin/go")

FILES = {
    ".gitignore": "__pycache__/\n",
    "bin/factory_cli.py": "X = 1\n",
    "tool.py": "x = 1\n",
    "tests/_slot.py": "def local_run_gate():\n    return None\n",
    "tests/test_tool.py": "# tool.py\nimport unittest\n\nclass T(unittest.TestCase):\n    def test_x(self):\n        pass\n",
    "go/go.mod": "module tiny\n\ngo 1.21\n",
    "go/a/a.go": "package a\n\nfunc A() int { return 1 }\n",
    "go/a/a_test.go": 'package a\n\nimport "testing"\n\nfunc TestA(t *testing.T) {}\n',
    "go/b/b.go": 'package b\n\nimport "tiny/a"\n\nfunc B() int { return a.A() }\n',
    "go/b/b_test.go": 'package b\n\nimport "testing"\n\nfunc TestB(t *testing.T) {}\n',
    "go/c/c.go": "package c\n\nfunc C() int { return 3 }\n",
    "go/c/c_test.go": 'package c\n\nimport "testing"\n\nfunc TestC(t *testing.T) {}\n',
    # d reaches a only from its external test, through b
    "go/d/d.go": "package d\n",
    "go/d/d_test.go": 'package d_test\n\nimport (\n\t"testing"\n\n\t"tiny/b"\n)\n\nfunc TestD(t *testing.T) { b.B() }\n',
}


@unittest.skipUnless(os.path.exists(GO), "no go toolchain")
class PrGateTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.repo = Path(tmp.name) / "repo"
        self.repo.mkdir()
        self.env = dict(os.environ, FACTORY_HOME=str(Path(tmp.name) / "home"), FACTORY_TEST_SLOT_HELD="1", GO=GO,
                        GOTOOLCHAIN="local", GOPROXY="off", GOWORK="off", GOFLAGS="")
        self.env.pop("GATE_BASE", None)  # set when this suite itself runs under a gate
        for path, text in FILES.items():
            self.write(path, text)
        for name in ("pr_gate.py", "affected.py"):
            self.write("ci/" + name, (ROOT / "ci" / name).read_text(encoding="utf-8"))
        self.git("init", "-q", "-b", "main")
        self.git("config", "user.email", "t@example.com")
        self.git("config", "user.name", "t")
        self.git("add", "-A")
        self.git("commit", "-qm", "base")
        self.git("update-ref", "refs/remotes/origin/main", "HEAD")

    def git(self, *args):
        harness.git(*args, cwd=self.repo)

    def write(self, path, text):
        p = self.repo / path
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(text, encoding="utf-8")

    def change(self, path, extra):
        self.write(path, FILES[path] + extra)
        self.git("commit", "-qam", "change")

    def gate(self, *args):
        r = subprocess.run([sys.executable, "ci/pr_gate.py", *args], cwd=self.repo, env=self.env,
                           capture_output=True, text=True, timeout=300)
        return r.returncode, r.stdout + r.stderr

    def steps(self, out):
        return re.findall(r"^pr gate: (.+) \d+\.\d s exit (\d+)$", out, re.M)

    def go_ran(self, out):
        return sorted(re.findall(r"^ok\s+(tiny/\S+)", out, re.M))

    def listed_go(self, out):
        return out.split("Go packages:\n")[1].split()

    def test_go_reverse_deps(self):
        self.change("go/a/a.go", "\nfunc A2() int { return 2 }\n")
        code, out = self.gate()
        self.assertEqual(code, 0, out)
        self.assertEqual(self.steps(out), [(n, "0") for n in ("py_compile", "affected", "go build", "go vet", "go test")])
        self.assertEqual(self.go_ran(out), ["tiny/a", "tiny/b", "tiny/d"], out)
        code, out = self.gate("--list")
        self.assertEqual(code, 0, out)
        self.assertEqual(self.listed_go(out), ["tiny/a", "tiny/b", "tiny/d"])
        self.assertIn("FULL", out)  # no fake module mentions a.go
        self.assertEqual(self.steps(out), [])

    def test_no_go_change_skips_go_test(self):
        self.change("tool.py", "y = 2\n")
        code, out = self.gate()
        self.assertEqual(code, 0, out)
        self.assertEqual([n for n, _ in self.steps(out)], ["py_compile", "affected", "go build", "go vet", "go test"])
        self.assertIn("no Go package to test", out)
        self.assertEqual(self.go_ran(out), [], out)
        code, out = self.gate("--list")
        self.assertEqual(code, 0, out)
        self.assertEqual(self.listed_go(out), ["(none)"])

    def test_go_mod_change_tests_all(self):
        self.change("go/go.mod", "// touched\n")
        code, out = self.gate()
        self.assertEqual(code, 0, out)
        self.assertEqual(self.go_ran(out), ["tiny/a", "tiny/b", "tiny/c", "tiny/d"], out)

    def test_first_failure_stops(self):
        self.change("tests/test_tool.py", "\n    def test_bad(self):\n        self.fail('boom')\n")
        code, out = self.gate()
        self.assertEqual(code, 1, out)
        self.assertEqual(self.steps(out), [("py_compile", "0"), ("affected", "1")], out)

    def test_syntax_error_stops_at_py_compile_with_gate_base(self):
        self.git("update-ref", "-d", "refs/remotes/origin/main")  # GATE_BASE alone must be enough
        self.env["GATE_BASE"] = subprocess.run(["git", "rev-parse", "HEAD"], cwd=self.repo, capture_output=True,
                                               text=True, check=True).stdout.strip()
        self.change("tool.py", "def (\n")
        code, out = self.gate()
        self.assertEqual(code, 1, out)
        self.assertEqual(self.steps(out), [("py_compile", "1")], out)


if __name__ == "__main__":
    unittest.main()
