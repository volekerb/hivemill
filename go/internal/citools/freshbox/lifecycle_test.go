package freshbox

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type runtimeFake struct {
	*fakeSafety
	calls   []string
	starts  int
	fail    string
	badPage bool
	planner string
	health  int
}
type runtimeProcess struct{ dead bool }

func (p *runtimeProcess) Running() bool { return !p.dead }
func (*runtimeProcess) Stop() error     { return nil }
func (h *runtimeFake) Run(_ context.Context, s Command) CommandResult {
	call := strings.Join(s.Args, " ")
	h.calls = append(h.calls, call)
	if strings.HasSuffix(call, "planner hook") {
		data, _ := io.ReadAll(s.Input)
		if h.fail == "broken hook" {
			return CommandResult{}
		}
		if string(data) == `{"tool_name":"Bash","tool_input":{"command":"hivemill task list"}}` {
			return CommandResult{}
		}
		return CommandResult{Code: 2}
	}

	if h.fail != "" && strings.Contains(call, h.fail) {
		return CommandResult{Code: 1}
	}
	if strings.Contains(call, "planner status") {
		return CommandResult{Output: h.planner}
	}
	if strings.HasSuffix(call, "hivemill health") {
		return CommandResult{Code: h.health}
	}
	return CommandResult{}
}
func (h *runtimeFake) Start(_ context.Context, s Command) (Process, error) {
	h.starts++
	if h.fail == "panic second start" && h.starts == 2 {
		panic("startup failed")
	}
	if h.fail == "second start" && h.starts == 2 {
		return nil, errors.New("start failed")
	}
	return &runtimeProcess{dead: h.fail == "dead process"}, nil
}
func (h *runtimeFake) HTTP(_ context.Context, url string) (int, []byte, error) {
	if h.badPage {
		return 200, []byte("<html>unrelated server</html>"), nil
	}
	return 200, []byte(`{"running":[],"held":[],"planner":[],"machines":[]}`), nil
}
func (h *runtimeFake) Sleep(time.Duration) {}
func newRuntimeFake() (*runtimeFake, Ownership) {
	f, o := fixture()
	f.users[o.User] = Account{1001, 1001, o.Home}
	return &runtimeFake{fakeSafety: f, planner: "planner on, terminal live running, model effort high, session fixture\n"}, Ownership{User: o.User, Home: o.Home, UID: 1001, Created: true}
}
func TestRuntimeRequiresPlannerHealthAndNativeAPI(t *testing.T) {
	for _, kind := range []string{"healthy", "broken hook", "missing planner", "heartbeat failed", "wrong api", "core failure", "second start", "panic second start", "dead process", "changed account"} {
		t.Run(kind, func(t *testing.T) {
			h, o := newRuntimeFake()
			switch kind {
			case "missing planner":
				h.planner = "planner on, terminal missing, model effort high, session -"
			case "heartbeat failed":
				h.health = 1
			case "wrong api":
				h.badPage = true
			case "core failure":
				h.fail = "hc server start"
			case "second start", "panic second start", "dead process", "broken hook":
				h.fail = kind
			case "changed account":
				h.users[o.User] = Account{9999, 9999, o.Home}
			}
			state, err := VerifyRuntime(context.Background(), h, o, 8799)
			if kind == "healthy" {
				if err != nil || !state.CoreStarted || len(state.Processes) != 2 {
					t.Fatalf("state=%+v err=%v", state, err)
				}
			} else if err == nil {
				t.Fatal("accepted unhealthy runtime")
			}
			if (kind == "second start" || kind == "panic second start") && len(state.Processes) != 1 {
				t.Fatal("lost cleanup handle")
			}
			if kind == "core failure" && !state.CoreStarted {
				t.Fatal("lost core start attempt")
			}
			if kind == "changed account" && len(h.calls) != 0 {
				t.Fatal("touched replaced account")
			}
			for _, call := range h.calls {
				if !strings.Contains(call, "env -i HOME="+o.Home) || !strings.Contains(call, "FACTORY_HOME="+o.Home+"/factory") {
					t.Fatal("command escaped test user/home")
				}
			}
		})
	}
}
func TestRuntimeCancellationFails(t *testing.T) {
	h, o := newRuntimeFake()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := VerifyRuntime(ctx, h, o, 8799); err == nil {
		t.Fatal("accepted cancelled probe")
	}
}
func TestHTTPProbeDoesNotFollowRedirectsOrProxies(t *testing.T) {
	targetCalls := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { targetCalls++; w.WriteHeader(200) }))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 302) }))
	defer redirect.Close()
	t.Setenv("HTTP_PROXY", target.URL)
	status, _, err := (OSHost{}).HTTP(context.Background(), redirect.URL)
	if err != nil || status != 302 || targetCalls != 0 {
		t.Fatalf("status=%d calls=%d err=%v", status, targetCalls, err)
	}
}
