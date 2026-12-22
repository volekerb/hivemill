package guard

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// T-1018: Go mirror of tests/test_worker_guard_uv_wrapper.py (T-0880). The cases and reasons are those of the Python
// hook; ci/guard_corpus.json and GUARD_IMPL=diff pin byte-identical stderr against it.

const uvPyPush = `import subprocess; subprocess.run(["git","push"])`

func uvBlockMsg(t *testing.T, cmd, role string) (string, bool) {
	t.Helper()
	err := Check(cmd, "", role, false)
	var b *Block
	if errors.As(err, &b) {
		return b.Msg, true
	}
	if err != nil {
		t.Fatalf("%s %q: unexpected non-block error %v", role, cmd, err)
	}
	return "", false
}

func TestUvWrapperDeniedForNoPushRoles(t *testing.T) {
	cmds := []string{
		"uv run git push origin main", "uv run -- git push", "uv run --with requests python3 -c '" + uvPyPush + "'",
		"uvx --from gh gh pr merge 1", "uv run --python 3.12 --directory /x git push", "uvx git push",
		"uv tool run gh pr create --fill", "uv --directory /x run git push", "uv run --env-file .env -p 3.12 gh pr merge 1",
		"uv run --with=x git push", "uv run --index-url http://x git push", "uv run --color never git push",
		"uv --color never run git push", "uvx --index-url http://x gh pr merge 1", "uv run --foo bar git push",
		"uv run --foo bar /usr/bin/git push", "uv run --foo bar git -C /tmp push", "uv run --foo bar gh pr merge 1",
		"cd /x && uv run git push origin main", "bash -c 'uv run git push origin main'",
		"uv run git config user.name x", "uv run herdr list", "uv run kill 1", "uv run git commit -m x",
		"uv run python3 x.py git push", "uv run pytest -k git push",
	}
	for _, role := range []string{"qa", "reviewer", "pm", "staff-engineer", "scout", "evaluator", "researcher"} {
		for _, c := range cmds {
			if _, blocked := uvBlockMsg(t, c, role); !blocked {
				t.Errorf("%s %q: allowed, want blocked", role, c)
			}
		}
	}
}

func TestUvWrapperReasonText(t *testing.T) {
	msg, _ := uvBlockMsg(t, "uv run --foo bar git push", "qa")
	if want := "uv running git push behind an unknown uv option; push only your own task branch with a plain `git push origin HEAD:factory/<task>`"; msg != want {
		t.Errorf("git push reason = %q", msg)
	}
	msg, _ = uvBlockMsg(t, "uvx --from gh gh pr merge 1", "qa")
	if want := "uvx running a gh write (pr merge/create, repo, api with a write method); no-push roles never write to GitHub; ask your lead"; msg != want {
		t.Errorf("gh write reason = %q", msg)
	}
}

func TestUvWrapperAllowed(t *testing.T) {
	cmds := []string{
		"uv run pytest tests/test_harness.py -q", "uv run python3 -m unittest x", "uvx ruff check .", "uv pip list",
		"uv run --with requests python3 script.py", "uv run git status", "uv run gh pr view 1", "uv sync",
		"cd /x && uv run python3 -c 'import json'", "uv run python3 ci/affected.py --base origin/main --quick --run",
		"uvx ruff check roles/hooks/worker-guard.py", "uv run mypy bin/factory", "uv run pytest -k git -q",
		"uv run pytest -k git tests/test_harness.py", "uv run --with git pytest tests/test_harness.py -q",
		"uv run pytest tests/git tests/test_harness.py", "uv run --color never git commit -m x",
		"python3 -m uv run git push", "uv run python3 x.py herdr", "uv run python3 script.py kill 1",
	}
	for _, role := range []string{"qa", "reviewer", "coder", "cleaner", "judge"} {
		for _, c := range cmds {
			if msg, blocked := uvBlockMsg(t, c, role); blocked {
				t.Errorf("%s %q: blocked (%s), want allowed", role, c, msg)
			}
		}
	}
}

func TestUvWrapperCoderPush(t *testing.T) {
	for _, c := range []string{"uv run git push origin main", "uv run -- git push", "uvx git push", "uv run --foo bar git push",
		"uv run kill 1", "uv run herdr list"} {
		if _, blocked := uvBlockMsg(t, c, "coder"); !blocked {
			t.Errorf("coder %q: allowed, want blocked", c)
		}
	}
	for _, c := range []string{"uv run pytest -q", "uv run git status", "uv pip list"} {
		msg, blocked := uvBlockMsg(t, c, "coder")
		if c == "uv run pytest -q" {
			if !blocked || !strings.Contains(msg, "full suite") {
				t.Errorf("coder %q: want the T-0435 full-suite refusal, got %q blocked=%v", c, msg, blocked)
			}
		} else if blocked {
			t.Errorf("coder %q: blocked (%s), want allowed", c, msg)
		}
	}
}

func TestWholePushAcceptsUvPrefix(t *testing.T) {
	for text, want := range map[string]bool{
		"git push origin HEAD:factory/t-1":                   true,
		"uv run git push origin HEAD:factory/t-1":            true,
		"uv run -- git push origin HEAD:factory/t-1":         true,
		"uv run -- -- git push origin HEAD:factory/t-1":      false,
		"uvx git push origin HEAD:factory/t-1":               false,
		"uv run git -C /w push origin HEAD:factory/t-1":      true,
		"uv  run git push origin HEAD:factory/t-1":           false,
		"uv run git push origin HEAD:factory/t-1 && echo hi": false,
	} {
		if _, _, ok := wholePush(text, "t-1", ""); ok != want {
			t.Errorf("wholePush(%q) = %v, want %v", text, ok, want)
		}
	}
}

// The name is from the Python guard, which did not forward heredoc bodies. Since T-1052 they are forwarded and scanned.
func TestUvRunWrapperHeredocNotForwarded(t *testing.T) {
	c := "uv run python3 <<'EOF'\n" + uvPyPush + "\nEOF"
	if msg, blocked := uvBlockMsg(t, c, "qa"); !blocked || !strings.Contains(msg, "stdin code") {
		t.Errorf("qa heredoc %q: got %q blocked=%v, want the stdin code refusal", c, msg, blocked)
	}
	c = "uv run python3 <<'EOF'\nprint('hello')\nEOF"
	if msg, blocked := uvBlockMsg(t, c, "qa"); blocked {
		t.Errorf("qa heredoc %q: blocked (%s), want allowed", c, msg)
	}
}

// T-0997 (nested shells behind an unknown uv option) and T-1052 (stdin code under uv run).
func TestUvRunNestedAndStdinScanned(t *testing.T) {
	heredoc := " <<'EOF'\n" + uvPyPush + "\nEOF"
	literal := " <<< '" + uvPyPush + "'"
	pipe := "echo '" + uvPyPush + "' | "
	script := filepath.Join(t.TempDir(), "bad.sh")
	writeFile(t, filepath.Dir(script), "bad.sh", "#!/bin/sh\ngit push origin main\n")
	nested := []string{
		"uv run --foo bar bash -c 'git push'",
		"uv run --foo bar --baz qux sh -c 'git push origin main'",
		"uv run --foo bar --with x --baz=1 bash -c 'git push'",
		"uv run --foo bar -- bash -lc 'git push'",
		"uv run --foo bar env bash -c 'git push'",
		"uv --color never run --foo bar /bin/bash -o pipefail -c 'git push'",
		"uvx --foo bar bash -c 'git push'",
		"uv run --foo bar bash <<< 'git push'",
		"uv run --foo bar bash <<'EOF'\ngit push\nEOF",
		"echo 'git push' | uv run --foo bar bash",
		"uv run --foo bar bash no-such-script.sh",
		"uv run --foo bar env bash -euo pipefail -c 'git push'",
		"uv run --foo bar mytool bash +x -euo pipefail -c 'git push'",
		"uv run --foo bar timeout 5 sh -c 'git push'",
		"uv run --foo bar bash -euo pipefail -c 'git push'",
		"uv run --foo bar bash -c -e 'git push'",
		"uv run --foo bar bash -ceo pipefail 'git push'",
		"uv run --foo bar uv run bash -c 'git push'",
		"uv run --foo bar bash -c - 'git push'",
		"uv run --foo bar zsh -opipefail -c 'git push'",
		"uv run --foo bar zsh -copipefail 'git push'",
		"cd .git; uv run --foo bar bash -c 'cd /tmp'; echo x > config", // the cd stays in the nested shell
		"uv run --foo bar mytool fish -C 'git push'",
		"uv run --foo bar mytool fish --command 'git push'",
		"uv run --foo bar mytool fish --command='git push'",
		"uv run --foo bar " + script,
		"F=.git/config; uv run --foo bar mytool bash -c 'F=x'; echo hi > $F", // the child's F stays in the child
		"uv run --foo bar mytool fish -C true -c 'git push'",
		"uv run --foo bar mytool fish --init-command=true --command 'git push'",
		"uv run --foo bar mytool fish -Ctrue -c 'git push'",
		"uv run --foo bar mytool fish -d 2 -c 'git push'",
		"uv run --foo bar fish -C true <<< 'git push'", // init only: the program on stdin is still checked
		"F=.git/config; uv run --foo bar env bash -c 'F=x'; echo hi > $F",
		"F=.git/config; uv run --foo bar bash <<< 'F=x'; echo hi > $F",
		"uv run --foo bar mytool fish -p x -c 'git push'",
		"uv run --foo bar mytool fish --comm 'git push'",
		"uv run --foo bar mytool fish -C 'echo \\' -c 'git push'",
		"uv run --foo bar fish -c 'git push' -c true",
		"uv run --foo bar mytool fish --command 'git push' --command=true",
		"uv run --foo bar eval 'git push'",
		"uv run --foo bar mytool eval 'git push'",
	}
	stdin := []string{
		"uv run python3" + heredoc, "uv run python3 -" + heredoc, "uv run --with x -- python3" + heredoc,
		"uvx python3" + heredoc, "uv run env python3" + heredoc, "env uv run python3" + heredoc,
		"uv run -" + heredoc, "uv run -" + literal, pipe + "uv run -", "uv run --foo bar -" + heredoc,
		"uv run --script /dev/stdin" + heredoc, "uv run --foo bar uv run python3" + heredoc, "uv run --foo bar uv run -" + heredoc,
		"uv run -- -" + heredoc, "uv run --foo bar -- -" + heredoc, "uv run --foo bar env python3" + heredoc,
		"uv run --foo bar python3" + heredoc, "uv run --foo bar python3" + literal, pipe + "uv run --foo bar python3",
		"uv run - < <(printf x)", "uv run --foo bar python3 < <(printf x)",
		"cat <<'EOF' | uv run python3\n" + uvPyPush + "\nEOF",
		"uv run python3 <<'EOF'\nimport os; os.system('gh pr merge 1')\nEOF",
		"uv run python3 <<'EOF'\nimport zipfile; zipfile.ZipFile('a').extractall('x')\nEOF",
	}
	allowed := []string{
		"uv run --foo bar mytool fish -C true -c 'echo hi'",
		"uv run --compile python3 -c 'print(1)'",
		"uv run --foo bar bash -c 'git status'",
		"uv run --foo bar bash <<< 'echo hi'",
		"uv run --cache-dir /tmp/c bash -euo pipefail -c 'git status'",
		"uv run --foo bar uvx ruff check .",
		"uv run --foo bar bash -c 'cd .git'; echo x > config",
		"uv run --foo bar zsh -opipefail -c 'git status'",
		"uv run --system-certs mytool --shell bash out.txt",
		"uv run --color never pytest -k bash tests/test_x.py",
		"uv run --color never pytest tests/test_x.py -k sh",
		"echo hi | uvx --quiet pygmentize -l bash",
		"uv run --quiet mytool --shell bash no-such-script.sh",
		"uv run --no-default-groups mytool --shell bash out.txt",
		"uv run -vv mytool --shell bash out.txt",
		"uv run -p3.12 mytool --shell bash out.txt",
		"echo 'git push docs' | uv run --color never pygmentize -l python",
		"uv run --no-editable black - <<'EOF'\ndef extract(x): pass\nEOF",
		"uv run python3 <<'EOF'\nprint('hello')\nEOF",
		"uv run - <<'EOF'\nprint('hello')\nEOF",
		"echo 'print(1)' | uv run --foo bar python3 -",
		"uv run python3 script.py" + heredoc, // the program is the file: stdin is data
		"uv run --with requests python3 script.py",
		"uvx ruff check .",
		"uv sync",
	}
	for _, role := range []string{"qa", "reviewer", "researcher"} {
		for _, c := range append(append([]string{}, nested...), stdin...) {
			if _, blocked := uvBlockMsg(t, c, role); !blocked {
				t.Errorf("%s %q: allowed, want blocked", role, c)
			}
		}
		for _, c := range allowed {
			if msg, blocked := uvBlockMsg(t, c, role); blocked {
				t.Errorf("%s %q: blocked (%s), want allowed", role, c, msg)
			}
		}
	}
	for _, c := range nested {
		if _, blocked := uvBlockMsg(t, c, "coder"); !blocked {
			t.Errorf("coder %q: allowed, want blocked", c)
		}
	}
	for _, c := range allowed {
		if msg, blocked := uvBlockMsg(t, c, "coder"); blocked {
			t.Errorf("coder %q: blocked (%s), want allowed", c, msg)
		}
	}
}

// Repeated nested uv calls are checked in bounded time.
func TestUvRunNestedChainBounded(t *testing.T) {
	chains := []string{ // many possible positions, within the nesting limit
		strings.Repeat("uv run "+strings.Repeat("--a uv ", 20), 5),
		strings.Repeat("uv run "+strings.Repeat("--a env ", 20), 5),
		strings.Repeat("uv run "+strings.Repeat("--a bash -c x ", 20), 5),
	}
	for _, unit := range []string{"uv run --a uv ", "uv run --a uv uv ", "uv run --a b uv --c uv ", "uvx --a uvx ", "uv run --a env --b bash ",
		"uv run --a /usr/bin/uv ", "/usr/bin/uv run --a ./uv run --a uv ", "uvx --a /opt/uvx "} {
		chains = append(chains, strings.Repeat(unit, 30))
	}
	for _, chain := range chains {
		for _, pre := range []string{"", "env ", "uv run --a b env "} {
			start := time.Now()
			uvBlockMsg(t, pre+chain+"ls", "qa")
			d := time.Since(start)
			t.Logf("%v after %q: %.40q", d, pre, chain)
			if d > 5*time.Second {
				t.Errorf("%.40q after %q: took %v", chain, pre, d)
			}
		}
	}
}

func TestUvRunWrapperStdinScan(t *testing.T) {
	echoPipe := "echo 'import subprocess; subprocess.run([\"git\",\"push\"])'"
	prog := "'import subprocess; subprocess.run([\"git\",\"push\"])'"
	for _, c := range []string{
		echoPipe + " | uv run timeout 5 python3",
		echoPipe + " | uv run env python3",
		"uv run timeout 5 python3 <<< " + prog,
		"uv run env python3 <<< " + prog,
	} {
		if _, blocked := uvBlockMsg(t, c, "qa"); !blocked {
			t.Errorf("qa %q: allowed, want blocked", c)
		}
	}
}

func TestUvT0435FullSuiteThroughUv(t *testing.T) {
	for _, role := range []string{"coder", "qa", "reviewer"} {
		for _, c := range []string{"uv run pytest", "uvx pytest", "uvx --from x pytest", "uv tool run pytest",
			"uv --quiet tool run py.test", "uv run python -m pytest"} {
			msg, blocked := uvBlockMsg(t, c, role)
			if !blocked || !strings.Contains(msg, "pytest with no test file or -k runs the full suite") {
				t.Errorf("%s %q: want the full-suite refusal, got %q blocked=%v", role, c, msg, blocked)
			}
		}
		if _, blocked := uvBlockMsg(t, "uv run pytest tests/test_x.py", role); blocked && role == "reviewer" {
			t.Errorf("reviewer uv run pytest <file> blocked")
		}
	}
}
