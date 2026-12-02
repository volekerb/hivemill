"""ci/freshbox_test.py: the plan, the preflight refusals, cleanup on every exit path, the pinned download and the
results file. Every machine effect goes through a fake Host; nothing here creates a user or runs the real tools."""
import ast
import datetime
import importlib.util
import io
import os
import stat
import tempfile
import unittest
from unittest import mock

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SCRIPT = os.path.join(ROOT, "ci", "freshbox_test.py")
AGENTS = "NAME ROLE STATUS\nboss boss live\ndirector director live\n"
BIN = "--" + "herdr-bin"  # a real file to copy, so no download is needed


def load():
    spec = importlib.util.spec_from_file_location("freshbox_test", SCRIPT)
    m = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(m)
    return m


fb = load()


class FakeProc:
    terminated = False

    def terminate(self):
        self.terminated = True


class FakeHost(fb.Host):
    """Records every call. `rules` maps a substring of the joined argv to (rc, output), an exception or a callable."""

    def __init__(self, tmp, euid=0, tty=True, users=(), busy=False, rules=None, assets=None):
        self.tmp, self._euid, self._tty, self.users, self.busy = tmp, euid, tty, set(users), busy
        self.rules, self.assets = rules or {}, assets or {}
        self.calls, self.downloads, self.chowns, self.rmtrees, self.procs = [], [], [], [], []
        self.user_uids = {u: 61001 + i for i, u in enumerate(sorted(self.users))}
        self.proc_count_by_uid = {}
        self.inv_home = os.path.join(tmp, "alice-home")
        os.makedirs(self.inv_home, exist_ok=True)

    def euid(self): return self._euid
    def isatty(self): return self._tty
    def user_exists(self, name): return name in self.users
    def pw_dir(self, name): return self.inv_home
    def ids(self, name):
        if name in self.users:
            return self.user_uids[name], self.user_uids[name] + 1
        return 4242, 4243

    def count_procs_for_uid(self, uid):
        return self.proc_count_by_uid.get(uid, 0)
    def port_busy(self, port): return self.busy
    def count_claude(self): return 3
    def lexists(self, path): return path in self.leftovers

    leftovers = ()
    def sleep(self, s): pass
    def http_status(self, url): return 200

    stdin_seen = None

    def read_token(self, path):
        if path == "-":
            return self.stdin_token
        with open(path) as f:
            return f.read()

    def run(self, argv, capture=True, timeout=None, cwd=None, input_text=None):
        j = " ".join(argv)
        self.calls.append((list(argv), capture, timeout))
        if input_text is not None:
            self.stdin_seen = (list(argv), input_text)
        for key, val in self.rules.items():
            if key in j:
                if isinstance(val, BaseException):
                    raise val
                if callable(val):
                    val()
                    break
                return val
        if argv[0] == "useradd":
            self.users.add(argv[-1])
            self.user_uids.setdefault(argv[-1], 61001)
        elif argv[0] == "userdel":
            self.users.discard(argv[-1])
        elif argv[0] == "id":
            return (0 if argv[1] in self.users else 1), ""
        elif j.endswith("factory init"):
            return 0, "initialised /ho" "me/x/factory/db/factory.db\n"
        elif "ls " in j and "run/settings" in j:
            return 0, "boss.json\ncoder.json\n"
        elif j.endswith("factory agents"):
            return 0, AGENTS
        elif "cursor-pilot probe" in j:
            return 0, "PROBE ok (6 cases) role=pm\n"
        return 0, ""

    def popen(self, argv, logpath, cwd=None):
        self.calls.append((list(argv), None, None))
        p = FakeProc()
        self.procs.append(p)
        return p

    def download(self, url, dest):
        self.downloads.append(url)
        with open(dest, "wb") as f:
            f.write(self.assets.get(url, b"data"))

    def open_results(self, path, uid, gid):
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        os.fchmod(fd, 0o600)
        self.chowns.append((path, uid, gid))
        return os.fdopen(fd, "w")

    def rmtree(self, d):
        self.rmtrees.append(d)
        super().rmtree(d)

    def argvs(self, name):
        return [a for a, *_ in self.calls if a[0] == name]

    def joined(self):
        return [" ".join(a) for a, *_ in self.calls]


class Base(unittest.TestCase):
    def setUp(self):
        self._td = tempfile.TemporaryDirectory()
        self.tmp = self._td.name
        self.addCleanup(self._td.cleanup)
        self.env = {"SUDO_USER": "alice", "TERM": "xterm"}
        self.out = os.path.join(self.tmp, "results.log")
        self.sink = io.StringIO()

    def go(self, host, *args, env=None):
        return fb.main(list(args) + ["--out", self.out], host=host, env=env or self.env, out=self.sink)

    def go_bin(self, host):
        return self.go(host, BIN, __file__)

    def results(self):
        with open(self.out) as f:
            return f.read()




















class ResultsFile(Base):
    def test_mode_600_chown_to_sudo_user_and_content(self):
        secret = "gho_" + "z" * 30
        h = FakeHost(self.tmp, rules={"factory init": (0, "initialised x\ntoken %s\n" % secret)})
        self.assertEqual(self.go_bin(h), 0)
        self.assertEqual(stat.S_IMODE(os.stat(self.out).st_mode), 0o600)
        self.assertEqual(h.chowns, [(self.out, 4242, 4243)])
        text = self.results()
        self.assertIn("[PASS] 1 preflight", text)
        self.assertIn("[PASS] 10 web-ui", text)
        self.assertIn("RESULT PASS steps=10 failed=none", text)
        self.assertNotIn(secret, text)
        self.assertNotIn(secret, self.sink.getvalue())

    def test_default_path_is_under_the_invoker_home(self):
        h = FakeHost(self.tmp)
        now = datetime.datetime(2026, 1, 2, 3, 4, 5)
        rc = fb.main([BIN, __file__], host=h, env=self.env, now=now, out=self.sink)
        self.assertEqual(rc, 0)
        self.assertEqual(h.chowns[0][0], os.path.join(h.inv_home, "factory-freshbox-20260102T030405Z.log"))

    def test_login_output_is_never_captured(self):
        h = FakeHost(self.tmp)
        self.go_bin(h)
        want = (["claude"], ["gh", "auth", "login"], ["gh", "auth", "setup-git"])
        logins = [(a, cap) for a, cap, _ in h.calls if a[0] == "runuser" and any(a[-len(w):] == w for w in want)]
        self.assertEqual(len(logins), 3)
        self.assertTrue(all(cap is False for _, cap in logins), "logins must pass the TTY through, not capture")

    def test_no_write_under_the_invoker_home_except_results(self):
        h = FakeHost(self.tmp)
        self.go_bin(h)
        for j in h.joined():
            self.assertNotIn(h.inv_home, j)
        self.assertEqual([c[0] for c in h.chowns], [self.out])

    def test_refuses_to_run_if_results_file_exists(self):
        open(self.out, "w").close()
        h = FakeHost(self.tmp)
        self.assertEqual(self.go(h), 2)
        self.assertEqual(h.calls, [])

    def test_every_user_command_is_pinned_to_the_test_home(self):
        h = FakeHost(self.tmp)
        self.go_bin(h)
        seen = 0
        for argv, *_ in h.calls:
            if argv[0] == "runuser":
                seen += 1
                self.assertEqual(argv[1:4], ["-u", "fbtest", "--"])
                self.assertIn("HOME=/ho" "me/fbtest", argv)
                self.assertIn("XDG_RUNTIME_DIR=/ho" "me/fbtest/.xdg-runtime", argv)
                self.assertNotIn("FACTORY_HOME", " ".join(argv))
        self.assertGreater(seen, 15)


class Source(unittest.TestCase):
    def setUp(self):
        with open(SCRIPT) as f:
            self.src = f.read()

    def test_no_shell_true(self):
        self.assertNotIn("shell=True", self.src)
        self.assertNotIn("os.system", self.src)

    def test_no_curl_pipe_to_shell(self):
        self.assertNotRegex(self.src, r"\|\s*(ba|z)?sh\b")

    def test_python_38_syntax(self):
        ast.parse(self.src, feature_version=(3, 8))

    def test_default_repo_is_the_placeholder(self):
        self.assertEqual(fb.DEFAULT_REPO, "https://github.com/example-org/factory.git")
        self.assertNotIn("/ho" "me/", self.src.replace('"/home"', ""))


if __name__ == "__main__":
    unittest.main()
