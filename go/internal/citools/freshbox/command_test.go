package freshbox

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestPrivilegedCommandsIgnoreInheritedEnvironment(t *testing.T) {
	t.Setenv("HC_SOCKET", "owner-socket")
	t.Setenv("GH_TOKEN", "owner-secret")
	own := Ownership{User: "fixture", Home: "/home/fixture", UID: 1234, Created: true}
	c, err := privilegedCommand(context.Background(), Command{Args: UserCommand(own, "hc", "list")})
	if err != nil {
		t.Fatal(err)
	}
	if c.Path != "/usr/sbin/runuser" {
		t.Fatal(c.Path)
	}
	for _, s := range append(c.Env, c.Args...) {
		if strings.Contains(s, "owner-") {
			t.Fatal("inherited owner environment")
		}
	}
	for _, args := range [][]string{nil, {"sh", "-c", "true"}, {"/tmp/useradd", "fixture"}} {
		if _, err := privilegedCommand(context.Background(), Command{Args: args}); err == nil {
			t.Fatal("accepted untrusted privileged executable")
		}
	}
}
func TestCapturedCommandTimeoutAndInteractiveSeparation(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		c := exec.CommandContext(ctx, "/bin/sh", "-c", "exec sleep 30")
		c.WaitDelay = 50 * time.Millisecond
		start := time.Now()
		if r := runCaptured(ctx, c, nil); r.Code != 124 {
			t.Fatal(r)
		}
		if time.Since(start) > 2*time.Second {
			t.Fatal("timeout did not bound command")
		}
	})
	t.Run("interactive", func(t *testing.T) {
		var terminal bytes.Buffer
		c := exec.CommandContext(context.Background(), "/bin/sh", "-c", "printf login-code")
		r := runCaptured(context.Background(), c, &terminal)
		if r.Code != 0 || r.Output != "" || terminal.String() != "login-code" {
			t.Fatalf("result=%+v terminal=%q", r, terminal.String())
		}
	})
	t.Run("exit", func(t *testing.T) {
		c := exec.CommandContext(context.Background(), "/bin/sh", "-c", "printf failed; exit 7")
		r := runCaptured(context.Background(), c, nil)
		if r.Code != 7 || r.Output != "failed" {
			t.Fatal(r)
		}
	})
}
func TestCaptureBoundsOutputAndDropsTruncatedLine(t *testing.T) {
	var b capture
	input := "complete\n" + strings.Repeat("x", outputLimit*2)
	n, err := io.WriteString(&b, input)
	if n != len(input) || err != nil {
		t.Fatal(n, err)
	}
	r := b.result(0)
	if !r.Truncated || r.Output != "complete\n" || len(b.data) > outputLimit {
		t.Fatal("unsafe truncated capture")
	}
}
func TestStartRejectsUntrustedCommand(t *testing.T) {
	if p, err := (OSHost{}).Start(context.Background(), Command{Args: []string{"sh"}}); err == nil || p != nil {
		t.Fatal("started untrusted command")
	}
	var p *background
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
}

func TestCompletedAccountRaceExitSurvivesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := exec.Command("/bin/sh", "-c", "exit 9")
	r := runCaptured(ctx, c, nil)
	if r.Code != 9 || !r.Started {
		t.Fatal("lost authoritative account-race result", r)
	}
}
