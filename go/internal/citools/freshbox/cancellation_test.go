package freshbox

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

// Cancel after a successful operation: an interrupt may arrive just as the
// command or final HTTP response completes, without changing its return value.
type cancelledTrial struct {
	*trialFake
	stage     string
	cancel    context.CancelFunc
	hit       bool
	processes []*cancelledProcess
}
type cancelledProcess struct{ stopped bool }

func (p *cancelledProcess) Running() bool { return !p.stopped }
func (p *cancelledProcess) Stop() error   { p.stopped = true; return nil }
func (h *cancelledTrial) interrupt(stage string) {
	if stage == h.stage {
		h.hit = true
		h.cancel()
	}
}
func (h *cancelledTrial) Run(ctx context.Context, s Command) CommandResult {
	r := h.trialFake.Run(ctx, s)
	call := strings.Join(s.Args, " ")
	switch {
	case s.Args[0] == "useradd":
		h.interrupt("create")
	case strings.Contains(call, "--install-child"):
		if h.installs == 1 {
			h.interrupt("dependencies")
		} else {
			h.interrupt("installation")
		}
	case strings.HasSuffix(call, " claude"):
		h.interrupt("claude login")
	case strings.Contains(call, "gh auth login"):
		h.interrupt("github login")
	}
	return r
}
func (h *cancelledTrial) Start(context.Context, Command) (Process, error) {
	p := &cancelledProcess{}
	h.processes = append(h.processes, p)
	h.interrupt("runtime start")
	return p, nil
}
func (h *cancelledTrial) HTTP(ctx context.Context, url string) (int, []byte, error) {
	code, body, err := h.runtimeFake.HTTP(ctx, url)
	if strings.HasSuffix(url, "/api/obs/now") {
		h.interrupt("final probe")
	}
	return code, body, err
}
func TestTrialCancellationNeverPassesAndCleansOwnedResources(t *testing.T) {
	for _, stage := range []string{"before create", "create", "dependencies", "claude login", "github login", "installation", "runtime start", "final probe"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			runtime, _ := newRuntimeFake()
			delete(runtime.users, "fbtest")
			h := &cancelledTrial{trialFake: &trialFake{runtimeFake: runtime}, stage: stage, cancel: cancel}
			_, safety := fixture()
			opts := TrialOptions{Safety: safety, Repo: "https://github.com/volekerb/hivemill.git", Ref: "main", GoBinary: "/opt/go/bin/go", LoginTimeout: time.Minute}
			report := &testReport{}
			h.interrupt("before create")
			code := RunTrial(ctx, h, opts, strings.NewReader(""), io.Discard, report)
			if !h.hit {
				t.Fatal("interruption point was not reached")
			}
			if code != 1 || strings.Contains(strings.Join(report.lines, "\n"), "RESULT PASS") {
				t.Fatalf("cancelled trial reported success: code=%d lines=%v", code, report.lines)
			}
			wantDeletes := 1
			if stage == "before create" {
				wantDeletes = 0
			}
			if h.deletes != wantDeletes {
				t.Fatalf("account deletions=%d want=%d", h.deletes, wantDeletes)
			}
			for _, p := range h.processes {
				if !p.stopped {
					t.Fatal("owned process was not stopped")
				}
			}
			if stage != "before create" && h.removed != 1 {
				t.Fatal("owned scratch was not removed")
			}
		})
	}
}

func TestRuntimeCancellationAtFinalResponseRetainsCleanupHandles(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runtime, own := newRuntimeFake()
	h := &cancelledTrial{trialFake: &trialFake{runtimeFake: runtime}, stage: "final probe", cancel: cancel}
	state, err := VerifyRuntime(ctx, h, own, 8799)
	if !h.hit || err != context.Canceled || !state.CoreStarted || len(state.Processes) != 2 {
		t.Fatalf("cancelled runtime lost failure or cleanup handles: hit=%v state=%+v err=%v", h.hit, state, err)
	}
}
