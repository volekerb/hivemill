import json
import unittest

from harness import ROLES, rendered_settings_dir

SETTINGS = sorted(rendered_settings_dir().glob("*.json"))


def problems(d):
    out = []
    if d["env"].get("CLAUDE_CODE_DISABLE_ADVISOR_TOOL") != "1":
        out.append("advisor tool not disabled via env")
    return out


class AdvisorDenyTests(unittest.TestCase):
    """Every role's settings file turns the advisor tool off (cost: it forwards the whole transcript per call)."""

    def test_every_role_has_a_settings_file(self):
        names = {p.stem for p in SETTINGS}
        self.assertTrue(set(ROLES) <= names, f"roles without settings: {set(ROLES) - names}")
        self.assertIn("boss", names)

    def test_every_settings_file_disables_advisor(self):
        self.assertGreaterEqual(len(SETTINGS), 12)
        for p in SETTINGS:
            self.assertEqual(problems(json.loads(p.read_text())), [], p.name)

    def test_checker_rejects_missing_env(self):
        d = json.loads(SETTINGS[0].read_text())
        no_env = json.loads(json.dumps(d))
        del no_env["env"]["CLAUDE_CODE_DISABLE_ADVISOR_TOOL"]
        self.assertEqual(problems(d), [])
        self.assertEqual(problems(no_env), ["advisor tool not disabled via env"])


if __name__ == "__main__":
    unittest.main()
