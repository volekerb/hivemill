"""T-0515: tests/gate_shards.py, the parallel sharded suite a project's gate_cmd runs. Uses a tiny fake tree whose
ci/shard.py is the real one and whose tests/ holds three stub modules; the real suite is never run here."""
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

import harness

ROOT = Path(__file__).resolve().parent.parent
HELPER = ROOT / "tests" / "gate_shards.py"


def scaled(seconds):
    """A timeout stretched for a loaded host by $FACTORY_TEST_TIMEOUT_SCALE; never below `seconds`.

    Direct runs only: ci/remote_gate.sh starts its test run with a clean env that drops the knob."""
    try:
        scale = float(os.environ.get("FACTORY_TEST_TIMEOUT_SCALE") or 1)
    except ValueError:
        scale = 1.0
    return seconds * max(1.0, scale)


def clean_env():
    """os.environ without the GATE_* / FACTORY_* a surrounding gate run exports: each test sets what it needs."""
    return {k: v for k, v in os.environ.items() if not k.startswith(("GATE_", "FACTORY_", "STUB_"))}


def make_tree(fail=False):
    d = Path(tempfile.mkdtemp(prefix="zz-test-gate-shards-"))
    (d / "ci").mkdir()
    (d / "tests").mkdir()
    shutil.copy2(ROOT / "ci" / "shard.py", d / "ci" / "shard.py")
    for n in "abc":
        body = "import unittest\nclass T(unittest.TestCase):\n    def test_one(self): pass\n    def test_two(self): pass\n"
        if fail and n == "b":
            body += "    def test_bad(self): self.fail('boom')\n"
        (d / "tests" / f"test_{n}.py").write_text(body)
    return d


def run(tree, shards, report=None):
    env = {**clean_env(), "FACTORY_TEST_SLOT_HELD": "1", "GATE_SHARDS": str(shards), "GATE_REPORT_DIR": str(report)}
    return subprocess.run([sys.executable, str(HELPER)], cwd=tree, env=env, capture_output=True, text=True,
                          timeout=scaled(120))


class GateShards(unittest.TestCase):
    def setUp(self):
        self.tree = make_tree()
        self.report = Path(tempfile.mkdtemp(prefix="zz-test-gate-report-"))
        for d in (self.tree, self.report):
            self.addCleanup(shutil.rmtree, d, True)

    def test_all_shards_pass_and_counts_aggregate(self):
        p = run(self.tree, 3, self.report)
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        summary = json.loads((self.report / "summary.json").read_text())
        self.assertEqual((summary["shards"], summary["tests"]), (3, 6))
        self.assertIn("gate shards: 3 shards, 6 tests", p.stdout)
        self.assertIn("3 modules, 6 tests across 3 shards", p.stdout)

    def test_a_failing_test_in_one_shard_fails_the_run_and_shows_its_log(self):
        shutil.rmtree(self.tree)
        self.tree = make_tree(fail=True)
        self.addCleanup(shutil.rmtree, self.tree, True)
        p = run(self.tree, 3, self.report)
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)
        self.assertIn("boom", p.stdout)
        self.assertIn("FAIL, shards with a non-zero exit", p.stderr)

    def test_zero_tests_is_a_failure(self):
        for f in (self.tree / "tests").glob("test_*.py"):
            f.write_text("import unittest\n")
        p = run(self.tree, 2, self.report)
        self.assertEqual(p.returncode, 1, p.stdout + p.stderr)

    def test_bad_shard_count_is_refused(self):
        self.assertEqual(run(self.tree, 0, self.report).returncode, 2)


# A stand-in ci/shard.py: `run` copies fake/shard-I.json to --out, `verify` passes.
FAKE_SHARD = """import shutil, sys
a = sys.argv[1:]
if a[0] == "run":
    shutil.copy("fake/shard-%s.json" % a[a.index("--shard") + 1], a[a.index("--out") + 1])
"""


class TestSlowest(unittest.TestCase):
    def gate(self, *reports):
        """Run the gate over one fake shard per entry of `reports` ({module: seconds}, or a raw report text)."""
        tree = Path(tempfile.mkdtemp(prefix="zz-test-gate-shards-"))
        self.addCleanup(shutil.rmtree, tree, True)
        for d in ("ci", "fake", "out"):
            (tree / d).mkdir()
        (tree / "ci" / "shard.py").write_text(FAKE_SHARD)
        for i, r in enumerate(reports, 1):
            text = r if isinstance(r, str) else json.dumps({"tests": len(r), "seconds": r})
            (tree / "fake" / f"shard-{i}.json").write_text(text)
        p = run(tree, len(reports), tree / "out")
        self.assertEqual(p.returncode, 0, p.stdout + p.stderr)
        for i, r in enumerate(reports, 1):  # a report whose tests cannot be counted is named, not silently skipped
            if isinstance(r, str) and '"tests"' not in r:
                self.assertIn(f"shard-{i}.json not counted", p.stderr)
        return p.stdout, json.loads((tree / "out" / "summary.json").read_text())["slowest"]

    def test_slowest_top_twenty(self):
        secs = {f"test_{i:02}.py": float(i) for i in range(1, 26)}
        out, slow = self.gate(dict(list(secs.items())[::2]), dict(list(secs.items())[1::2]))
        self.assertEqual(slow, [{"module": f"test_{i:02}.py", "s": float(i)} for i in range(25, 5, -1)])
        lines = out.splitlines()
        at = next(i for i, ln in enumerate(lines) if ln.startswith("gate shards: 2 shards, 25 tests"))
        self.assertEqual(lines[at + 1:], [f"gate slowest: {m['s']} s {m['module']}" for m in slow])

    def test_slowest_missing_report(self):
        # self.gate asserts exit 0: with `verify` passing, only the reading of the reports could fail the gate
        for bad in ("{not json", "[]", '{"tests": 1}', '{"tests": 1, "seconds": {"test_x.py": null}}'):
            with self.subTest(bad=bad):
                _, slow = self.gate({"test_a.py": 2.0}, bad, {"test_b.py": 3.0})
                self.assertEqual(slow, [{"module": "test_b.py", "s": 3.0}, {"module": "test_a.py", "s": 2.0}])


if __name__ == "__main__":
    unittest.main()
