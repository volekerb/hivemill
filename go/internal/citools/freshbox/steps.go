package freshbox

import (
	"fmt"
	"time"
)

// InteractiveStep is one prompt the owner meets during the trial's logins,
// with the answer to give. docs/SETUP.md and docs/native-freshbox.md list the
// same prompts in the same order (TestInteractiveStepsDocumented).
type InteractiveStep struct {
	Label  string // short name printed when the step begins
	Prompt string // what the owner sees, or the command the owner types
	Answer string // what to answer or do
	GitHub bool   // skipped when --gh-token-file supplies the token
}

// LoginDeadlineStep describes the per-login deadline and what a timeout does.
var LoginDeadlineStep = InteractiveStep{
	Label:  "Login deadline",
	Prompt: "each login must finish within --login-timeout (default 900 seconds)",
	Answer: "on timeout the trial stops, reports FAIL and cleans up the disposable account",
}

// InteractiveSteps is the ordered list of interactive prompts and answers.
var InteractiveSteps = []InteractiveStep{
	{Label: "Claude theme", Prompt: "Choose the text style that looks best with your terminal", Answer: "any theme, then Enter"},
	{Label: "Claude login", Prompt: "Select login method", Answer: "choose your account type, open the link and paste the code back (if Claude starts without asking, type /login)"},
	{Label: "Claude security notes", Prompt: "Security notes", Answer: "press Enter to continue"},
	{Label: "Claude folder trust", Prompt: "Do you trust the files in this folder?", Answer: "yes, trust this folder (the disposable account's home)"},
	{Label: "Leave Claude", Prompt: "/exit", Answer: "type /exit after login succeeds"},
	{Label: "GitHub host", Prompt: "Where do you use GitHub?", Answer: "GitHub.com", GitHub: true},
	{Label: "GitHub protocol", Prompt: "What is your preferred protocol for Git operations on this host?", Answer: "HTTPS", GitHub: true},
	{Label: "GitHub Git credentials", Prompt: "Authenticate Git with your GitHub credentials?", Answer: "yes", GitHub: true},
	{Label: "GitHub authentication", Prompt: "How would you like to authenticate GitHub CLI?", Answer: "Login with a web browser", GitHub: true},
	{Label: "GitHub device code", Prompt: "First copy your one-time code", Answer: "open https://github.com/login/device and enter the one-time device code", GitHub: true},
	{Label: "GitHub browser", Prompt: "Press Enter to open", Answer: "press Enter; if no browser opens, open https://github.com/login/device on any device yourself", GitHub: true},
	LoginDeadlineStep,
}

// printInteractiveSteps prints the full list before the first login starts.
func printInteractiveSteps(report Reporter, timeout time.Duration, token bool) {
	_ = report.Line("Interactive steps, in order (prompt -> answer):")
	for i, s := range InteractiveSteps {
		line := fmt.Sprintf("  %d. %s: %q -> %s", i+1, s.Label, s.Prompt, s.Answer)
		switch {
		case s.GitHub && token:
			line = fmt.Sprintf("  %d. %s: skipped, --gh-token-file supplies the GitHub token", i+1, s.Label)
		case s.Label == LoginDeadlineStep.Label:
			line += fmt.Sprintf(" (this run: %s per login)", timeout)
		}
		_ = report.Line(line)
	}
}

// beginSteps prints the label of each Claude (github=false) or GitHub
// (github=true) step as its login command starts.
func beginSteps(report Reporter, github, token bool) {
	for _, s := range InteractiveSteps {
		if s.Label == LoginDeadlineStep.Label || s.GitHub != github {
			continue
		}
		if token {
			_ = report.Line("STEP " + s.Label + ": skipped (--gh-token-file)")
			continue
		}
		_ = report.Line(fmt.Sprintf("STEP %s: %q -> %s", s.Label, s.Prompt, s.Answer))
	}
}
