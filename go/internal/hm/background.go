package hm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"factory/go/internal/shlex"
)

// A session that waits for a background task or background shell reads idle, and nothing writes its transcript until
// the completion notification. backgroundBusy sees such a job in the transcript.

// bgMarks are the substrings of the transcript lines that launch, stop or complete a background job.
var bgMarks = []string{`"backgroundTaskId"`, `"isAsync":true`, `"task_type"`, "<task-notification>"}

var bgTaskID = regexp.MustCompile(`<task-id>([^<]+)</task-id>`)

// backgroundBusy reports whether a transcript of the run's task sessions was written since t, or shows a background
// job started less than the project's gate timeout ago that has not completed. An older job does not keep a run alive.
func (r *Runner) backgroundBusy(run *Run, t time.Time) bool {
	_, limit := r.projectGate(run.Project)
	if limit <= 0 {
		limit = time.Hour
	}
	oldest := time.Now().Add(-limit)
	var grep strings.Builder
	for _, m := range bgMarks {
		grep.WriteString(" -e " + shlex.Quote(m))
	}
	sess, _ := r.Store.Sessions(run.Task)
	for _, s := range sess {
		if s.Role != "task" {
			continue
		}
		if run.cloned() { // the transcripts are on the session's machine
			rc, out, _ := r.rsh(run.Machine, "", 30*time.Second, fmt.Sprintf(
				`sid=%s; for f in "$HOME"/.claude/projects/*/"$sid".jsonl; do [ -f "$f" ] || continue; `+
					`[ -n "$(find "$f" -mmin -%d)" ] && echo fresh; grep -F%s "$f"; done; true`,
				shlex.Quote(s.SID), max(int(time.Since(t).Minutes()+0.5), 1), grep.String()))
			if rc == 0 && (strings.Contains("\n"+out, "\nfresh\n") || openBackground([]byte(out), oldest)) {
				return true
			}
			continue
		}
		files, _ := filepath.Glob(filepath.Join(r.Env.UserHome, ".claude", "projects", "*", s.SID+".jsonl"))
		for _, f := range files {
			if fi, err := os.Stat(f); err == nil && fi.ModTime().After(t) {
				return true
			}
			if b, err := os.ReadFile(f); err == nil && openBackground(b, oldest) {
				return true
			}
		}
	}
	return false
}

// openBackground reports whether the transcript shows a background job started after oldest with no completion. A
// launch is the result of a tool call (a background shell or an async agent). A completion is a task notification with
// a status, or the result of a call that stopped the task. A notification quoted in a tool result is not one.
func openBackground(transcript []byte, oldest time.Time) bool {
	started := map[string]time.Time{}
	for _, line := range bytes.Split(transcript, []byte("\n")) {
		if !hasBgMark(line) {
			continue
		}
		var l struct {
			Type, Timestamp string
			Content         json.RawMessage
			Origin          struct{ Kind string }
			Attachment      struct {
				Type   string
				Prompt json.RawMessage
			}
			Message       struct{ Content json.RawMessage }
			ToolUseResult json.RawMessage
		}
		// a field of another shape leaves the rest of the line decoded
		_ = json.Unmarshal(line, &l)
		var notice json.RawMessage
		switch {
		case l.Type == "queue-operation":
			notice = l.Content
		case l.Attachment.Type == "queued_command":
			notice = l.Attachment.Prompt
		case l.Origin.Kind == "task-notification":
			notice = l.Message.Content
		}
		var text string
		if json.Unmarshal(notice, &text) == nil {
			for _, n := range strings.Split(text, "</task-notification>") {
				// without a status it is news of a task that still runs
				if m := bgTaskID.FindStringSubmatch(n); m != nil && strings.Contains(n, "<status>") {
					delete(started, m[1])
				}
			}
		}
		var res struct {
			BackgroundTaskID string `json:"backgroundTaskId"`
			AgentID          string `json:"agentId"`
			IsAsync          bool   `json:"isAsync"`
			StoppedID        string `json:"task_id"`
			StoppedType      string `json:"task_type"`
		}
		if l.Type != "user" || json.Unmarshal(l.ToolUseResult, &res) != nil {
			continue
		}
		if res.StoppedType != "" {
			delete(started, res.StoppedID)
		}
		id := res.BackgroundTaskID
		if res.IsAsync {
			id = res.AgentID
		}
		if at, err := time.Parse(time.RFC3339, l.Timestamp); err == nil && id != "" {
			started[id] = at
		}
	}
	for _, at := range started {
		if at.After(oldest) {
			return true
		}
	}
	return false
}

func hasBgMark(line []byte) bool {
	for _, m := range bgMarks {
		if bytes.Contains(line, []byte(m)) {
			return true
		}
	}
	return false
}
