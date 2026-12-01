"""Remaining host-wide Python test-slot safeguards during native migration."""
import fcntl
import os
import tempfile
import unittest
from pathlib import Path

import _slot


class SlotTests(unittest.TestCase):
    def setUp(self):
        self.dir = Path(tempfile.mkdtemp(prefix="zz-test-slots-"))
        self.addCleanup(__import__("shutil").rmtree, self.dir, True)
        # fresh slot state, so a slot the real full run took at load time is neither closed nor counted here
        for name, fresh in (("_held", []), ("_modules", set()), ("_taken", False)):
            self.addCleanup(setattr, _slot, name, getattr(_slot, name))
            setattr(_slot, name, fresh)
        self.addCleanup(_slot.release)
        self.out = open(os.devnull, "w")
        self.addCleanup(self.out.close)
        self.waits = []

    def modules(self, n):
        return {f"zz_mod_{i}" for i in range(n)}

    def feed(self, n, env, **kw):
        for m in sorted(self.modules(n)):
            _slot.note_module(m, env=env, directory=self.dir, n=2, out=self.out, **kw)

    def held(self):
        return sum(1 for f in _slot._held)

    def test_targeted_run_takes_no_slot(self):
        self.feed(_slot.FULL_RUN_MODULES, {})
        self.assertEqual(self.held(), 0)
        self.assertEqual(list(self.dir.glob("*")), [])

    def test_full_run_takes_a_slot(self):
        self.feed(_slot.FULL_RUN_MODULES + 1, {})
        self.assertEqual(self.held(), 1)
        self.assertEqual((self.dir / "slot-0.lock").read_text().strip(), str(os.getpid()))

    def test_ci_takes_no_slot(self):
        self.feed(_slot.FULL_RUN_MODULES + 20, {"CI": "true"})
        self.assertEqual(self.held(), 0)

    def test_third_full_run_waits_until_a_slot_frees(self):
        # two other processes hold both slots (flock is per open file description, so two opens in this process do too)
        others = [open(self.dir / f"slot-{i}.lock", "a+") for i in range(2)]
        for f in others:
            fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
        ticks = []

        def sleep(_s):
            ticks.append(1)
            if len(ticks) == 3:  # a slot frees while the third run waits
                others[1].close()

        clock = iter(range(0, 1000)).__next__
        got = _slot.acquire(self.dir, 2, wait_max=600, sleep=sleep, clock=clock, out=self.out)
        self.assertEqual(got, 1)
        self.assertEqual(len(ticks), 3)
        others[0].close()

    def test_require_never_runs_slotless(self):
        """T-0515: the gate's mode: past wait_max it returns None with an ERROR and does not say 'running without one'."""
        others = [open(self.dir / f"slot-{i}.lock", "a+") for i in range(2)]
        for f in others:
            fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
        out = Path(self.dir / "out.txt").open("w+")
        clock = iter(range(0, 100000, 10)).__next__
        got = _slot.acquire(self.dir, 2, wait_max=100, sleep=lambda s: None, clock=clock, out=out, require=True)
        self.assertIsNone(got)
        out.seek(0)
        text = out.read()
        self.assertIn("ERROR: no test slot free after 100 s; not running without one", text)
        self.assertNotIn("running without one\n", text.replace("not running without one", ""))
        out.close()
        for f in others:
            f.close()
        self.assertEqual(_slot.acquire(self.dir, 2, wait_max=0, out=self.out, require=True), 0)  # free again: taken

    def test_slot_held_by_a_parent_is_not_taken_again(self):
        self.feed(_slot.FULL_RUN_MODULES + 20, {"FACTORY_TEST_SLOT_HELD": "1"})
        self.assertEqual(self.held(), 0)

    def test_waits_then_runs_anyway_with_a_warning(self):
        others = [open(self.dir / f"slot-{i}.lock", "a+") for i in range(2)]
        for f in others:
            fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
        out = Path(self.dir / "out.txt").open("w+")
        clock = iter(range(0, 100000, 10)).__next__
        got = _slot.acquire(self.dir, 2, wait_max=100, notice=30, sleep=lambda s: None, clock=clock, out=out)
        self.assertIsNone(got)
        out.seek(0)
        text = out.read()
        self.assertIn("waiting for a test slot", text)
        self.assertIn("WARNING: no test slot free after 100 s", text)
        self.assertGreaterEqual(text.count("waiting for a test slot"), 2)  # repeated every 30 s
        out.close()
        for f in others:
            f.close()

    def test_pre_held_slot_survives_the_slot_tests(self):
        # the slot a real full run took at load time must not be closed by this class's setUp/cleanup
        real = open(self.dir / "pre.lock", "a+")
        self.addCleanup(real.close)
        outer_held, outer_modules, outer_taken = _slot._held, _slot._modules, _slot._taken
        # emulate the real run: undo this test's isolation, take a slot, then run a nested SlotTests setUp/cleanup
        suite = unittest.TestSuite([SlotTests("test_full_run_takes_a_slot")])
        _slot._held = [real]
        result = unittest.TestResult()
        suite.run(result)
        self.assertEqual(result.errors + result.failures, [])
        self.assertEqual(_slot._held, [real])
        self.assertFalse(real.closed)
        _slot._held, _slot._modules, _slot._taken = outer_held, outer_modules, outer_taken

    def test_slot_count_from_env(self):
        old = os.environ.get("FACTORY_TEST_SLOTS")
        self.addCleanup(lambda: os.environ.pop("FACTORY_TEST_SLOTS", None) if old is None else os.environ.update(FACTORY_TEST_SLOTS=old))
        os.environ["FACTORY_TEST_SLOTS"] = "5"
        self.assertEqual(_slot.slot_count(), 5)


_LOAD_PIN = {}


def setUpModule():
    """T-0905 (M16816): local runs are load-gated; pin load1 low so these tests do not depend on the box's real load."""
    _LOAD_PIN["old"] = os.environ.get("FACTORY_LOADAVG")
    os.environ["FACTORY_LOADAVG"] = "0"


def tearDownModule():
    if _LOAD_PIN["old"] is None:
        os.environ.pop("FACTORY_LOADAVG", None)
    else:
        os.environ["FACTORY_LOADAVG"] = _LOAD_PIN["old"]



class FullRunThresholdTests(unittest.TestCase):
    def test_real_module_count_exceeds_the_full_run_threshold(self):
        # if the suite shrinks below FULL_RUN_MODULES, a full run would silently stop taking a slot
        mods = {p.stem for p in Path(__file__).parent.glob("test_*.py") if "FactoryTestCase" in p.read_text()}
        self.assertGreater(len(mods), _slot.FULL_RUN_MODULES)

    def test_slot_usage_probe_sees_a_held_slot_and_leaves_it_alone(self):
        # Shared flock probes must not release an existing exclusive holder.
        d = Path(tempfile.mkdtemp(prefix="zz-test-slots-"))
        self.addCleanup(__import__("shutil").rmtree, d, True)
        holder = open(d / "slot-0.lock", "a+")
        self.addCleanup(holder.close)
        fcntl.flock(holder, fcntl.LOCK_EX | fcntl.LOCK_NB)
        probe = open(d / "slot-0.lock", "a+")
        self.addCleanup(probe.close)
        with self.assertRaises(BlockingIOError):
            fcntl.flock(probe, fcntl.LOCK_SH | fcntl.LOCK_NB)
        holder.close()
        fcntl.flock(probe, fcntl.LOCK_SH | fcntl.LOCK_NB)


class ShrinkingSuiteTests(unittest.TestCase):
    def test_threshold_tracks_remaining_modules(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            self.assertEqual(_slot.full_run_threshold(root), 0)
            for n in range(1, 54):
                (root / f"test_case_{n}.py").write_text("class Case(FactoryTestCase): pass\n")
                self.assertEqual(_slot.full_run_threshold(root), min(50, n - 1))
            # Removing modules must lower the threshold again.
            for path in sorted(root.glob("test_*.py"))[2:]:
                path.unlink()
            self.assertEqual(_slot.full_run_threshold(root), 1)

    def test_unknown_inventory_takes_slot_conservatively(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "test_broken.py").write_text("class unfinished(")
            self.assertEqual(_slot.full_run_threshold(root), 0)
            (root / "test_broken.py").write_bytes(b"\xff")
            self.assertEqual(_slot.full_run_threshold(root), 0)


if __name__ == "__main__":
    unittest.main()
