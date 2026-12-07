package hm

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// prContractDeadline bounds one PR wrapper contract (sub)test, from runner setup
// to the last command, so a hang fails that test by name instead of running
// into the package timeout. prContractGrace is how long a body that ignores the
// cancelled context may keep running before the watchdog stops the binary.
const (
	prContractDeadline = 30 * time.Second
	prContractGrace    = 5 * time.Second
)

// watchDeadline watches a body that runs on the caller's goroutine. When d
// passes before stop, it calls onDeadline with a message naming the test and
// the deadline, then cancels the returned context so context-aware fakes fail
// at once. When the body is still running grace after that, it calls onStuck
// with the same message. stop ends the watch and returns once the watchdog has
// exited, so no callback runs after it.
func watchDeadline(name string, d, grace time.Duration, onDeadline, onStuck func(string)) (context.Context, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done, exited := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		if !waitOrDone(done, d) {
			return
		}
		msg := fmt.Sprintf("%s: deadline of %s exceeded", name, d)
		onDeadline(msg)
		cancel()
		if waitOrDone(done, grace) {
			onStuck(msg)
		}
	}()
	return ctx, func() {
		close(done)
		<-exited
		cancel()
	}
}

// waitOrDone reports whether d passed without done closing; a body that
// finishes as the timer fires counts as done.
func waitOrDone(done <-chan struct{}, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-done:
		return false
	case <-timer.C:
	}
	select {
	case <-done:
		return false
	default:
		return true
	}
}

// prContractContext starts the deadline watch for t. The test body keeps
// running on the test goroutine; the watchdog only reports through t.Error,
// which is safe from any goroutine, and stops the binary with every
// goroutine's stack when the body ignores the cancelled context.
func prContractContext(t *testing.T) context.Context {
	t.Helper()
	ctx, stop := watchDeadline(t.Name(), prContractDeadline, prContractGrace,
		func(msg string) { t.Error(msg) },
		func(msg string) {
			buf := make([]byte, 1<<20)
			panic(msg + "\n" + string(buf[:runtime.Stack(buf, true)]))
		})
	t.Cleanup(stop)
	return ctx
}

func prContractRunner(t *testing.T) (*Runner, *SQLite, *string, *int) {
	t.Helper()
	ctx := prContractContext(t)
	r, s := testRunner(t, "contract-coder")
	if _, err := s.db.Exec(`INSERT INTO agents(name,role,goal_id,task_id,status) VALUES('contract-coder','task','G-001','T-0001','live')`); err != nil {
		t.Fatal(err)
	}
	branch := "factory/t-0001"
	calls := 0
	r.Tools.Git = func(string, ...string) (int, string, string) {
		if err := ctx.Err(); err != nil {
			return 1, "", "deadline: " + err.Error()
		}
		return 0, branch, ""
	}
	r.Tools.GH = func(string, ...string) (int, string, string) {
		if err := ctx.Err(); err != nil {
			return 1, "", "deadline: " + err.Error()
		}
		calls++
		return 0, "https://github.com/zz-test/www/pull/7\n", ""
	}
	return r, s, &branch, &calls
}
func TestPRWrapperRecordedBranchAndRoleBoundaries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, branch, recorded, role string
		allow                        bool
	}{
		{"own", "factory/t-0001", "", "task", true},
		{"coder", "factory/t-0001", "", "coder", true},
		{"recorded version", "factory/t-0001-v2", "factory/t-0001-v2", "task", true},
		{"unrecorded version", "factory/t-0001-v2", "", "task", false},
		{"foreign", "factory/t-0002-v2", "factory/t-0002-v2", "task", false},
		{"suffix", "factory/t-0001-v2-extra", "factory/t-0001-v2-extra", "task", false},
		{"prefix", "other/t-0001-v2", "other/t-0001-v2", "task", false},
		{"id suffix", "factory/t-00011", "factory/t-00011", "task", false},
		{"qa", "factory/t-0001", "", "qa", false},
		{"owner", "factory/t-0001", "", "owner", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, s, branch, calls := prContractRunner(t)
			*branch = tc.branch
			if _, err := s.db.Exec(`UPDATE tasks SET branch=? WHERE id='T-0001'`, tc.recorded); err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.Exec(`UPDATE agents SET role=? WHERE name='contract-coder'`, tc.role); err != nil {
				t.Fatal(err)
			}
			for _, action := range []string{"create", "ready"} {
				before := *calls
				_, err := r.PR(action, "T-0001: change", "body", "/wt")
				if (err == nil) != tc.allow || *calls-before != btoi(tc.allow) {
					t.Fatalf("%s err=%v calls=%d", action, err, *calls-before)
				}
			}
		})
	}
}
func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
func TestPRWrapperIgnoresEnvironmentTargets(t *testing.T) {
	r, _, _, _ := prContractRunner(t)
	t.Setenv("GH_REPO", "other/repo")
	t.Setenv("GH_HOST", "other.invalid")
	t.Setenv("FACTORY_TASK", "T-9999")
	called := false
	deadlineGH := r.Tools.GH // fails once the contract deadline has passed
	r.Tools.GH = func(_ string, args ...string) (int, string, string) {
		if code, _, stderr := deadlineGH(""); code != 0 {
			return code, "", stderr
		}
		called = true
		if os.Getenv("GH_REPO") != "" || os.Getenv("GH_HOST") != "" || strings.Join(args, " ") != "pr ready factory/t-0001 --repo zz-test/www" {
			t.Fatalf("target override survived: %v", args)
		}
		return 0, "ready", ""
	}
	if _, err := r.PR("ready", "", "", "/wt"); err != nil || !called {
		t.Fatalf("err=%v called=%v", err, called)
	}
}
func TestPRWrapperPublicTitleAndBodyCaseInsensitive(t *testing.T) {
	for _, field := range []string{"title", "body"} {
		for _, slug := range []string{"zz-test/www", "ZZ-Test/WWW"} {
			t.Run(field+slug, func(t *testing.T) {
				r, s, _, calls := prContractRunner(t)
				if err := s.SetFactoryCfg("public_text_repos", slug); err != nil {
					t.Fatal(err)
				}
				if _, err := s.db.Exec(`UPDATE projects SET gh_repo='ZZ-TEST/Www'`); err != nil {
					t.Fatal(err)
				}
				term := "private-fixture-word"
				p := filepath.Join(t.TempDir(), "terms")
				if err := os.WriteFile(p, []byte(term+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("SCRUB_TERMS_FILE", p)
				title, body := "T-0001: change", "clean"
				if field == "title" {
					title += " " + term
				} else {
					body = term
				}
				_, err := r.PR("create", title, body, "/wt")
				if err == nil || strings.Contains(err.Error(), term) || *calls != 0 {
					t.Fatalf("err=%v calls=%d", err, *calls)
				}
			})
		}
	}
}

func TestPRWrapperConfigurationBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, repo, public string
		allow              bool
	}{
		{"missing repository", "", "", false},
		{"invalid repository", "bad repo", "", false},
		{"unreadable public terms", "zz-test/www", "zz-test/www", false},
		{"private owner term", "zz-test/www", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, s, _, calls := prContractRunner(t)
			if _, err := s.db.Exec(`UPDATE projects SET gh_repo=?`, tc.repo); err != nil {
				t.Fatal(err)
			}
			if err := s.SetFactoryCfg("public_text_repos", tc.public); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SCRUB_TERMS_FILE", filepath.Join(t.TempDir(), "missing"))
			_, err := r.PR("create", "T-0001: private-fixture-word", "body", "/wt")
			if (err == nil) != tc.allow || *calls != btoi(tc.allow) {
				t.Fatalf("err=%v calls=%d", err, *calls)
			}
		})
	}
}

func TestPRWrapperDeadlineFailsBlockingSetup(t *testing.T) {
	t.Parallel()
	const name = "TestPRWrapper/blocking"
	t.Run("context-aware setup fails at the deadline", func(t *testing.T) {
		deadline, stuck := make(chan string, 1), make(chan string, 1)
		start := time.Now()
		ctx, stop := watchDeadline(name, 50*time.Millisecond, time.Minute,
			func(m string) { deadline <- m }, func(m string) { stuck <- m })
		select {
		case <-ctx.Done(): // a fake setup that blocks until the deadline cancels it
		case <-time.After(5 * time.Second):
			stop()
			t.Fatal("deadline never cancelled the setup context")
		}
		stop()
		if took := time.Since(start); took > 5*time.Second {
			t.Fatalf("blocking setup held the test for %s", took)
		}
		select {
		case m := <-deadline:
			if !strings.Contains(m, name) || !strings.Contains(m, "deadline") {
				t.Fatalf("deadline message %q", m)
			}
		default:
			t.Fatal("no deadline failure reported")
		}
		if len(stuck) != 0 {
			t.Fatalf("stuck reported for a body that returned: %q", <-stuck)
		}
	})
	t.Run("setup that ignores the context is stopped", func(t *testing.T) {
		deadline, stuck := make(chan string, 1), make(chan string, 1)
		_, stop := watchDeadline(name, 20*time.Millisecond, 20*time.Millisecond,
			func(m string) { deadline <- m }, func(m string) { stuck <- m })
		var m string
		select {
		case m = <-stuck: // a fake setup that only ends when the watchdog gives up
		case <-time.After(5 * time.Second):
			t.Fatal("watchdog never gave up on a stuck setup")
		}
		stop()
		if len(deadline) != 1 || !strings.Contains(m, name) || !strings.Contains(m, "deadline") {
			t.Fatalf("deadline=%d stuck=%q", len(deadline), m)
		}
	})
	t.Run("quick body reports nothing", func(t *testing.T) {
		reported := make(chan string, 2)
		ctx, stop := watchDeadline(name, time.Minute, time.Minute,
			func(m string) { reported <- m }, func(m string) { reported <- m })
		stop()
		if len(reported) != 0 || ctx.Err() == nil {
			t.Fatalf("reported=%d ctx=%v", len(reported), ctx.Err())
		}
	})
}
