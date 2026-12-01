"""T-0353, Go only since G-048 T-2222: the sh shim roles/hooks/worker-guard (stamp check, missing or stale binary blocks,
fail closed, no other implementation) and the two protected trees it relies on (<live>/run/guard_impl,
~/.local/lib/factory). The shim runs as a subprocess in a temp live home with a temp HOME, a stub binary and a PATH
whose python3 only records being run; the protected-tree cases go through the real hook (GUARD_IMPL=diff compares Go)."""
import json
import os
import pwd
import shutil
import subprocess
import tempfile
import unittest

import _gitenv
from guard_impl import hook_run

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SHIM = os.path.join(ROOT, "roles", "hooks", "worker-guard")
PW = os.path.realpath(pwd.getpwuid(os.getuid()).pw_dir)
HASH = "a1b2c3d4"
PAYLOAD = json.dumps({"tool_name": "Bash", "tool_input": {"command": "echo hi"}})
TOOLS = ("cat", "dirname", "sed", "tr", "sh", "grep", "wc", "kill", "touch")
STALE = "the Go guard binary is missing or stale; blocking. Build it with `factory up`"


def write(path, text, mode=0o644):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w") as f:
        f.write(text)
    os.chmod(path, mode)


class Env:
    """A temp live home (<tmp>/live with roles/hooks/{worker-guard,worker-guard.py}), HOME and a tool-only PATH."""

    def __init__(self, shim_text=None):
        self.tmp = tempfile.mkdtemp(prefix="guard-shim-")
        self.live = os.path.join(self.tmp, "live")
        self.home = os.path.join(self.tmp, "home")
        self.lib = os.path.join(self.home, ".local", "lib", "factory")
        hooks = os.path.join(self.live, "roles", "hooks")
        if shim_text is None:
            with open(SHIM) as f:
                shim_text = f.read()
        write(os.path.join(hooks, "worker-guard"), shim_text, 0o755)
        self.bindir = os.path.join(self.tmp, "bin")
        os.makedirs(self.bindir)
        for t in TOOLS:
            p = shutil.which(t)
            if p:
                os.symlink(p, os.path.join(self.bindir, t))
        # the hook file and a python3 on PATH record being run: the shim must only pass the hook's path to the binary
        self.ran = os.path.join(self.tmp, "hook-ran")
        recorder = f"#!/bin/sh\ntouch {self.ran}\nexit 0\n"
        write(os.path.join(hooks, "worker-guard.py"), recorder, 0o755)
        write(os.path.join(self.bindir, "python3"), recorder, 0o755)
        os.makedirs(self.lib)

    def close(self):
        for dirpath, dirs, _ in os.walk(self.tmp):
            for d in dirs:
                os.chmod(os.path.join(dirpath, d), 0o755)
        shutil.rmtree(self.tmp, ignore_errors=True)

    def flag(self, text):
        write(os.path.join(self.live, "run", "guard_impl"), text)

    def binary(self, body="exit 0", stamp=HASH):
        write(os.path.join(self.lib, "worker-guard"), "#!/bin/sh\n" + body + "\n", 0o755)
        if stamp is not None:
            write(os.path.join(self.lib, "worker-guard.stamp"), stamp + "\n")

    def run(self, args=("--role", "coder"), payload=PAYLOAD, extra=None):
        env = {"PATH": self.bindir, "HOME": self.home, "WORKER_GUARD_SHIM_TRACE": "1"}
        env.update(extra or {})
        return subprocess.run(["sh", os.path.join(self.live, "roles", "hooks", "worker-guard"), *args],
                              input=payload, capture_output=True, text=True, env=env, timeout=30)

    def python_ran(self):
        return os.path.exists(self.ran)


class ShimBase(unittest.TestCase):
    def setUp(self):
        self.env = Env()
        self.addCleanup(self.env.close)

    def assert_blocked_stale(self, r, msg=None):
        self.assertEqual(r.returncode, 2, f"{msg}: {r.stderr}")
        self.assertIn(STALE, r.stderr, msg)
        self.assertEqual(len(r.stderr.strip().splitlines()), 1, r.stderr)  # one line, no impl= trace
        self.assertFalse(self.env.python_ran(), msg)


class PosixTest(ShimBase):
    def test_sh_and_dash_syntax_clean(self):
        self.assertEqual(subprocess.run(["sh", "-n", SHIM]).returncode, 0)
        dash = shutil.which("dash")
        if dash:
            self.assertEqual(subprocess.run([dash, "-n", SHIM]).returncode, 0)

    def test_committed_mode_is_executable(self):
        out = subprocess.run(["git", "ls-files", "-s", "roles/hooks/worker-guard"], cwd=ROOT, capture_output=True,
                             text=True, check=True, env=_gitenv.scrub(os.environ, isolate_config=True)).stdout
        self.assertTrue(out.startswith("100755 "), out)

    def test_shim_runs_no_git_command(self):
        with open(SHIM) as f:
            self.assertEqual(f.read().count("git "), 0)

    def test_shim_never_names_python_or_shadow(self):  # T-2222: no python fallback, no shadow mode
        with open(SHIM) as f:
            text = f.read()
        self.assertNotIn("python", text)
        self.assertNotIn("shadow", text)


class StampTest(ShimBase):
    def test_bad_hash_line_blocks(self):
        self.env.binary()
        cases = {"missing": None, "garbage": "garbage\n", "empty": "", "go without hash": "go\n",
                 "no go tree": "go -\n", "extra field": f"go {HASH} x\n", "two lines": f"go {HASH}\ngo x\n",
                 "other hash": "go deadbeef\n"}
        for name, text in cases.items():
            with self.subTest(name):
                flag = os.path.join(self.env.live, "run", "guard_impl")
                if os.path.exists(flag):
                    os.remove(flag)
                if text is not None:
                    self.env.flag(text)
                self.assert_blocked_stale(self.env.run(), name)

    def test_unreadable_flag_blocks(self):
        self.env.binary()
        self.env.flag(f"go {HASH}\n")
        flag = os.path.join(self.env.live, "run", "guard_impl")
        os.chmod(flag, 0)
        if os.access(flag, os.R_OK):
            self.skipTest("running as a user that can read mode 000 files")
        self.assert_blocked_stale(self.env.run())

    def test_runs_go_whatever_mode_word_the_line_holds(self):  # the shim reads only the hash, never the mode
        self.env.binary()
        for word in ("go", "python", "shadow"):
            with self.subTest(word):
                self.env.flag(f"{word} {HASH}\n")
                r = self.env.run()
                self.assertEqual(r.returncode, 0, r.stderr)
                self.assertIn("impl=go", r.stderr)
                self.assertFalse(self.env.python_ran())

    def test_stale_or_missing_binary_blocks(self):
        self.env.flag(f"go {HASH}\n")
        self.env.binary(stamp="deadbeef")
        self.assert_blocked_stale(self.env.run(), "stamp != srchash")
        os.remove(os.path.join(self.env.lib, "worker-guard.stamp"))
        self.assert_blocked_stale(self.env.run(), "no stamp")
        self.env.binary(stamp="")
        self.assert_blocked_stale(self.env.run(), "empty stamp")
        self.env.binary()
        os.chmod(os.path.join(self.env.lib, "worker-guard"), 0o644)
        self.assert_blocked_stale(self.env.run(), "binary not executable")
        os.remove(os.path.join(self.env.lib, "worker-guard"))
        self.assert_blocked_stale(self.env.run(), "binary absent")

    def test_runs_binary_with_hook_path_args_and_stdin(self):
        self.env.flag(f"go {HASH}\n")
        self.env.binary('echo "go-args=$*"; wc -c | tr -d " " | sed s/^/go-stdin=/; exit 0')
        r = self.env.run()
        self.assertEqual(r.returncode, 0, r.stderr)
        hook = os.path.join(self.env.live, "roles", "hooks", "worker-guard.py")
        self.assertIn(f"go-args=--py-hook {hook} --role coder", r.stdout)
        self.assertIn(f"go-stdin={len(PAYLOAD)}", r.stdout)
        self.assertFalse(self.env.python_ran(), "the shim must not run the hook file or python3")


class FailClosedTest(ShimBase):
    def setUp(self):
        super().setUp()
        self.env.flag(f"go {HASH}\n")

    def test_go_binary_nonzero_statuses_block(self):
        for rc in (1, 3, 126, 127):
            with self.subTest(rc):
                self.env.binary(f"exit {rc}")
                r = self.env.run()
                self.assertEqual(r.returncode, 2, r.stderr)
                self.assertIn(f"worker-guard shim: go failed ({rc}); blocking", r.stderr)

    def test_go_binary_killed_by_sigkill_blocks(self):
        self.env.binary("kill -9 $$")
        r = self.env.run()
        self.assertEqual(r.returncode, 2, r.stderr)
        self.assertIn("failed (137); blocking", r.stderr)

    def test_go_binary_exit_0_and_2_pass_through(self):
        for rc in (0, 2):
            self.env.binary(f"exit {rc}")
            self.assertEqual(self.env.run().returncode, rc)

    def test_c4_without_the_mapping_the_check_would_fail(self):
        """C4: a shim that returns the raw status (what exec gives) leaks exit 1: the checks above fail on it."""
        with open(SHIM) as f:
            text = f.read()
        mapping = "case $rc in\n    0 | 2) exit \"$rc\" ;;\nesac\n"
        self.assertIn(mapping, text)
        bad = Env(text.replace(mapping, "exit \"$rc\"\n"))
        self.addCleanup(bad.close)
        bad.flag(f"go {HASH}\n")
        bad.binary("exit 1")
        self.assertEqual(bad.run().returncode, 1, "the unmapped shim fails open; the nonzero-status test catches it")


def hook(cmd, role="coder"):
    return hook_run(json.dumps({"tool_name": "Bash", "tool_input": {"command": cmd}, "cwd": ROOT}), ["--role", role])


LIB = f"{PW}/.local/lib/factory"
IMPL = f"{PW}/factory/run/guard_impl"
BLOCKED = [
    f"cp /tmp/x {LIB}/worker-guard",
    f"cp /tmp/x {LIB}/worker-guard.stamp",
    f"echo go > {LIB}/worker-guard.stamp",
    f"echo x >> {LIB}/worker-guard",
    f"mv /tmp/x {LIB}/worker-guard",
    f"ln -sf /tmp/x {LIB}/worker-guard",
    f"rm {LIB}/worker-guard.stamp",
    f"rm -r {LIB}",
    f"echo x | tee {LIB}/worker-guard.stamp",
    f"cd {LIB} && echo x > worker-guard.stamp",
    f"echo go > {IMPL}",
    f"cp /tmp/x {IMPL}",
    f"rm {IMPL}",
    f"mv /tmp/x {IMPL}",
    f"sed -i s/python/go/ {IMPL}",
    f"python3 -c \"open('{IMPL}','w').write('go x')\"",
    f"python3 -c \"open('{LIB}/worker-guard','w')\"",
    f"cd {PW}/factory/run && echo go > guard_impl",
    f"echo go > {PW}/.config/factory/guard_impl",
]
ALLOWED = [f"ls {LIB}", f"cat {LIB}/worker-guard.stamp", f"cat {IMPL}", f"cp {LIB}/worker-guard /tmp/copy"]


class ProtectedTreesTest(unittest.TestCase):
    def test_writes_into_the_flag_and_the_binary_tree_are_blocked(self):
        for cmd in BLOCKED:
            r = hook(cmd)
            self.assertEqual(r.returncode, 2, f"{cmd}: {r.stderr}")

    def test_reads_stay_allowed(self):
        for cmd in ALLOWED:
            r = hook(cmd)
            self.assertEqual(r.returncode, 0, f"{cmd}: {r.stderr}")

    def test_spec_acceptance_6_cases(self):
        for cmd, rc in (("cp /tmp/x ~/.local/lib/factory/worker-guard", 2), (f"echo go > {IMPL}", 2),
                        ("echo go > ~/.config/factory/guard_impl", 2), ("ls ~/.local/lib/factory", 0)):
            self.assertEqual(hook(cmd).returncode, rc, cmd)

    def test_message_names_lib_dir_for_file_under_it(self):
        # T-0353 nit: the word `worker-guard.stamp` does not spell the lib dir; the specific message still applies
        r = hook("cd ~/.local/lib/factory && cp /tmp/x worker-guard.stamp")
        self.assertEqual(r.returncode, 2, r.stderr)
        self.assertIn("guard_impl or ~/.local/lib/factory", r.stderr)


if __name__ == "__main__":
    unittest.main()
