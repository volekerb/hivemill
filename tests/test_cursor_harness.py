"""T-1623: the Cursor coder prompt file (docs/cursor-prompt.md)."""
import os
import sys
import unittest
from pathlib import Path

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

from harness import REPO


class PromptV2Tests(unittest.TestCase):
    """T-1623: the Cursor prompt chain v2 (docs/cursor-prompt.md)."""

    def test_cursor_coder_prompt_file_rules(self):
        text = (REPO / "roles" / "cursor" / "coder.md").read_text()
        old = (REPO / "roles" / "_common.md").read_text() + (REPO / "roles" / "coder.md").read_text()
        self.assertLess(len(text), len(old) // 2)
        for must in (
            "## Loop contract",
            "No human reads this pane. There is no user.",
            '"Briefly inform the user about the task result"',
            'begins "Factory watchdog: your turn ended"',
            "an offer",
            "`env -u CURSOR_AGENT git commit -m",
            "`env -u CURSOR_AGENT git merge origin/main`",
            "A CI check that is red on your head is yours",
            "`Co-authored-by: Cursor`",
            "git commit-tree HEAD^{tree} -p origin/main",
            "`git reset --soft <the printed sha>`",
            "the only allowed end of your turn",
            "`git push origin HEAD:factory/<task-id>`",
            "factory pr create --title 'T-xxxx: <what the change does>' --body - <<'EOF'",
            "Never only the id.",
            "## Acceptance walk",
            "`factory prcheck`",
            "`factory task update <T> --status in_review --pr <PR url>`",
            '`factory done "BLOCKED:',
            "Merge, review your own PR, or push to main",
            "dollar-paren sequence",
            "Machine-level changes",
            "any GitHub repo other than this project's own",
        ):
            self.assertIn(must, text)
        for claude_only in ("skill `", "subagent", "Sonnet", "Bash call", "ci-wait", "--title T "):
            self.assertNotIn(claude_only, text)
        steps = [text.index(x) for x in ("git push origin HEAD", "factory pr create", "`factory prcheck`",
                                         "--status in_review", '10. `factory done')]
        self.assertEqual(steps, sorted(steps))


if __name__ == "__main__":
    unittest.main()
