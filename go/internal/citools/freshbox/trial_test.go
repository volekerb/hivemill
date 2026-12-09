package freshbox

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"strings"
	"testing"
	"time"
)

type trialFake struct {
	*runtimeFake
	mode                       string
	installs, removed, deletes int
	tokenInput                 string
	modes                      map[string]fs.FileMode // nil: every path is world-readable
}

func (h *trialFake) LstatMode(p string) (fs.FileMode, error) {
	if h.modes == nil {
		if strings.HasSuffix(p, "/bin/go") {
			return 0o755, nil
		}
		return fs.ModeDir | 0o755, nil
	}
	return fakePaths{modes: h.modes}.LstatMode(p)
}
func (h *trialFake) Readlink(p string) (string, error) { return "", fs.ErrInvalid }

func (h *trialFake) Run(ctx context.Context, s Command) CommandResult {
	call := strings.Join(s.Args, " ")
	if s.Args[0] == "useradd" {
		if h.mode == "never started" {
			return CommandResult{Code: 124}
		}
		h.users["fbtest"] = Account{1001, 1001, "/home/fbtest"}
		if h.mode == "concurrent account" {
			return CommandResult{Code: 9, Started: true}
		}
		if h.mode == "interrupted create" {
			return CommandResult{Code: 124, Started: true}
		}
		return CommandResult{Started: true}
	}
	if strings.Contains(call, "--install-child") {
		h.installs++
		if h.mode == "panic" {
			panic("unexpected failure")
		}
		if h.mode == "install error" {
			return CommandResult{Code: 1}
		}
		if h.installs == 1 {
			return CommandResult{Code: 3, Output: "Run this in your own terminal: gh auth login"}
		}
		return CommandResult{Output: "RESULT PASS"}
	}
	if strings.Contains(call, "gh auth login --with-token") {
		b, _ := io.ReadAll(s.Input)
		h.tokenInput = string(b)
		if s.Terminal != nil {
			panic("token login output sent to terminal")
		}
	}
	if h.mode == "login error" && strings.HasSuffix(call, " claude") {
		return CommandResult{Code: 1}
	}
	return h.runtimeFake.Run(ctx, s)
}
func (h *trialFake) StageSelf() (string, func() error, error) {
	return "/var/tmp/fixture/freshbox", func() error { h.removed++; return nil }, nil
}
func (h *trialFake) RunCleanup(a []string, _ time.Duration) (int, error) {
	if a[0] == "userdel" {
		h.deletes++
		delete(h.users, "fbtest")
	}
	return 0, nil
}
func (h *trialFake) CountUID(int) (int, error) {
	if h.mode == "cleanup failure" {
		return 1, nil
	}
	return 0, nil
}

type testReport struct {
	lines []string
	err   error
}

func (r *testReport) Err() error { return r.err }

func (r *testReport) Line(s string) error { r.lines = append(r.lines, s); return nil }
func TestTrialAlwaysCleansOwnedAccount(t *testing.T) {
	for _, mode := range []string{"success", "install error", "login error", "panic", "interrupted create", "never started", "concurrent account", "cleanup failure", "log failure"} {
		t.Run(mode, func(t *testing.T) {
			runtime, _ := newRuntimeFake()
			delete(runtime.users, "fbtest")
			h := &trialFake{runtimeFake: runtime, mode: mode}
			_, safety := fixture()
			o := TrialOptions{Safety: safety, Repo: "https://github.com/volekerb/hivemill.git", Ref: "main", GoBinary: "/opt/go/bin/go", LoginTimeout: time.Minute, Token: strings.Repeat("custom", 5)}
			report := &testReport{}
			if mode == "log failure" {
				report.err = errors.New("results file failed")
			}
			code := RunTrial(context.Background(), h, o, strings.NewReader(""), io.Discard, report)
			if (code == 0) != (mode == "success") {
				t.Fatalf("code=%d lines=%v", code, report.lines)
			}
			if mode == "never started" || mode == "concurrent account" {
				if h.deletes != 0 {
					t.Fatal("deleted unowned account")
				}
			} else if h.deletes != 1 {
				t.Fatalf("owned account not cleaned: %d", h.deletes)
			}
			if mode == "success" {
				if h.removed != 1 || h.tokenInput != o.Token+"\n" {
					t.Fatal("scratch or token stdin contract failed")
				}
				for _, call := range h.calls {
					if strings.Contains(call, o.Token) {
						t.Fatal("token in argv")
					}
				}
			}
		})
	}
}
func TestTrialRefusesLookupFailureBeforeCreate(t *testing.T) {
	runtime, _ := newRuntimeFake()
	runtime.lookupErr = errors.New("lookup unavailable")
	h := &trialFake{runtimeFake: runtime}
	_, safety := fixture()
	if code := RunTrial(context.Background(), h, TrialOptions{Safety: safety}, nil, io.Discard, &testReport{}); code == 0 || h.deletes != 0 || h.installs != 0 {
		t.Fatal("lookup failure allowed mutation")
	}
}
