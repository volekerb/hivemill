"""T-1252: the Cursor adapter's hook event log."""
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

from harness import REPO

HOOKS = REPO / "roles" / "hooks"
ADAPTER = HOOKS / "cursor-guard-adapter.py"


class AdapterLogTests(unittest.TestCase):
    def _run(self, log, command="sudo id"):
        env = {k: v for k, v in os.environ.items() if k != "FACTORY_CURSOR_HOOK_LOG"}
        env.update({"FACTORY_AGENT": "zz-agent", "FACTORY_ROLE": "coder"})
        if log is not None:
            env["FACTORY_CURSOR_HOOK_LOG"] = str(log)
        return subprocess.run(
            [sys.executable, str(ADAPTER), "--role", "coder", "--event", "beforeShellExecution"],
            input=json.dumps({"command": command, "cwd": "/tmp"}), capture_output=True, text=True, env=env,
            timeout=60,
        )

    def test_deny_logged_without_command_text(self):
        with tempfile.TemporaryDirectory(prefix="zz-cursor-log-") as tmp:
            log = Path(tmp) / "hook-events.jsonl"
            p = self._run(log)
            self.assertEqual(json.loads(p.stdout.strip().splitlines()[-1])["permission"], "deny")
            lines = log.read_text().splitlines()
            self.assertEqual(len(lines), 1)
            rec = json.loads(lines[0])
            self.assertEqual(
                (rec["event"], rec["decision"], rec["agent"], rec["role"]),
                ("beforeShellExecution", "deny", "zz-agent", "coder"))
            self.assertIn("ts", rec)
            self.assertNotIn("sudo", lines[0])

    def test_unwritable_log_keeps_decision_and_exit_code(self):
        with tempfile.TemporaryDirectory(prefix="zz-cursor-log-") as tmp:
            good = self._run(Path(tmp) / "ok.jsonl")
            bad = self._run(Path(tmp) / "no-such-dir" / "hook-events.jsonl")
            none = self._run(None)
        self.assertEqual(bad.returncode, good.returncode)
        self.assertEqual(bad.stdout.strip().splitlines()[-1], good.stdout.strip().splitlines()[-1])
        self.assertEqual(none.returncode, good.returncode)
        self.assertEqual(json.loads(bad.stdout.strip().splitlines()[-1])["permission"], "deny")

    def test_allow_logged_as_allow(self):
        with tempfile.TemporaryDirectory(prefix="zz-cursor-log-") as tmp:
            log = Path(tmp) / "h.jsonl"
            self._run(log, command="echo ok")
            self.assertEqual(json.loads(log.read_text())["decision"], "allow")


if __name__ == "__main__":
    unittest.main()
