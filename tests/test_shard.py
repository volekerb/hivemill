"""Tests for ci/shard.py: every test module lands in exactly one shard; verify catches gaps."""
import contextlib
import io
import json
import os
import re
import subprocess
import sys
import tempfile
import unittest
import unittest.mock
import uuid
from collections import Counter
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "ci"))

import shard  # noqa: E402

NAMES = ["test_%s.py" % c for c in "qwertyuiopasdfghjklzxcvbnm"] + ["test_a1.py", "test_a2.py", "test_b2.py"]


def assert_module_counts(self, mods, total, timings=None):
    """Each module appears once per shard, except split-by-id modules (T-1168) which appear on every shard."""
    timings = shard.load_timings() if timings is None else timings
    split = shard.split_modules(mods, timings, total)
    got = [m for s in range(1, total + 1) for m in shard.select(mods, s, total)]
    c = Counter(got)
    for m in mods:
        self.assertEqual(c[m], total if m in split else 1, "%s N=%d" % (m, total))


class SelectTest(unittest.TestCase):
    def test_every_module_in_exactly_one_shard(self):
        for total in range(1, 11):
            got = [m for s in range(1, total + 1) for m in shard.select(NAMES, s, total)]
            self.assertEqual(sorted(got), sorted(NAMES), "N=%d" % total)
            self.assertEqual(len(got), len(set(got)), "N=%d" % total)

    def test_real_tests_dir_partitions_for_n_1_to_10(self):
        mods = shard.all_modules()
        self.assertGreater(len(mods), 10)
        for total in range(1, 11):
            assert_module_counts(self, mods, total)

    def test_selection_is_deterministic_and_input_order_free(self):
        self.assertEqual(shard.select(NAMES, 2, 4), shard.select(list(reversed(NAMES)), 2, 4))

    def test_out_of_range_shard_rejected(self):
        for s, t in [(0, 4), (5, 4), (1, 0)]:
            with self.assertRaises(shard.ShardError):
                shard.select(NAMES, s, t)

    def test_cli_list_matches_select(self):
        out = subprocess.run([sys.executable, str(ROOT / "ci" / "shard.py"), "list", "--shard", "3", "--total", "4"],
                             capture_output=True, text=True, check=True).stdout.split()
        self.assertEqual(out, shard.select(shard.all_modules(), 3, 4))


class PackTest(unittest.TestCase):
    T = {"test_%s.py" % c: float(i * i % 37 + 1) for i, c in enumerate("qwertyuiopasdfghjklzxcvbnm")}
    MODS = sorted(T)

    def loads(self, bins, w):
        return [sum(w[m] for m in b) for b in bins]

    def test_packing_is_balanced_deterministic_and_input_order_free(self):
        a = shard.pack(self.MODS, 4, self.T)
        self.assertEqual(a, shard.pack(list(reversed(self.MODS)), 4, self.T))
        self.assertEqual(sorted(m for b in a for m in b), self.MODS)
        loads = self.loads(a, self.T)
        self.assertLessEqual(max(loads) - min(loads), max(self.T.values()))

    def test_ties_break_by_name_then_lowest_shard(self):
        self.assertEqual(shard.pack(["test_b.py", "test_a.py", "test_c.py"], 2, {}),
                         [["test_a.py", "test_c.py"], ["test_b.py"]])

    def test_missing_module_gets_the_median(self):
        w = shard.weights(["test_a.py", "test_b.py", "test_c.py", "test_new.py"],
                          {"test_a.py": 1.0, "test_b.py": 5.0, "test_c.py": 9.0})
        self.assertEqual(w["test_new.py"], 5.0)
        self.assertEqual(shard.weights(["test_x.py"], {}), {"test_x.py": 1.0})

    def test_exactly_once_for_n_1_to_10_with_timings(self):
        for total in range(1, 11):
            assert_module_counts(self, self.MODS, total, self.T)

    def test_checked_in_timings_pack_within_15_percent(self):
        mods = shard.all_modules()
        timings = shard.load_timings()
        self.assertTrue(timings, "ci/shard_timings.json is empty; regenerate it (docs/tests-and-ci.md)")
        w = shard.weights(mods, timings)
        bins = shard.pack(mods, 10, timings)
        self.assert_packed(w, self.loads(bins, w), bins)

    def assert_packed(self, w, loads, bins=None):
        """Pack rule for 10 shards. A module bigger than total/10*1.15 must sit alone on a shard, and the
        other 9 shards must still pack within 15% of their own mean (no flat max(limit, largest) bound).
        With bins given, the next biggest modules are peeled off in turn while each is over 1.15 times the mean of
        what is left over the shards left: each peeled module must sit alone, and the shards left must pack within
        15% of their own mean.
        Split-by-id modules (T-1168) are excluded from the greedy loads but listed on every shard; only the
        remaining modules are checked for the 15% bound."""
        keys = list(w.keys())
        sm = shard.split_modules(keys, w, 10)
        total_w, biggest = sum(w.values()), max(w.values())
        limit = total_w / 10 * 1.15
        if biggest <= limit:
            self.assertLessEqual(max(loads), limit, loads)
            return
        if sm:
            rest_total = sum(w[m] for m in keys if m not in sm)
            rest_limit = rest_total / 10 * 1.15
            packs = shard.pack(keys, 10, w)
            for b in packs:
                self.assertTrue(sm.issubset(set(b)), b)
            loads_rest = [sum(w[m] for m in b if m not in sm) for b in packs]
            self.assertLessEqual(max(loads_rest), rest_limit, (loads_rest, sm))
            return
        self.assertAlmostEqual(max(loads), biggest, msg="big module shares its shard: %s" % loads)
        rest = sorted(loads)[:-1]
        cut = (total_w - biggest) / 9 * 1.15
        if bins is not None and max(rest) > cut:
            # Modules over the bound of the shards left cannot be split: each may sit alone (zero-weight modules
            # aside), and the shards left are bound on their own. Ties break by name, and a bin is matched by the
            # set of weighted modules it holds, so equal weights cannot swap two modules.
            order = sorted(w, key=lambda m: (w[m], m), reverse=True)
            heavy = [frozenset(m for m in b if w[m] > 0) for b in bins]
            alone, left, shards = {frozenset([order[0]])}, total_w - biggest, 9
            for m in order[1:]:
                if shards <= 1 or w[m] <= left / shards * 1.15:
                    break
                self.assertIn(frozenset([m]), heavy, "over-bound module is not alone: %s in %s" % (m, bins))
                alone.add(frozenset([m]))
                left, shards = left - w[m], shards - 1
            others = [sum(w[m] for m in b) for b, h in zip(bins, heavy) if h not in alone]
            self.assertLessEqual(max(others), left / shards * 1.15, "over the bound of the shards left: %s" % loads)
            return
        self.assertLessEqual(max(rest), cut, loads)

    def test_oversize_rule_goes_red_on_unbalanced_rest_or_shared_big_shard(self):
        w = {"test_big.py": 100.0}
        w.update({"test_s%d.py" % i: 10.0 for i in range(9)})  # total 190, limit 21.85, biggest 100 > limit
        self.assert_packed(w, [100.0] + [10.0] * 9)  # alone + balanced rest: green
        with self.assertRaises(AssertionError):  # other work shares the big module's shard
            self.assert_packed(w, [110.0] + [10.0] * 8 + [0.0])
        with self.assertRaises(AssertionError):  # rest unbalanced: 40 > 90/9*1.15 = 11.5
            self.assert_packed(w, [100.0, 40.0] + [5.0] * 8)
        lone = dict(w, **{"test_s0.py": 13.0, "test_s1.py": 7.0})  # 13 > 90/9*1.15, but it is one module alone
        bins = [[m] for m in sorted(lone)]  # 10 modules, 10 shards
        self.assert_packed(lone, self.loads(bins, lone), bins)
        zero = dict(lone, **{"test_zero.py": 0.0})  # a zero-weight module beside sec changes nothing
        zbins = [b + ["test_zero.py"] if b == ["test_s0.py"] else b for b in bins]
        self.assert_packed(zero, self.loads(zbins, zero), zbins)
        with self.assertRaises(AssertionError):  # without bins a lone module gets no exemption
            self.assert_packed(lone, self.loads(bins, lone))
        shared = dict(lone, **{"test_s1.py": 6.0, "test_s2.py": 1.0})  # the second-biggest shares its shard
        bins = [["test_big.py"], ["test_s0.py", "test_s2.py"]] + [["test_s%d.py" % i] for i in (1, 3, 4, 5, 6, 7, 8)] + [[]]
        with self.assertRaisesRegex(AssertionError, "not alone"):
            self.assert_packed(shared, self.loads(bins, shared), bins)
        fits = dict(w, **{"test_s0.py": 11.0})  # second 11 <= 91/9*1.15: no exemption, 20 on one shard fails
        bins = [["test_big.py"], ["test_s0.py"], ["test_s1.py", "test_s2.py"]] + [["test_s%d.py" % i] for i in range(3, 9)] + [[]]
        with self.assertRaisesRegex(AssertionError, "shards left"):
            self.assert_packed(fits, self.loads(bins, fits), bins)
        uneven = {"test_big.py": 100.0, "test_second.py": 40.0}
        uneven.update({"test_s%d.py" % i: 5.0 for i in range(8)})  # the lone second does not excuse the other 8
        bins = [["test_big.py"], ["test_second.py"], ["test_s%d.py" % i for i in range(8)]] + [[]] * 7
        with self.assertRaises(AssertionError):
            self.assert_packed(uneven, self.loads(bins, uneven), bins)
        three = {"test_big.py": 100.0, "test_a.py": 40.0, "test_b.py": 30.0}  # two modules over the bound, each alone
        three.update({"test_s%d.py" % i: 5.0 for i in range(7)})
        bins = [[m] for m in sorted(three)]
        self.assert_packed(three, self.loads(bins, three), bins)
        bins = [["test_big.py"], ["test_a.py"], ["test_b.py", "test_s0.py"]] + [["test_s%d.py" % i] for i in range(1, 7)] + [[]]
        with self.assertRaisesRegex(AssertionError, "not alone"):  # the third module shares its shard
            self.assert_packed(three, self.loads(bins, three), bins)
        small = {"test_s%d.py" % i: 10.0 for i in range(10)}  # biggest <= limit: plain bound still applies
        self.assert_packed(small, [10.0] * 10)
        with self.assertRaises(AssertionError):
            self.assert_packed(small, [30.0] + [7.0] * 9)

    def test_real_modules_assigned_exactly_once_for_10_shards(self):
        mods = shard.all_modules()
        assert_module_counts(self, mods, 10)

    def test_checked_in_timings_have_no_stale_modules(self):
        self.assertEqual(sorted(set(shard.load_timings()) - set(shard.all_modules())), [])

    def test_timings_cli_merges_reports(self):
        with tempfile.TemporaryDirectory() as tmp:
            for i, sec in ((1, {"test_a.py": 2.5}), (2, {"test_b.py": 1.0})):
                Path(tmp, "s%d.json" % i).write_text(json.dumps({"shard": i, "seconds": sec}))
            out = os.path.join(tmp, "t.json")
            subprocess.run([sys.executable, str(ROOT / "ci" / "shard.py"), "timings", "--dir", tmp, "--out", out],
                           capture_output=True, text=True, check=True)
            self.assertEqual(json.loads(Path(out).read_text()), {"test_a.py": 2.5, "test_b.py": 1.0})


class VerifyTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.tests = os.path.join(self.tmp.name, "tests")
        os.mkdir(self.tests)
        for n in ["test_a.py", "test_b.py", "test_c.py"]:
            Path(self.tests, n).write_text("")
        self.reports = os.path.join(self.tmp.name, "r")
        os.mkdir(self.reports)

    def write(self, i, total, mods, tests=5):
        Path(self.reports, "shard-%d.json" % i).write_text(
            json.dumps({"shard": i, "total": total, "modules": mods, "tests": tests}))

    def test_complete_reports_pass_and_sum_tests(self):
        self.write(1, 2, ["test_a.py", "test_c.py"], 7)
        self.write(2, 2, ["test_b.py"], 3)
        summary, tests = shard.verify(self.reports, 2, self.tests)
        self.assertEqual(tests, 10)
        self.assertIn("3 modules, 10 tests across 2 shards", summary)

    def test_missing_shard_rejected(self):
        self.write(1, 2, ["test_a.py", "test_c.py"])
        with self.assertRaisesRegex(shard.ShardError, "missing shard reports: 2"):
            shard.verify(self.reports, 2, self.tests)

    def test_module_run_twice_rejected(self):
        self.write(1, 2, ["test_a.py", "test_b.py", "test_c.py"])
        self.write(2, 2, ["test_b.py"])
        with self.assertRaisesRegex(shard.ShardError, "ran twice=.*test_b"):
            shard.verify(self.reports, 2, self.tests)

    def test_module_never_run_rejected(self):
        self.write(1, 2, ["test_a.py"])
        self.write(2, 2, ["test_b.py"])
        with self.assertRaisesRegex(shard.ShardError, "never ran=.*test_c"):
            shard.verify(self.reports, 2, self.tests)

    def test_wrong_total_rejected(self):
        self.write(1, 3, ["test_a.py"])
        with self.assertRaises(shard.ShardError):
            shard.verify(self.reports, 2, self.tests)

    def test_only_expects_just_the_listed_modules(self):
        self.write(1, 2, ["test_a.py"])
        self.write(2, 2, [])
        summary, tests = shard.verify(self.reports, 2, self.tests, only={"test_a.py"})
        self.assertIn("1 modules, 10 tests across 2 shards", summary)

    def test_only_still_rejects_a_listed_module_that_never_ran(self):
        self.write(1, 2, ["test_a.py"])
        self.write(2, 2, [])
        with self.assertRaisesRegex(shard.ShardError, "never ran=.*test_b"):
            shard.verify(self.reports, 2, self.tests, only={"test_a.py", "test_b.py"})

    def test_cli_verify_only_file(self):
        self.write(1, 2, ["test_b.py"])
        self.write(2, 2, [])
        only = os.path.join(self.tmp.name, "only.txt")
        Path(only).write_text("test_b.py\n")
        r = subprocess.run([sys.executable, str(ROOT / "ci" / "shard.py"), "verify", "--total", "2", "--dir", self.reports,
                            "--only", only], capture_output=True, text=True)
        # the real tests/ dir is the reference, so only a listed module that exists there verifies
        self.assertEqual(r.returncode, 1, r.stdout)
        self.assertIn("unknown=['test_b.py']", r.stderr)


class RunTest(unittest.TestCase):
    def test_only_filters_the_shard_and_empty_selection_passes(self):
        with tempfile.TemporaryDirectory() as tmp:
            tests = os.path.join(tmp, "tests")
            os.mkdir(tests)
            Path(tests, "test_x.py").write_text("import unittest\nclass T(unittest.TestCase):\n    def test_1(self): pass\n")
            Path(tests, "test_y.py").write_text("import unittest\nclass T(unittest.TestCase):\n    def test_2(self): self.fail('x')\n")
            out = os.path.join(tmp, "o.json")
            cwd = os.getcwd()
            try:
                with contextlib.redirect_stderr(io.StringIO()):
                    rc = shard.run_shard(1, 1, out, tests, only={"test_x.py"})
                    rc_empty = shard.run_shard(1, 1, out + "2", tests, only=set())
            finally:
                os.chdir(cwd)
                sys.path[:] = [p for p in sys.path if p not in (tests, tmp)]
                for m in ("test_x", "test_y"):
                    sys.modules.pop(m, None)
            self.assertEqual((rc, json.loads(Path(out).read_text())["modules"]), (0, ["test_x.py"]))
            self.assertEqual((rc_empty, json.loads(Path(out + "2").read_text())["modules"]), (0, []))

    def test_run_writes_report_with_modules_and_count(self):
        with tempfile.TemporaryDirectory() as tmp:
            tests = os.path.join(tmp, "tests")
            os.mkdir(tests)
            Path(tests, "test_x.py").write_text(
                "import unittest\nfrom pkg import val\nclass T(unittest.TestCase):\n    def test_1(self): self.assertEqual(val, 1)\n    def test_2(self): pass\n")
            Path(tests, "test_y.py").write_text(
                "import unittest\nclass T(unittest.TestCase):\n    def test_3(self): self.fail('x')\n")
            os.mkdir(os.path.join(tmp, "pkg"))
            Path(tmp, "pkg", "__init__.py").write_text("val = 1\n")
            out = os.path.join(tmp, "o.json")
            cwd = os.getcwd()
            try:
                with contextlib.redirect_stderr(io.StringIO()):
                    rc1 = shard.run_shard(1, 2, out, tests)
                    rep1 = json.loads(Path(out).read_text())
                    rc2 = shard.run_shard(2, 2, out, tests)
                    rep2 = json.loads(Path(out).read_text())
            finally:
                os.chdir(cwd)
                sys.path[:] = [p for p in sys.path if p not in (tests, tmp)]
                sys.modules.pop("pkg", None)
                for m in ("test_x", "test_y"):
                    sys.modules.pop(m, None)
        self.assertEqual((rc1, rep1["modules"], rep1["tests"]), (0, ["test_x.py"], 2))
        self.assertEqual((rc2, rep2["modules"], rep2["tests"]), (1, ["test_y.py"], 1))


class SplitModuleTest(unittest.TestCase):
    """T-1168: one oversized module's test ids are split across shards (round-robin on sorted ids)."""

    def test_shard_of_test_ids_matches_t1039_rule(self):
        ids = ["a", "b", "c", "d", "e"]
        shards = [shard.shard_of_test_ids(ids, i, 3) for i in (1, 2, 3)]
        flat = [x for s in shards for x in s]
        self.assertEqual(sorted(flat), sorted(ids))
        self.assertEqual(len(flat), len(set(flat)))
        self.assertEqual(shards[1], [ids[1], ids[4]])  # positions 1,4 -> shard 2

    def test_verify_split_module_across_shards(self):
        mod = "test_split_demo.py"
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        tests = os.path.join(tmp.name, "tests")
        os.mkdir(tests)
        lines = (
            "import unittest\n"
            "class T(unittest.TestCase):\n"
            + "".join("    def test_%d(self): pass\n" % i for i in range(7))
        )
        Path(tests, mod).write_text(lines)
        full = shard.collect_test_ids(mod, tests)
        self.assertEqual(len(full), 7)
        timings = {mod: 9999.0, "test_z.py": 1.0}
        old_split = shard.SPLIT_TEST_IDS_MODULES
        try:
            shard.SPLIT_TEST_IDS_MODULES = frozenset({mod})
            self.assertIn(mod, shard.split_modules([mod, "test_z.py"], timings, 3))
            for i in (1, 2, 3):
                chunk = shard.shard_of_test_ids(full, i, 3)
                rpath = os.path.join(tmp.name, "shard-%d.json" % i)
                Path(rpath).write_text(json.dumps({
                    "shard": i, "total": 3, "modules": [mod],
                    "tests": len(chunk), "seconds": {mod: 1.0},
                    "test_ids": {mod: chunk},
                }))
            repdir = tmp.name
            summary, n = shard.verify(repdir, 3, tests, only={mod})
        finally:
            shard.SPLIT_TEST_IDS_MODULES = old_split
        self.assertEqual(n, 7)
        self.assertIn("7 tests across 3 shards", summary)

    def test_verify_split_module_rejects_duplicate_test_id_across_shards(self):
        uid = uuid.uuid4().hex[:8]
        mod = "test_split_dup_%s.py" % uid
        base = mod[:-3]
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        tests = os.path.join(tmp.name, "tests")
        os.mkdir(tests)
        Path(tests, mod).write_text(
            "import unittest\nclass T(unittest.TestCase):\n"
            + "".join("    def test_%d(self): pass\n" % i for i in range(4)))
        full = shard.collect_test_ids(mod, tests)
        sys.modules.pop(base, None)
        old_split = shard.SPLIT_TEST_IDS_MODULES
        try:
            shard.SPLIT_TEST_IDS_MODULES = frozenset({mod})
            good1 = shard.shard_of_test_ids(full, 1, 2)
            good2 = shard.shard_of_test_ids(full, 2, 2)
            bad2 = good2 + good1[:1]
            for i, chunk in ((1, good1), (2, bad2)):
                Path(os.path.join(tmp.name, "shard-%d.json" % i)).write_text(json.dumps({
                    "shard": i, "total": 2, "modules": [mod], "tests": len(chunk),
                    "seconds": {mod: 1.0}, "test_ids": {mod: chunk},
                }))
            with self.assertRaisesRegex(shard.ShardError, "id coverage wrong"):
                shard.verify(tmp.name, 2, tests, only={mod})
        finally:
            shard.SPLIT_TEST_IDS_MODULES = old_split
            sys.modules.pop(base, None)


class ScopeAndJobsTest(unittest.TestCase):
    """Owner 2026-11-17: a PR run stays near 10 minutes; the deep run (workflow_dispatch) runs everything."""

    MODS = ["test_a.py", "test_guard_diff.py", "test_priv_guard.py", "test_worker_guard_x.py", "test_guard_build.py"]

    def test_deep_run_drops_nothing(self):
        self.assertEqual(shard.scoped_out(self.MODS, env={"SHARD_DEEP": "true", "SHARD_BASE": "abc"}, changed=[]), frozenset())

    def test_corpus_module_is_deep_only_everywhere_else(self):
        self.assertEqual(shard.scoped_out(self.MODS, env={}), frozenset({"test_guard_diff.py"}))
        self.assertEqual(shard.scoped_out(self.MODS, only={"test_a.py"}, env={"SHARD_BASE": "abc"}, changed=[]),
                         frozenset({"test_guard_diff.py"}))

    def test_full_mode_runs_guard_modules_only_for_a_guard_path(self):
        env = {"SHARD_BASE": "abc"}
        dropped = shard.scoped_out(self.MODS, env=env, changed=["bin/factory_cli.py", "docs/x.md"])
        self.assertEqual(dropped, frozenset(self.MODS) - {"test_a.py"})
        for path in ("roles/hooks/worker" + "-guard.py", "roles/settings/coder.json", "ci/guard_diff.py", "ci/shard.py",
                     ".github/workflows/tests.yml", "go/internal/guard/x.go", "go/cmd/worker" + "-guard/main.go",
                     "go/internal/shlex/lex.go", "tests/test_worker_guard_x.py", "tests/harness.py", "tests/guard_impl.py"):
            self.assertEqual(shard.scoped_out(self.MODS, env=env, changed=[path]), frozenset({"test_guard_diff.py"}), path)

    def test_unknown_diff_keeps_the_guard_modules(self):
        with tempfile.TemporaryDirectory() as d:  # not a git repo: the diff cannot be read
            self.assertIsNone(shard.changed_paths("abc", root=d))
        self.assertEqual(shard.scoped_out(self.MODS, env={"SHARD_BASE": "0" * 40}), frozenset({"test_guard_diff.py"}))

    def test_default_jobs(self):
        with unittest.mock.patch.dict(os.environ, {"SHARD_JOBS": "3"}):
            self.assertEqual(shard.default_jobs(), 3)
        with unittest.mock.patch.dict(os.environ, {"SHARD_JOBS": ""}):
            self.assertTrue(1 <= shard.default_jobs() <= 4)

    def _tree(self, d, red=False):
        tests = os.path.join(d, "tests")
        os.mkdir(tests)
        for name in ("test_p1.py", "test_p2.py", "test_p3.py"):
            body = "self.assertTrue(%s)" % ("False" if red and name == "test_p2.py" else "True")
            Path(tests, name).write_text("import unittest\nclass T(unittest.TestCase):\n    def test_x(self):\n        %s\n" % body)
        return tests

    def _run(self, tests, out, jobs):
        cmd = [sys.executable, shard.__file__, "run", "--shard", "1", "--total", "1", "--out", out, "--jobs", str(jobs)]
        env = dict(os.environ, SHARD_DEEP="true")
        code = ("import sys; sys.path.insert(0, %r); import shard; "
                "sys.exit(shard.run_shard(1, 1, %r, tests_dir=%r, jobs=%d))" % (os.path.dirname(shard.__file__), out, tests, jobs))
        return subprocess.run([sys.executable, "-c", code], env=env, capture_output=True, text=True)

    def test_parallel_run_matches_the_serial_report(self):
        with tempfile.TemporaryDirectory() as d:
            tests = self._tree(d)
            reports = []
            for jobs in (1, 3):
                out = os.path.join(d, "r%d.json" % jobs)
                r = self._run(tests, out, jobs)
                self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
                with open(out) as f:
                    reports.append(json.load(f))
            self.assertEqual(reports[0]["modules"], reports[1]["modules"])
            self.assertEqual(reports[0]["tests"], 3)
            self.assertEqual(reports[1]["tests"], 3)
            self.assertEqual(sorted(reports[1]["seconds"]), ["test_p1.py", "test_p2.py", "test_p3.py"])

    def test_parallel_run_is_red_when_one_module_fails(self):
        with tempfile.TemporaryDirectory() as d:
            tests = self._tree(d, red=True)
            r = self._run(tests, os.path.join(d, "r.json"), 3)
            self.assertEqual(r.returncode, 1, r.stdout + r.stderr)
            self.assertIn("failed modules: test_p2.py", r.stderr)


if __name__ == "__main__":
    unittest.main()
