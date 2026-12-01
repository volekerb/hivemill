"""Cursor Agent CLI pilot: the guard adapter (docs/research/cursor-harness.md)."""
import json
import os
import subprocess
import sys
import unittest

from harness import REPO

HOOKS = REPO / "roles" / "hooks"
ADAPTER = HOOKS / "cursor-guard-adapter.py"


def run_adapter(event, payload, role="pm"):
    return subprocess.run(
        [sys.executable, str(ADAPTER), "--role", role, "--event", event],
        input=json.dumps(payload), capture_output=True, text=True, timeout=60,
    )


class AdapterTests(unittest.TestCase):
    def test_allows_harmless_shell(self):
        r = run_adapter("beforeShellExecution", {"command": "echo ok", "cwd": "/tmp"})
        body = json.loads(r.stdout.strip().splitlines()[-1])
        self.assertEqual(body["permission"], "allow")
        self.assertEqual(r.returncode, 0)

    def test_blocks_herdr_via_before_shell(self):
        r = run_adapter("beforeShellExecution", {"command": "herdr server stop", "cwd": "/tmp"})
        body = json.loads(r.stdout.strip().splitlines()[-1])
        self.assertEqual(body["permission"], "deny")
        self.assertEqual(r.returncode, 0)  # deny is in JSON for beforeShellExecution
        self.assertIn("herdr", body.get("agent_message", "").lower())

    def test_blocks_shell_tool_pretooluse(self):
        r = run_adapter("preToolUse", {
            "tool_name": "Shell", "tool_input": {"command": "sudo id"}, "cwd": "/tmp",
        })
        body = json.loads(r.stdout.strip().splitlines()[-1])
        self.assertEqual(body["permission"], "deny")
        self.assertEqual(r.returncode, 2)

    def test_blocks_write_to_bashrc_with_path_key(self):
        import pwd
        home = pwd.getpwuid(os.getuid()).pw_dir  # guard uses passwd home, not $HOME
        r = run_adapter("preToolUse", {
            "tool_name": "Write", "tool_input": {"path": f"{home}/.bashrc"}, "cwd": "/tmp",
        })
        body = json.loads(r.stdout.strip().splitlines()[-1])
        self.assertEqual(body["permission"], "deny")
        self.assertEqual(r.returncode, 2)


if __name__ == "__main__":
    unittest.main()
