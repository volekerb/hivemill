#!/usr/bin/env python3
"""PR gate (T-2233): run only the tests a PR's change touches. The full suite runs on main after each merge.

  pr_gate.py [--list]      (run from the PR worktree)

base is $GATE_BASE, else the merge base of HEAD and origin/main. Steps, in order; the first failure stops the run and
its exit code is ours:
  py_compile  the changed .py files and bin/factory_cli.py
  affected    ci/affected.py --base BASE --run
  go build    go build ./... in go/
  go vet      go vet ./... in go/
  go test     the Go packages a changed file is in, plus every package of the module that imports one of them (also
              indirectly, or from its tests). Not run when no .go, go.mod or go.sum file changed; a changed go.mod or
              go.sum tests every package.
--list prints the chosen Python modules and Go packages and runs no step. go is $GO, else on PATH, else ~/.local/go/bin/go.
Stdlib only.
"""
import argparse
import json
import os
import shutil
import subprocess
import sys
import time

GO_DIR = "go"
BIN = "bin/factory_cli.py"


class GateError(Exception):
    """A command the selection needs failed; carries its exit code."""

    def __init__(self, message, code):
        super().__init__(message)
        self.code = code if code > 0 else 128 - code  # killed by signal N -> 128+N


def capture(cmd, cwd):
    try:
        r = subprocess.run(cmd, cwd=cwd, capture_output=True, text=True)
    except OSError as e:
        raise GateError("cannot run %s: %s" % (cmd[0], e), 127)
    if r.returncode != 0:
        raise GateError("%s failed (exit %d): %s" % (" ".join(cmd), r.returncode, r.stderr.strip()), r.returncode)
    return r.stdout


def call(cmd, cwd):
    """Run with output passed through; the exit code."""
    sys.stdout.flush()
    try:
        code = subprocess.run(cmd, cwd=cwd).returncode
    except OSError as e:
        print("pr gate: cannot run %s: %s" % (cmd[0], e), file=sys.stderr)
        return 127
    return code if code >= 0 else 128 - code


def go_bin():
    return os.environ.get("GO") or shutil.which("go") or os.path.expanduser("~/.local/go/bin/go")


def find_base(root):
    return os.environ.get("GATE_BASE") or capture(["git", "merge-base", "HEAD", "origin/main"], root).strip()


def changed_files(root, base):
    """Paths in `git diff base...HEAD`, deleted ones included (a rename is delete + add)."""
    out = capture(["git", "diff", "--name-only", "--no-renames", "-z", "%s...HEAD" % base], root)
    return [p for p in out.split("\0") if p]


def go_packages(root, files):
    """Import paths to `go test` for these changed files ([] when no Go file changed)."""
    names = [os.path.basename(f) for f in files]
    every = any(n in ("go.mod", "go.sum") for n in names)
    if not every and not any(n.endswith(".go") for n in names):
        return []
    mod_dir = os.path.join(root, GO_DIR)
    out = capture([go_bin(), "list", "-deps", "-json=ImportPath,Dir,Deps,TestImports,XTestImports,Module", "./..."], mod_dir)
    pkgs, dec, pos = {}, json.JSONDecoder(), 0
    while out[pos:].strip():  # a stream of JSON objects, not a list
        obj, pos = dec.raw_decode(out, len(out) - len(out[pos:].lstrip()))
        if obj.get("Module", {}).get("Main"):
            pkgs[obj["ImportPath"]] = obj
    if every:
        return sorted(pkgs)
    dirs = {os.path.realpath(os.path.join(root, os.path.dirname(f))) for f in files}
    changed = {p for p, o in pkgs.items() if os.path.realpath(o["Dir"]) in dirs}
    # Deps is transitive but leaves out test imports: a test import counts, with everything it depends on.
    reach = {p: {p} | set(o.get("Deps", [])) for p, o in pkgs.items()}
    chosen = []
    for p, o in pkgs.items():
        seen = set(reach[p])
        for t in o.get("TestImports", []) + o.get("XTestImports", []):
            seen |= reach.get(t, set())
        if seen & changed:
            chosen.append(p)
    return sorted(chosen)


def step(name, fn):
    t0 = time.monotonic()
    try:
        code = fn()
    except GateError as e:
        print("pr gate: %s" % e, file=sys.stderr)
        code = e.code
    sys.stderr.flush()
    print("pr gate: %s %.1f s exit %d" % (name, time.monotonic() - t0, code), flush=True)
    return code


def run_go_test(root, files):
    pkgs = go_packages(root, files)
    if not pkgs:
        print("pr gate: no Go package to test")
        return 0
    return call([go_bin(), "test"] + pkgs, os.path.join(root, GO_DIR))


def run_gate(root, base, files):
    py = [f for f in files if f.endswith(".py") and f != BIN and os.path.isfile(os.path.join(root, f))] + [BIN]
    go_dir = os.path.join(root, GO_DIR)
    steps = [
        ("py_compile", lambda: call([sys.executable, "-m", "py_compile"] + py, root)),
        ("affected", lambda: call([sys.executable, "ci/affected.py", "--base", base, "--run"], root)),
        ("go build", lambda: call([go_bin(), "build", "./..."], go_dir)),
        ("go vet", lambda: call([go_bin(), "vet", "./..."], go_dir)),
        ("go test", lambda: run_go_test(root, files)),
    ]
    for name, fn in steps:
        code = step(name, fn)
        if code:
            return code
    return 0


def list_selection(root, base, files):
    modules = capture([sys.executable, "ci/affected.py", "--base", base, "--list"], root).split("\n")
    packages = go_packages(root, files)
    print("Python modules:")
    print("\n".join("  " + m for m in modules if m) or "  (none)")
    print("Go packages:")
    print("\n".join("  " + p for p in packages) or "  (none)")
    return 0


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--list", action="store_true", help="print the chosen Python modules and Go packages, run nothing")
    a = ap.parse_args(argv)
    try:
        root = capture(["git", "rev-parse", "--show-toplevel"], os.getcwd()).strip()
        base = find_base(root)
        files = changed_files(root, base)
        return list_selection(root, base, files) if a.list else run_gate(root, base, files)
    except GateError as e:
        print("pr gate: %s" % e, file=sys.stderr)
        return e.code


if __name__ == "__main__":
    sys.exit(main())
