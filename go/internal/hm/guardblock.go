package hm

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// A worker-guard block stops a task session (a denied command stays denied), and a generic nudge makes it refuse again
// until the run is "stalled". So the runner answers the run's first block with the block text and a way forward, fails
// the run at its second, and a session that cannot finish says so in .hivemill/blocked.md. The guard and its rules are
// not changed here.

// blockedPrefix starts the fail reason of a session that wrote .hivemill/blocked.md; the planner re-files such a task.
const blockedPrefix = "blocked by policy: "

const (
	guardDenial    = "worker-guard: blocked"
	transcriptTail = 256 << 10
)

// isGuardBlock reports whether an error result is a block: it starts with a marker (a hook of another tool starts with
// "PreToolUse:<tool> hook error" and names the guard). A failed command that only prints a marker further down is not.
func isGuardBlock(text string) bool {
	line := guardLine(text)
	return strings.HasPrefix(line, "worker-guard: blocked") || strings.HasPrefix(line, "worker-guard(go): blocked")
}

// guardClasses is the remediation per block class, first match wins. A text-file block is also a public-text block, so
// "read-before" comes first. "<hits>" is replaced by the match's first group.
var guardClasses = []struct {
	Class string
	Match *regexp.Regexp // nil matches every block
	Fix   string
}{
	{"read-before", regexp.MustCompile(`read before the command runs`),
		"Split it: write the file in one command, then read or use it in the next command."},
	{"public-text", regexp.MustCompile(`public text: (\d+ hits?: [^)\n]*)`),
		"The push was blocked because your diff contains private text (<hits>). Remove or generalize that text in the " +
			"files you changed (it is your content, not the command), commit and push again. Every unpushed commit is " +
			"scanned, so rewrite the unpushed commits that still hold it. If the blocked command was not a push, the text " +
			"is in what that command publishes (a commit message, PR body or comment): fix it there and run it again."},
	{"other", nil,
		"This command is blocked by policy. Do not run it in another form. Reach the same goal another way that does not " +
			"need it (for example, a different tool or a code change). If the task cannot be finished without it, write " +
			".hivemill/blocked.md with the exact command and reason, then stop."},
}

// guardRemedy is the class of a block and what to tell the session.
func guardRemedy(block string) (class, fix string) {
	for _, c := range guardClasses {
		if c.Match == nil {
			return c.Class, c.Fix
		}
		if m := c.Match.FindStringSubmatch(block); m != nil {
			if len(m) > 1 {
				return c.Class, strings.Replace(c.Fix, "<hits>", strings.TrimSpace(m[1]), 1)
			}
			return c.Class, c.Fix
		}
	}
	return "", ""
}

// guardLine is the first line of a block without Claude Code's "PreToolUse:<tool> hook error: [<command>]: " prefix.
func guardLine(block string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(block), "\n")
	if strings.HasPrefix(line, "PreToolUse:") {
		if _, after, ok := strings.Cut(line, "]: "); ok {
			return after
		}
		if _, after, ok := strings.Cut(line, "hook error: "); ok {
			return after
		}
	}
	return line
}

// lastToolResult is the text of the last tool result in the transcript's tail and whether it was an error.
func lastToolResult(path string) (text string, isError bool, identity string, err error) {
	tail, offset, err := readTailAt(path, transcriptTail)
	if err != nil {
		return "", false, "", err
	}
	for _, raw := range bytes.Split(tail, []byte("\n")) {
		position := offset
		offset += int64(len(raw) + 1)
		var d struct {
			Sidechain bool `json:"isSidechain"`
			Message   struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(raw, &d) != nil || d.Sidechain {
			continue
		}
		var blocks []struct {
			Type    string          `json:"type"`
			ID      string          `json:"tool_use_id"`
			IsError bool            `json:"is_error"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(d.Message.Content, &blocks) != nil {
			continue // a plain text message
		}
		for i, b := range blocks {
			if b.Type != "tool_result" {
				continue
			}
			isError, text = b.IsError, ""
			key := fmt.Sprintf("%s:%d:%d", filepath.Base(path), position, i)
			if b.ID != "" {
				key = filepath.Base(path) + ":" + b.ID
			}
			identity = fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
			if json.Unmarshal(b.Content, &text) == nil {
				continue
			}
			var parts []struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(b.Content, &parts)
			var s []string
			for _, p := range parts {
				s = append(s, p.Text)
			}
			text = strings.Join(s, "\n")
		}
	}
	return text, isError, identity, nil
}

// readTail returns at most the last n bytes of the file. A line cut at the start does not parse and is skipped.
func readTail(path string, n int64) ([]byte, error) {
	b, _, err := readTailAt(path, n)
	return b, err
}

// Read the offset and bytes from the same open file, so an append cannot shift result identities.
func readTailAt(path string, n int64) ([]byte, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	offset := max(int64(0), st.Size()-n)
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, 0, err
	}
	b, err := io.ReadAll(io.LimitReader(f, st.Size()-offset))
	return b, offset, err
}

// stoppedOnGuard is the block a Stop hook's session stopped on, or "". Without a readable transcript it looks for a
// denial line in the last assistant message.
func stoppedOnGuard(h HookInput) (string, string) {
	text, isError, identity, err := lastToolResult(h.TranscriptPath)
	if err != nil {
		for _, l := range strings.Split(h.LastAssistantMessage, "\n") {
			if isGuardBlock(l) {
				return l, fmt.Sprintf("fallback:%x", sha256.Sum256([]byte(l)))
			}
		}
		return "", ""
	}
	if !isError || !isGuardBlock(text) {
		return "", ""
	}
	return text, identity
}

// guardBlock is the block that the run's task session stopped on, or "" when its last tool result is not one. It reads
// the newest transcript of the run's task sessions (remote machines share ~/.claude/projects). Only an error result
// counts: a command that merely prints a marker was not blocked.
func (r *Runner) guardBlock(run *Run) (string, string) {
	newest := r.newestTranscript(run)
	if newest == "" {
		return "", ""
	}
	text, isError, identity, _ := lastToolResult(newest)
	if !isError || !isGuardBlock(text) {
		return "", ""
	}
	return text, identity
}

// guardShimBlock is the guard shim's refusal for a missing or stale binary that the run's task session stopped on, or
// "": isGuardBlock does not know it, because it is not a policy block and no remedy in the session helps.
func (r *Runner) guardShimBlock(run *Run) string {
	newest := r.newestTranscript(run)
	if newest == "" {
		return ""
	}
	if text, isError, _, _ := lastToolResult(newest); isError && guardShimRefusal(text) {
		return text
	}
	return ""
}

// newestTranscript is the newest transcript of the run's task sessions ("" = none).
func (r *Runner) newestTranscript(run *Run) string {
	sess, err := r.Store.Sessions(run.Task)
	if err != nil {
		return ""
	}
	newest, at := "", time.Time{}
	for _, s := range sess {
		if s.Role != "task" || s.Agent != run.Agent || s.SID == "" {
			continue
		}
		paths, _ := filepath.Glob(filepath.Join(r.Env.UserHome, ".claude", "projects", "*", s.SID+".jsonl"))
		for _, p := range paths {
			if fi, err := os.Stat(p); err == nil && fi.ModTime().After(at) {
				newest, at = p, fi.ModTime()
			}
		}
	}
	return newest
}

// onGuardBlock prepares the first remedy; only successful delivery records it. A new denial
// after that fails the run. Re-observing the handled result does neither.
func (r *Runner) onGuardBlock(run *Run, block, identity string) string {
	if r.guardAlreadyHandled(run, block, identity) {
		return ""
	}
	_, fix := guardRemedy(block)
	if run.GuardBlocks > 0 {
		r.recordGuardBlock(run, block, identity)
		r.fail(run, "guard block: "+truncate(guardLine(block), 300))
		return ""
	}
	return "You stopped after a command was blocked:\n\n" + truncate(strings.TrimSpace(block), 1500) + "\n\n" + fix +
		"\n\nContinue the remaining steps of your assigned role and stop; the runner watches CI."
}

// A fallback report has no tool-call identity. Do not turn improved observation into a second denial.
func (r *Runner) guardAlreadyHandled(run *Run, block, identity string) bool {
	if identity == run.LastGuardBlock {
		return true
	}
	if run.GuardBlocks > 0 && (strings.HasPrefix(identity, "fallback:") || strings.HasPrefix(run.LastGuardBlock, "fallback:")) && run.LastGuardText == guardTextHash(block) {
		if !strings.HasPrefix(identity, "fallback:") {
			run.LastGuardBlock = identity
		}
		return true
	}
	return false
}

func guardTextHash(block string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(guardLine(block))))
}

// Count only delivered remedies or a genuinely new denial that terminates the run.
func (r *Runner) recordGuardBlock(run *Run, block, identity string) {
	run.LastGuardBlock = identity
	run.LastGuardText = guardTextHash(block)
	run.GuardBlocks++
	class, _ := guardRemedy(block)
	_ = r.Log.Emit("run.guard_block", run, Event{Role: "task", Data: map[string]any{"class": class}})
}

// failBlocked fails the run when its session wrote .hivemill/blocked.md.
func (r *Runner) failBlocked(run *Run) bool {
	b, err := r.at(run).read(filepath.Join(run.Worktree, ".hivemill", "blocked.md"))
	if err != nil {
		return false
	}
	line := "no reason written"
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "#")); l != "" {
			line = l
			break
		}
	}
	r.fail(run, blockedPrefix+truncate(line, 300))
	return true
}
