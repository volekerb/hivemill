package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestObsEphemeralCLI(t *testing.T) {
	for _, hub := range []bool{false, true} {
		name := "factory"
		if hub {
			name = "hub"
		}
		t.Run(name, func(t *testing.T) {
			c, home := standalone(t)
			// Explicit zero must override even a configured port already in use.
			busy, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer busy.Close()
			_, port, _ := net.SplitHostPort(busy.Addr().String())
			c.ok("config", "obs_port", port)
			args := []string{"obs", "--listen", "127.0.0.1", "--port=0"}
			if hub {
				args = append(args, "--hub", "--peers", "http://127.0.0.1:9")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], args...)
			cmd.Env = hookEnv(home, "HOME="+t.TempDir())
			var errs bytes.Buffer
			cmd.Stderr = &errs
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			waited := false
			defer func() {
				if !waited {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			}()
			line, err := bufio.NewReader(out).ReadString('\n')
			if err != nil {
				t.Fatalf("startup: %v", err)
			}
			var address string
			for _, word := range strings.Fields(line) {
				if strings.HasPrefix(word, "http://") {
					address = word
					break
				}
			}
			u, err := url.Parse(address)
			if err != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.Port() == "0" || u.Port() == port {
				t.Fatalf("bad bound URL: %q", line)
			}
			client := &http.Client{Timeout: 5 * time.Second}
			resp, err := client.Get(address)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Fatalf("GET: %d", resp.StatusCode)
			}
			client.CloseIdleConnections()
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			err = cmd.Wait()
			waited = true
			if err != nil {
				t.Fatalf("shutdown: %v: %s", err, errs.String())
			}
			// A clean shutdown releases the exact selected listener.
			released, err := net.Listen("tcp4", u.Host)
			if err != nil {
				t.Fatalf("port leaked: %v", err)
			}
			_ = released.Close()
		})
	}
}

func TestObsBindFailureDoesNotAnnounceURL(t *testing.T) {
	c, _ := standalone(t)
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	_, port, _ := net.SplitHostPort(busy.Addr().String())
	c.ok("config", "obs_port", port)
	c.ok("config", "obs_peers", "http://127.0.0.1:9")
	for _, args := range [][]string{
		{"obs", "--listen", "127.0.0.1"},
		{"obs", "--listen", "127.0.0.1", "--port", port},
		{"obs", "--hub", "--listen", "127.0.0.1"},
	} {
		code, out, errs := c.run("", args...)
		if code != 1 || out != "" || !strings.Contains(errs, "address already in use") {
			t.Errorf("%v: rc=%d out=%q err=%q", args, code, out, errs)
		}
	}
	for _, port := range []string{"-1", "65536"} {
		code, out, _ := c.run("", "obs", "--port", port)
		if code != 2 || out != "" {
			t.Errorf("port %s: rc=%d out=%q", port, code, out)
		}
	}
	c.ok("config", "obs_port", "0")
	if code, _, _ := c.run("", "obs"); code != 2 {
		t.Fatalf("configured zero unexpectedly accepted: %d", code)
	}
}
