"""Setup shared by the tests that run a sandboxed spawn."""

MARKER = "zz-test-token-marker-5c1e9d"
ROLE_NAMES = {"lead": "zz-lead", "reviewer": "zz-reviewer", "qa": "zz-qa", "coder": "zz-coder"}


def cwd_of(env, role):
    return str(env.home_dir / "worktrees" / f"w-{role}")


def spawn_args(env, role, name=None, cwd=True):
    a = ["spawn", role, "--name", name or ROLE_NAMES[role], "--goal", "G-001", "--team", "g-001-a"]
    if cwd and role != "lead":
        a += ["--cwd", cwd_of(env, role)]
    return a


def prep(env, fake_unshare=True):
    """Stubs and files a sandboxed spawn needs: a fake claude, a fake unshare (userns ok), the three token files
    (dummy content: MARKER), and one cwd per worker role (qa/coder get a .git directory = a per-task clone)."""
    claude = env.stub_bin / "claude"
    claude.write_text("#!/bin/sh\nexit 0\n")
    claude.chmod(0o755)
    if fake_unshare:
        unshare = env.stub_bin / "unshare"
        unshare.write_text("#!/bin/sh\nexit 0\n")
        unshare.chmod(0o755)
    tdir = env.user_home / ".config" / "factory"
    tdir.mkdir(parents=True)
    for name in ("worker-oauth-token", "gh-worker-ro-token", "gh-worker-rw-token"):
        (tdir / name).write_text(MARKER + "\n")
        (tdir / name).chmod(0o600)
    # the repo the helper is scoped to is set here, not read from the checkout's origin (a CI checkout has another URL shape)
    env.sql("INSERT INTO config(key,value) VALUES('worker_gh_repos','volekerb/hivemill') "
            "ON CONFLICT(key) DO UPDATE SET value=excluded.value")
    env.seed_goal()
    env.seed_team(lead="zz-lead")
    for role in ("reviewer", "qa", "coder"):
        wt = env.home_dir / "worktrees" / f"w-{role}"
        wt.mkdir(parents=True)
        if role != "reviewer":
            (wt / ".git").mkdir()
