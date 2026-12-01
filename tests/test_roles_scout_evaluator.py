import os
import pwd
import subprocess
import sys
import unittest

from harness import REPO, FactoryTestCase

HOME_DIR = pwd.getpwuid(os.getuid()).pw_dir
LIVE_HOME = os.path.join(HOME_DIR, "factory")  # what the hook and bin/factory derive (T-0212)

NEW = ("scout", "evaluator")


class SpawnTests(FactoryTestCase):
    def setUp(self):
        super().setUp()
        self.env.seed_goal()
        self.env.seed_team(lead="zz-test-lead")
        for n, r in (("zz-test-director", "director"), ("zz-test-lead", "lead"), ("zz-test-boss", "boss")):
            self.env.seed_agent(n, r, goal="G-001", team="g-001-a")

    def test_scout_spawn_director_and_owner(self):
        for who, name in (("zz-test-director", "zz-test-s1"), (None, "zz-test-s2")):
            kw = {"agent": who} if who else {}
            self.assertIn(f"SPAWNED {name}", self.ok("spawn", "scout", "--name", name, **kw).stdout)
        starts = {c["argv"][2]: c["argv"] for c in self.env.calls("herdr") if c["argv"][:2] == ["agent", "start"]}
        argv = starts["zz-test-s1"]
        self.assertNotIn("--plugin-dir", argv)
        self.assertEqual(argv[argv.index("--model") + 1], "claude-sonnet-5-5")
        self.assertTrue(argv[argv.index("--settings") + 1].endswith("run/settings/scout.json"))

    def test_scout_spawn_refused_for_lead_and_boss(self):
        for who in ("zz-test-lead", "zz-test-boss"):
            self.refused(3, "spawn", "scout", "--name", "zz-test-sx", agent=who)
        self.assertEqual(self.env.sql("SELECT count(*) c FROM agents WHERE name='zz-test-sx'")[0]["c"], 0)

    def test_evaluator_spawn_refused_for_everyone(self):
        for who in ("zz-test-director", "zz-test-lead", "zz-test-boss", None):
            kw = {"agent": who} if who else {}
            p = self.refused(3, "spawn", "evaluator", "--name", "zz-test-ev", **kw)
            self.assertIn("factory skilleval try", p.stderr)
        self.assertEqual(self.env.sql("SELECT count(*) c FROM agents WHERE name='zz-test-ev'")[0]["c"], 0)


class RefusalTests(FactoryTestCase):
    COMMANDS = (
        ("spawn", "coder", "--name", "zz-test-x"),
        ("tick",),
        ("judge", "T-0001", "--merge", "--reason", "x"),
        ("verdict", "T-0001", "--pass", "--summary", "x"),
        ("plan", "G-001", "x"),
        ("task", "add", "G-001", "--title", "x", "--role", "coder"),
        ("lesson", "add", "--title", "x", "--rule", "y"),
        ("goal", "new", "--title", "x"),
    )

    def setUp(self):
        super().setUp()
        self.env.seed_goal()
        self.env.seed_team(lead="zz-test-lead")
        self.env.seed_task("T-0001", role="coder", status="in_review", team="g-001-a")
        for r in NEW:
            self.env.seed_agent(f"zz-test-{r}", r)

    def test_new_roles_refused(self):
        for r in NEW:
            for cmd in self.COMMANDS:
                with self.subTest(role=r, cmd=cmd[0]):
                    self.refused(3, *cmd, agent=f"zz-test-{r}")
        self.assertEqual(self.env.sql("SELECT count(*) c FROM goals")[0]["c"], 1)
        self.assertEqual(self.env.sql("SELECT count(*) c FROM tasks")[0]["c"], 1)

    def test_scout_done_without_task_or_goal(self):
        self.env.seed_agent("zz-test-director", "director")
        p = self.ok("done", "scouted", agent="zz-test-scout")
        self.assertIn("done; summary sent to director", p.stdout)
        self.assertEqual(self.env.sql("SELECT status,summary FROM agents WHERE name='zz-test-scout'")[0]["status"], "done")




class EvaluatorHomeRuntimeTests(FactoryTestCase):
    """bin/factory second layer: an evaluator never opens the live (or an unset) home."""

    def _run(self, home, **kw):
        env = self.env.env("zz-test-ev", {"FACTORY_ROLE": "evaluator"})
        env.pop("FACTORY_HOME", None)
        if home is not None:
            env["FACTORY_HOME"] = home
        return subprocess.run([sys.executable, str(REPO / "bin" / "factory"), "whoami"], capture_output=True,
                              text=True, env=env, cwd=self.env.home, timeout=60)

    def test_evaluator_refused_on_live_unset_or_empty_home(self):
        live = LIVE_HOME
        link = os.path.join(self.env.home, "live-link")
        os.symlink(live, link)
        for home in (None, "", live, live + "/", link, link + "/", live + "/../factory"):
            p = self._run(home)
            self.assertEqual(p.returncode, 3, f"{home!r}\n{p.stdout}{p.stderr}")
            self.assertIn("evaluator", p.stderr)

    def test_evaluator_works_with_temp_home(self):
        p = self._run(str(self.env.home_dir))
        self.assertEqual(p.returncode, 0, p.stderr)

    def test_other_roles_unaffected(self):
        env = self.env.env("zz-test-c", {"FACTORY_ROLE": "coder"})
        env["FACTORY_HOME"] = LIVE_HOME + "-nonexistent-zz"
        p = subprocess.run([sys.executable, str(REPO / "bin" / "factory"), "whoami"], capture_output=True,
                           text=True, env=env, cwd=self.env.home, timeout=60)
        self.assertNotEqual(p.returncode, 3, p.stderr)


if __name__ == "__main__":
    unittest.main()
