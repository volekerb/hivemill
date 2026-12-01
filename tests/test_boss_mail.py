import unittest

from harness import FactoryTestCase



class BossTickTests(FactoryTestCase):
    def setUp(self):
        super().setUp()
        e = self.env
        e.seed_agent("boss", "boss", pane_id="p-boss")
        e.seed_agent("zz-director", "director", pane_id="p-dir")
        e.seed_agent("zz-lead", "lead", pane_id="p-lead")
        e.set_herdr(agents=[{"name": n, "pane_id": p, "agent_status": "idle", "agent_session": {"value": "s-" + n}}
                            for n, p in (("boss", "p-boss"), ("zz-director", "p-dir"), ("zz-lead", "p-lead"))])

    def mail(self, to, n=1, kind="request"):
        for i in range(n):
            self.env.sql("INSERT INTO messages(sender,recipient,kind,subject,body,created) VALUES('x',?,?,?,?,'t')",
                         (to, kind, f"subj{i}", ""))

    def herdr_calls(self, *cmd):
        return [c["argv"] for c in self.env.calls("herdr") if tuple(c["argv"][:len(cmd)]) == cmd]

    def prompts_to(self, name):
        return [a for a in self.herdr_calls("agent", "prompt") if a[2] == name]

    def badge(self, pane):
        a = [a for a in self.herdr_calls("pane", "report-metadata") if a[2] == pane][-1]
        return a[a.index("--display-agent") + 1]

    def test_boss_with_mail_not_prompted_but_badged(self):
        self.mail("boss", 3)
        self.ok("tick")
        self.assertEqual(self.prompts_to("boss"), [])
        self.assertIn("📬3", self.badge("p-boss"))

    def test_boss_no_mail_plain_badge(self):
        self.ok("tick")
        self.assertEqual(self.prompts_to("boss"), [])
        self.assertNotIn("📬", self.badge("p-boss"))

    def test_director_cycle_never_targets_boss(self):
        self.mail("boss", 1)
        self.ok("tick")
        self.assertEqual(self.prompts_to("boss"), [])
        cycle = [a for a in self.herdr_calls("agent", "prompt") if "Director cycle" in a[3]]
        self.assertEqual([a[2] for a in cycle], ["zz-director"])

    def test_director_and_lead_still_nudged(self):
        self.mail("zz-director", 2)
        self.mail("zz-lead", 1)
        self.ok("tick")
        self.assertIn("📬 2 unread", self.prompts_to("zz-director")[0][3])
        self.assertIn("📬 1 unread", self.prompts_to("zz-lead")[0][3])
        self.assertNotIn("📬", self.badge("p-dir"))



if __name__ == "__main__":
    unittest.main()
