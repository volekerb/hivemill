package freshbox

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type signalTrial struct {
	*trialFake
	sig       syscall.Signal
	delivered bool
	processes []*cancelledProcess
}

func (h *signalTrial) Run(ctx context.Context, s Command) CommandResult {
	if strings.HasSuffix(strings.Join(s.Args, " "), "hivemill health") {
		h.delivered = true
		if err := syscall.Kill(os.Getpid(), h.sig); err != nil {
			panic(err)
		}
		<-ctx.Done()
		return CommandResult{Code: 124}
	}
	return h.trialFake.Run(ctx, s)
}
func (h *signalTrial) Start(context.Context, Command) (Process, error) {
	p := &cancelledProcess{}
	h.processes = append(h.processes, p)
	return p, nil
}

// Signals are sent only inside disposable test subprocesses. All account,
// installer, runtime and cleanup operations use the existing fake host.
func TestSignalsCancelTrialAndVerifyCleanup(t *testing.T) {
	if value := os.Getenv("FRESHBOX_SIGNAL_HELPER"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil {
			t.Fatal(err)
		}
		runtime, _ := newRuntimeFake()
		delete(runtime.users, "fbtest")
		mode := os.Getenv("FRESHBOX_SIGNAL_FAILURE")
		h := &signalTrial{trialFake: &trialFake{runtimeFake: runtime, mode: mode}, sig: syscall.Signal(n)}
		_, safety := fixture()
		report := &testReport{}
		code := RunInterruptible(func(ctx context.Context) int {
			return RunTrial(ctx, h, TrialOptions{Safety: safety, Repo: PublicRepo, Ref: "main", GoBinary: "/opt/go/bin/go", LoginTimeout: time.Minute}, nil, io.Discard, report)
		})
		text := strings.Join(report.lines, "\n")
		if code != 1 || !h.delivered || h.deletes != 1 || h.removed != 1 || len(h.processes) != 2 {
			t.Fatalf("interrupt or cleanup failed: code=%d delivered=%v deletes=%d scratch=%d processes=%d", code, h.delivered, h.deletes, h.removed, len(h.processes))
		}
		for _, p := range h.processes {
			if !p.stopped {
				t.Fatal("owned process remains")
			}
		}
		if _, ok := h.users["fbtest"]; ok {
			t.Fatal("owned account remains")
		}
		if h.users["owner"].UID != 1000 {
			t.Fatal("invoking account changed")
		}
		if strings.Contains(text, "RESULT PASS") || !strings.Contains(text, "RESULT FAIL") {
			t.Fatal(text)
		}
		if mode == "cleanup failure" && !strings.Contains(text, "FAIL cleanup:") {
			t.Fatal("cleanup failure omitted", text)
		}
		fmt.Println("SIGNAL CLEANUP VERIFIED")
		return
	}
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		for _, mode := range []string{"", "cleanup failure"} {
			t.Run(fmt.Sprintf("%s/%s", sig, mode), func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSignalsCancelTrialAndVerifyCleanup$")
				cmd.Env = append(os.Environ(), "FRESHBOX_SIGNAL_HELPER="+strconv.Itoa(int(sig)), "FRESHBOX_SIGNAL_FAILURE="+mode)
				out, err := cmd.CombinedOutput()
				if err != nil || !strings.Contains(string(out), "SIGNAL CLEANUP VERIFIED") {
					t.Fatalf("signal subprocess: %v\n%s", err, out)
				}
			})
		}
	}
}
