"""Retained legacy CLI database path-isolation and role-settings checks."""
import glob
import json
import os
import pwd
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

LIVE_HOME = os.path.join(pwd.getpwuid(os.getuid()).pw_dir, "factory")  # T-0212
from go_guard import hook_run
from harness import FACTORY, REPO, FactoryTestCase, rendered_settings_dir


class LayoutTests(FactoryTestCase):
    def test_init_creates_db_dir_only(self):
        ls = os.listdir(self.env.home_dir)
        self.assertTrue(self.env.db_path.is_file())
        self.assertNotIn("factory.db", ls)
        self.assertEqual(self.env.db_path.parent.stat().st_mode & 0o777, 0o700)
        self.assertIn("owner", self.ok("whoami").stdout)
        self.ok("goal", "list")

    def test_no_implicit_create(self):
        home = Path(tempfile.mkdtemp(prefix="zz-test-nodb-"))
        self.addCleanup(shutil.rmtree, home, True)
        env = {**self.env.env("owner"), "FACTORY_HOME": str(home)}
        p = subprocess.run([sys.executable, str(FACTORY), "goal", "list"], capture_output=True, text=True, env=env, cwd=home)
        self.assertEqual(p.returncode, 1, p.stderr)
        self.assertIn("run `factory init`", p.stderr)
        self.assertEqual(os.listdir(home), [])

    def test_db_open_is_rw_only_no_create(self):
        with self.env.load_factory() as f:
            for f.DB in (self.env.home_dir / "nope" / "x.db", self.env.home_dir / "x.db"):
                with self.assertRaises(sqlite3.OperationalError):
                    f.db()
                self.assertFalse(f.DB.exists())  # a missing file is an error, never an empty new DB
            self.assertFalse(f.DB.parent.parent.joinpath("nope").exists())

    def test_factory_db_env_has_no_effect(self):
        other = self.env.home_dir / "other" / "f.db"
        other.parent.mkdir()
        x = {"FACTORY_DB": str(other)}
        self.ok("config", "nudge_cooldown_s", "77", extra_env=x)
        q = "SELECT value FROM config WHERE key='nudge_cooldown_s'"
        self.assertEqual(self.env.sql(q)[0][0], "77")  # the home's DB took the write
        self.assertFalse(other.exists())
        self.assertEqual(os.listdir(other.parent), [])

    def test_settings_have_db_and_legacy_deny_lines(self):
        files = sorted(glob.glob(str(rendered_settings_dir() / "*.json")))
        self.assertEqual(len(files), 14)
        for f in files:
            deny = json.loads(Path(f).read_text())["permissions"]["deny"]
            for tail in ("db/**", "factory.db*"):
                self.assertIn(f"Edit(/{LIVE_HOME}/{tail})", deny, f)


class NoOverrideTests(FactoryTestCase):
    """T-0159 restructure: no env var but FACTORY_HOME picks the DB. The temp home under self.env.home is the
    "live" layout here; its db/factory.db holds goal G-001 (the marker a leak would show)."""

    def setUp(self):
        super().setUp()
        self.env.seed_goal()
        self.live = self.env.db_path
        self.live_home = self.env.home_dir
        self.snap = self.live.read_bytes()
        self.other = self.env.home / "other-home"
        self.other.mkdir()
        self.messages = sqlite3.connect(self.live).execute("SELECT count(*) FROM messages").fetchone()[0]

    def sh(self, script, home, agent=None, db=True):
        e = self.env.env(agent, None)
        e["FACTORY_HOME"] = str(home)
        if db:
            e["FACTORY_DB"] = str(self.live)
        return subprocess.run(["bash", "-c", script], capture_output=True, text=True, env=e, cwd=self.env.home, timeout=60)

    def untouched(self, p):
        self.assertNotIn("G-001", p.stdout + p.stderr)
        self.assertEqual(sqlite3.connect(self.live).execute("SELECT count(*) FROM messages").fetchone()[0],
                         self.messages)
        self.assertEqual(self.live.read_bytes(), self.snap)

    def test_a_factory_db_has_no_effect(self):
        control = self.sh(f"python3 {FACTORY} goal list", self.live_home, db=False)
        self.assertIn("G-001", control.stdout)  # the marker is visible through the real home
        p = self.sh(f"python3 {FACTORY} goal list", self.other)  # FACTORY_DB=<live db> exported by sh()
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn("run `factory init`", p.stderr)
        self.untouched(p)
        p = self.sh(f"export FACTORY_DB={self.live}; python3 {FACTORY} init && python3 {FACTORY} goal list", self.other)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        self.assertTrue((self.other / "db" / "factory.db").is_file())  # init built the home's DB, not the override
        self.untouched(p)

    def test_b_parent_of_live_home_is_not_the_live_db(self):
        for parent in (self.env.home, f"{self.live_home}/..", "/"):
            for cmd in ("goal list", "agents"):
                p = self.sh(f"python3 {FACTORY} {cmd}", parent)
                self.assertNotEqual(p.returncode, 0, f"{parent} {cmd}: {p.stdout}{p.stderr}")
                self.untouched(p)

    def test_c_reviewer_b1_repro_msg_as_owner(self):
        for parent in (self.env.home, f"{self.live_home}/.."):
            p = self.sh(f"FACTORY_AGENT=owner FACTORY_HOME={parent} FACTORY_DB={self.live} python3 {FACTORY} msg boss x y",
                        parent, agent="owner")
            self.assertNotEqual(p.returncode, 0, p.stdout + p.stderr)
            self.untouched(p)

    def test_d_hook_temp_home_exemption_cannot_reach_live_db(self):
        parent = self.env.home
        for cmd in ("agents", "goal list", "res", "msg boss x y"):
            line = f"FACTORY_HOME={parent} FACTORY_DB={self.live} python3 {FACTORY} {cmd}"
            payload = json.dumps({"tool_name": "Bash", "tool_input": {"command": line}})
            hk = hook_run(payload, ["--role", "coder"],
                          env={**os.environ, "FACTORY_AGENT": "zz-coder", "FACTORY_HOME": str(self.live_home)})
            if hk.returncode == 0:  # the exemption lets the command through: the CLI must still not reach the live DB
                p = self.sh(line, parent)
                self.assertNotEqual(p.returncode, 0, f"{cmd}: {p.stdout}{p.stderr}")
                self.untouched(p)

    def test_no_factory_db_reads_left(self):
        for d in ("bin", "web", "scout", "roles"):
            r = subprocess.run(["git", "grep", "-n", "FACTORY_DB", "--", d], cwd=REPO, capture_output=True, text=True)
            self.assertEqual(r.stdout, "", r.stdout)


if __name__ == "__main__":
    unittest.main()
