package freshbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInteractiveStepsDocumented(t *testing.T) {
	var all []string
	for _, s := range InteractiveSteps {
		all = append(all, s.Label+" "+s.Prompt+" "+s.Answer)
	}
	joined := strings.Join(all, "\n")
	for _, want := range []string{"trust this folder", "/login", "/exit", "one-time device code", "--login-timeout", "on timeout"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("step table lacks %q", want)
		}
	}
	// The merged-tree Go proof may contain go/ alone, as in the install pin test;
	// documentation consistency runs in a full checkout.
	root := filepath.Join("..", "..", "..", "..")
	if _, err := os.Stat(filepath.Join(root, "docs")); os.IsNotExist(err) {
		t.Skip("docs not present in this tree")
	}
	for _, name := range []string{"SETUP.md", "native-freshbox.md"} {
		raw, err := os.ReadFile(filepath.Join(root, "docs", name))
		if err != nil {
			t.Fatal(err)
		}
		doc := strings.Join(strings.Fields(string(raw)), " ")
		at := 0
		for _, s := range InteractiveSteps {
			for _, text := range []string{s.Prompt, s.Answer} {
				i := strings.Index(doc[at:], text)
				if i < 0 {
					t.Fatalf("docs/%s lacks step %q text %q after the previous step", name, s.Label, text)
				}
				at += i
			}
		}
	}
}

type orderTrial struct {
	*loginTrial
	report    *testReport
	atClaude  []string
	atGitHub  []string
	sawClaude bool
}

func (h *orderTrial) Run(ctx context.Context, s Command) CommandResult {
	call := strings.Join(s.Args, " ")
	if strings.HasSuffix(call, " claude") {
		h.sawClaude = true
		h.atClaude = append([]string(nil), h.report.lines...)
	} else if strings.Contains(call, "gh auth login") {
		h.atGitHub = append([]string(nil), h.report.lines...)
	}
	return h.loginTrial.Run(ctx, s)
}

func TestInteractiveStepsPrintedBeforeLogin(t *testing.T) {
	for _, token := range []string{"", "fixture-token-value"} {
		runtime, _ := newRuntimeFake()
		delete(runtime.users, "fbtest")
		report := &testReport{}
		h := &orderTrial{loginTrial: &loginTrial{trialFake: &trialFake{runtimeFake: runtime}}, report: report}
		_, safety := fixture()
		var terminal strings.Builder
		opts := TrialOptions{Safety: safety, Repo: PublicRepo, Ref: "main", GoBinary: "/opt/go/bin/go", LoginTimeout: 42 * time.Second, Token: token}
		if code := RunTrial(context.Background(), h, opts, strings.NewReader(""), &terminal, report); code != 0 {
			t.Fatalf("token=%v: trial failed: %v", token != "", report.lines)
		}
		if !h.sawClaude {
			t.Fatal("Claude login never ran")
		}
		before := strings.Join(h.atClaude, "\n")
		for _, s := range InteractiveSteps {
			want := s.Prompt
			if s.GitHub && token != "" {
				want = s.Label + ": skipped, --gh-token-file"
			}
			if !strings.Contains(before, want) {
				t.Fatalf("token=%v: step %q not printed before the Claude login:\n%s", token != "", s.Label, before)
			}
		}
		if !strings.Contains(before, "42s") || !strings.Contains(before, "STEP Claude folder trust") {
			t.Fatalf("missing deadline or step label before Claude login:\n%s", before)
		}
		gh := strings.Join(h.atGitHub, "\n")
		wantGH := "STEP GitHub device code: \"First copy your one-time code\""
		if token != "" {
			wantGH = "STEP GitHub device code: skipped"
		}
		if !strings.Contains(gh, wantGH) {
			t.Fatalf("token=%v: GitHub step label not printed when GitHub login began:\n%s", token != "", gh)
		}
	}
}
