package freshbox

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

type isolatedTrial struct {
	*trialFake
	commands [][]string
}

func (h *isolatedTrial) Run(ctx context.Context, s Command) CommandResult {
	h.commands = append(h.commands, s.Args)
	return h.trialFake.Run(ctx, s)
}
func (h *isolatedTrial) Start(ctx context.Context, s Command) (Process, error) {
	h.commands = append(h.commands, s.Args)
	return h.trialFake.Start(ctx, s)
}
func (h *isolatedTrial) RunCleanup(args []string, d time.Duration) (int, error) {
	h.commands = append(h.commands, args)
	return h.trialFake.RunCleanup(args, d)
}
func TestTrialCommandsStayInsideDisposableAccount(t *testing.T) {
	runtime, _ := newRuntimeFake()
	delete(runtime.users, "fbtest")
	h := &isolatedTrial{trialFake: &trialFake{runtimeFake: runtime}}
	_, safety := fixture()
	code := RunTrial(context.Background(), h, TrialOptions{Safety: safety, Repo: PublicRepo, Ref: "main", GoBinary: "/opt/go/bin/go", LoginTimeout: time.Minute}, nil, io.Discard, &testReport{})
	if code != 0 {
		t.Fatal("fixture trial failed", code)
	}
	userCommands := 0
	for _, args := range h.commands {
		text := strings.Join(args, " ")
		if strings.Contains(text, "/srv/owner") {
			t.Fatal("command escaped to invoking account", args)
		}
		if args[0] == "runuser" {
			userCommands++
			if !strings.HasPrefix(text, "runuser -u "+safety.User+" -- env -i HOME="+safety.Home+" ") || !strings.Contains(text, "XDG_RUNTIME_DIR="+safety.Home+"/.xdg-runtime") {
				t.Fatal("command lacks disposable identity/environment", args)
			}
		} else {
			switch args[0] {
			case "useradd", "pkill", "loginctl", "userdel":
			default:
				t.Fatal("unexpected privileged command", args)
			}
		}
	}
	if userCommands < 15 {
		t.Fatal("trial did not exercise installation, login, runtime and cleanup", userCommands)
	}
}
