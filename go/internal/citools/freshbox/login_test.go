package freshbox

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

type loginTrial struct {
	*trialFake
	logins  []Command
	timeout bool
}

func (h *loginTrial) Run(ctx context.Context, s Command) CommandResult {
	call := strings.Join(s.Args, " ")
	if strings.HasSuffix(call, " claude") || strings.Contains(call, "gh auth login") {
		h.logins = append(h.logins, s)
		if h.timeout && strings.Contains(call, "gh auth login") {
			return CommandResult{Code: 124}
		}
		r := h.trialFake.Run(ctx, s)
		r.Output = "private login response"
		return r
	}
	return h.trialFake.Run(ctx, s)
}
func TestTrialLoginPrivacyTimeoutAndCleanup(t *testing.T) {
	for _, token := range []string{"", strings.Repeat("fixture", 4)} {
		for _, timeout := range []bool{false, true} {
			t.Run(fmt.Sprintf("token=%v/timeout=%v", token != "", timeout), func(t *testing.T) {
				runtime, _ := newRuntimeFake()
				delete(runtime.users, "fbtest")
				h := &loginTrial{trialFake: &trialFake{runtimeFake: runtime}, timeout: timeout}
				_, safety := fixture()
				input := strings.NewReader("owner input")
				var terminal strings.Builder
				report := &testReport{}
				opts := TrialOptions{Safety: safety, Repo: PublicRepo, Ref: "main", GoBinary: "/opt/go/bin/go", LoginTimeout: 42 * time.Second, Token: token}
				code := RunTrial(context.Background(), h, opts, input, &terminal, report)
				if (code == 0) == timeout || len(h.logins) != 2 || h.deletes != 1 || h.removed != 1 {
					t.Fatalf("code=%d logins=%d deletes=%d scratch=%d", code, len(h.logins), h.deletes, h.removed)
				}
				for i, c := range h.logins {
					if c.Timeout != 42*time.Second {
						t.Fatal("custom login deadline lost")
					}
					if i == 0 || token == "" {
						if c.Terminal != &terminal || c.Input != input {
							t.Fatal("interactive login not connected to owner terminal")
						}
					} else if c.Terminal != nil || c.Input == nil {
						t.Fatal("token login exposed to terminal or missing stdin")
					}
				}
				output := strings.Join(report.lines, "\n") + terminal.String() + strings.Join(h.calls, "\n")
				if strings.Contains(output, "private login response") || (token != "" && strings.Contains(output, token)) || strings.Contains(output, "revoke") {
					t.Fatal("login privacy contract violated")
				}
				if !strings.Contains(output, "waiting for owner login") || !strings.Contains(output, "Waiting for GitHub login") {
					t.Fatal("missing owner login guidance")
				}
				if !timeout && token != "" && h.tokenInput != token+"\n" {
					t.Fatal("token not delivered on stdin")
				}
			})
		}
	}
}
