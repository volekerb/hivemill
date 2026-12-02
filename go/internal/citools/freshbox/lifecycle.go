package freshbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type RuntimeHost interface {
	SafetyHost
	Run(context.Context, Command) CommandResult
	Start(context.Context, Command) (Process, error)
	HTTP(context.Context, string) (int, []byte, error)
	Sleep(time.Duration)
}

// RuntimeState must be passed to Cleanup even when VerifyRuntime returns an
// error. It includes every successful background start, and a core start
// attempt because that command can start a core before reporting failure.
type RuntimeState struct {
	Processes   []Process
	CoreStarted bool
}

// VerifyRuntime replaces the legacy boss/director probe with native planner,
// daemon heartbeat, and observability checks under the newly owned account.
// This proves startup, not task completion, GitHub merging, or model output.
func VerifyRuntime(ctx context.Context, h RuntimeHost, o Ownership, port int) (state RuntimeState, err error) {
	// Return already-acquired handles even if a later startup adapter panics.
	// Otherwise assignment in the caller never completes and root runuser
	// wrappers can escape its explicit process cleanup.
	defer func() {
		if recover() != nil {
			err = errors.New("runtime startup panicked; owned handles retained for cleanup")
		}
	}()

	if ctx.Err() != nil {
		return state, ctx.Err()
	}
	if err = o.CheckIdentity(h); err != nil {
		return state, err
	}
	if port < 1 || port > 65535 {
		return state, errors.New("invalid runtime port")
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	home := filepath.Join(o.Home, "factory")
	spec := func(args ...string) Command {
		args = append([]string{"env", "FACTORY_HOME=" + home}, args...)
		return Command{Args: UserCommand(o, args...), Dir: o.Home, Timeout: 30 * time.Second}
	}
	run := func(args ...string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := o.CheckIdentity(h); err != nil {
			return err
		}
		r := h.Run(ctx, spec(args...))
		if r.Code != 0 {
			return fmt.Errorf("%s failed (exit %d)", strings.Join(args, " "), r.Code)
		}
		return nil
	}
	if err = run("hivemill", "init", "--home", home, "--no-service"); err != nil {
		return state, err
	}
	if err = ProbePlanner(ctx, h, o); err != nil {
		return state, err
	}
	demo := filepath.Join(o.Home, "demo-repo")
	for _, args := range [][]string{
		{"git", "init", "-q", "-b", "main", demo},
		{"git", "-C", demo, "-c", "user.name=Freshbox", "-c", "user.email=fixture" + "@" + "example.test", "commit", "-q", "--allow-empty", "-m", "init"},
		{"hivemill", "project", "add", "demo", "--repo", "example/demo", "--path", demo, "--name", "Demo"},
	} {
		if err = run(args...); err != nil {
			return state, err
		}
	}
	if err = run("hivemill", "config", "obs_port", strconv.Itoa(port)); err != nil {
		return state, err
	}
	if err = run("hivemill", "config", "obs_listen", "127.0.0.1"); err != nil {
		return state, err
	}
	state.CoreStarted = true
	if err = run("hc", "server", "start"); err != nil {
		return state, err
	}
	if err = run("hc", "ls", "--json"); err != nil {
		return state, err
	}
	// Background children use the caller's lifetime; the probe's deadline should
	// not silently stop them on success before the caller reaches cleanup.
	for _, args := range [][]string{{"hivemill", "daemon"}, {"hivemill", "obs", "--listen", "127.0.0.1", "--port", strconv.Itoa(port)}} {
		if err = o.CheckIdentity(h); err != nil {
			return state, err
		}
		p, startErr := h.Start(parent, spec(args...))
		if startErr != nil {
			return state, fmt.Errorf("start %s: %w", args[1], startErr)
		}
		if p == nil {
			return state, errors.New("runtime start returned no process handle")
		}
		state.Processes = append(state.Processes, p)
	}
	if err = run("hivemill", "planner", "start"); err != nil {
		return state, err
	}
	if err = run("test", "-s", filepath.Join(home, "state", "hivemill", "settings", "planner.json")); err != nil {
		return state, err
	}
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	for attempt := 0; attempt < 90; attempt++ {
		if ctx.Err() != nil {
			return state, ctx.Err()
		}
		for _, p := range state.Processes {
			running, ok := p.(interface{ Running() bool })
			if !ok || !running.Running() {
				return state, errors.New("owned runtime process exited or cannot be inspected")
			}
		}
		if err = o.CheckIdentity(h); err != nil {
			return state, err
		}
		planner := h.Run(ctx, spec("hivemill", "planner", "status"))
		health := h.Run(ctx, spec("hivemill", "health"))
		live := planner.Code == 0 && !planner.Truncated && strings.HasPrefix(planner.Output, "planner on, terminal live ")
		if live && health.Code == 0 {
			if runtimePages(ctx, h, base) == nil {
				return state, ctx.Err()
			}
		}
		h.Sleep(time.Second)
	}
	return state, errors.New("native planner, daemon heartbeat, and obs did not become healthy within the startup window")
}
func runtimePages(ctx context.Context, h RuntimeHost, base string) error {
	for _, path := range []string{"/", "/flow", "/api/obs/now"} {
		code, body, err := h.HTTP(ctx, base+path)
		if err != nil || code != 200 {
			return fmt.Errorf("obs %s is not HTTP 200", path)
		}
		if path == "/api/obs/now" {
			var data map[string]json.RawMessage
			if json.Unmarshal(body, &data) != nil || data == nil {
				return errors.New("obs now is not a JSON object")
			}
			for _, key := range []string{"running", "held", "planner", "machines"} {
				if _, ok := data[key]; !ok {
					return fmt.Errorf("obs now lacks %s", key)
				}
			}
		}
	}
	return nil
}
func (OSHost) HTTP(ctx context.Context, url string) (int, []byte, error) {
	// Loopback probes never inherit a proxy or follow a redirect to another host.
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, nil, err
	}
	response, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, outputLimit+1))
	if len(body) > outputLimit {
		return response.StatusCode, nil, errors.New("obs response exceeds limit")
	}
	return response.StatusCode, body, err
}
