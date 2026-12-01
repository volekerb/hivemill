"""T-2223: a case pattern on its own line (`*)`) is data, not a command word: the worker-mode glob check matched
`*` to doas and blocked an argument-parsing loop. Privilege words stay blocked as commands, also inside case arms."""
import json
import os
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from guard_impl import hook_run  # noqa: E402

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

LOOP = """while [ $# -gt 0 ]; do
  case "$1" in
    --help) usage; exit 0 ;;
    --config|--profile)
      [ $# -ge 2 ] || usage_err "$1 needs a value"
      shift 2 ;;
    *) usage_err "unknown flag: $1" ;;
  esac
done
"""


def run_hook(cmd, role="coder"):
    env = {k: v for k, v in os.environ.items() if k not in ("WORKER_GUARD_LIVE_HOME", "WORKER_GUARD_SCRATCH")}
    payload = {"tool_name": "Bash", "tool_input": {"command": cmd}, "cwd": ROOT}
    return hook_run(json.dumps(payload), ["--role", role], env=env)


class CasePatternTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)

    def script(self, body):
        fd, p = tempfile.mkstemp(suffix=".sh", dir=self.tmp.name)
        with os.fdopen(fd, "w") as f:
            f.write("#!/usr/bin/env bash\n" + body)
        return p

    def test_case_loop_allowed(self):
        for cmd in (LOOP, "bash " + self.script(LOOP) + " --dry-run",
                    "case $x in\n  s*|d?as) echo glob ;;\n  (p*) echo paren ;;&\n  *) : ;&\nesac",
                    "case $x in\n  *);;\n  y) echo y ;;\nesac"):
            with self.subTest(cmd=cmd):
                p = run_hook(cmd)
                self.assertEqual(p.returncode, 0, p.stderr)

    def test_priv_words_still_blocked(self):
        for w in ("sudo", "doas", "pkexec", "docker", "su"):
            run = w + " -c id"
            for cmd in (run, "echo $(" + run + ")", "bash -c '" + run + "'", "bash <<'EOF'\n" + run + "\nEOF",
                        "bash " + self.script(run + "\n"), "case a in *) " + run + " ;; esac",
                        "case \"$1\" in\n  *)\n    " + run + " ;;\nesac", LOOP + run,
                        "bash " + self.script(LOOP + run + "\n"), "case a in ; " + run + " ;; esac",
                        '"case" x in; ' + run, 'c""ase x in; ' + run, '"case" x in\n(' + run + ')\n',
                        "bash -c '\"case\" x in; " + run + "'", 'echo $("case" x in; ' + run + ")"):
                with self.subTest(cmd=cmd):
                    p = run_hook(cmd)
                    self.assertEqual(p.returncode, 2, p.stderr)
                    self.assertIn("privilege escalation", p.stderr)


if __name__ == "__main__":
    unittest.main()
