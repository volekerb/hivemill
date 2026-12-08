package hm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"factory/go/internal/shlex"
)

// A session that waits for a background task or background shell reads idle, and nothing writes its transcript until
// the completion notification. backgroundBusy sees such a job in the transcript.

// bgMarks are the substrings of the transcript lines that launch, stop or complete a background job.
var bgMarks = []string{`"backgroundTaskId"`, `"isAsync"`, `"status"`, `"task_type"`, `"timeoutMs"`, "<task-notification>", `"retrieval_status"`}

var bgTaskID = regexp.MustCompile(`<task-id>([^<]+)</task-id>`)
var bgStatus = regexp.MustCompile(`<status>([^<]+)</status>`)

// backgroundBusy reports whether the transcript of the run's latest task session was written since t, or shows a
// background job started less than the project's gate timeout ago that has not completed. An older job does not keep a
// run alive, nor does one of an earlier session, which was closed and never completes it.
func (r *Runner) backgroundBusy(run *Run, t time.Time) bool {
	_, limit := r.projectGate(run.Project)
	if limit <= 0 {
		limit = time.Hour
	}
	busy, observed := r.backgroundObserved(run, t, time.Now().Add(-limit))
	if observed {
		run.BackgroundUnknown = ""
		return busy
	}
	// Never turn a truncated or failed observation into a false stalled failure.
	since, err := time.Parse(time.RFC3339, run.BackgroundUnknown)
	if err != nil {
		run.BackgroundUnknown = nowISO()
	} else if time.Since(since) >= limit {
		r.hold(run, "background activity could not be inspected within the gate timeout; inspect the session transcript")
	}
	return true
}

const backgroundReadLimit = 8 << 20

func (r *Runner) backgroundObserved(run *Run, t, oldest time.Time) (busy, observed bool) {
	var grep strings.Builder
	for _, m := range bgMarks {
		grep.WriteString(" -e " + shlex.Quote(m))
	}
	sess, err := r.Store.Sessions(run.Task)
	if err != nil {
		return false, false
	}
	for _, s := range slices.Backward(sess) {
		if s.Role != "task" {
			continue
		}
		if run.cloned() {
			fresh := ""
			if !t.IsZero() { // zero: only the open jobs count, not a recent write
				fresh = fmt.Sprintf(`[ -n "$(find "$f" -mmin -%d)" ] && { echo fresh; break; }; `, max(int(time.Since(t).Minutes()+0.5), 1))
			}
			rc, out, _ := r.rsh(run.Machine, "", 30*time.Second, fmt.Sprintf(
				`{ sid=%s; for f in "$HOME"/.claude/projects/*/"$sid".jsonl; do [ -f "$f" ] || continue; %s`+
					`grep -F%s "$f"; rc=$?; [ "$rc" -le 1 ] || echo observation-error; done; echo observation-end; } | head -c %d`,
				shlex.Quote(s.SID), fresh, grep.String(), backgroundReadLimit+1))
			if strings.HasPrefix(out, "fresh\n") {
				return true, true
			}
			if rc != 0 || len(out) > backgroundReadLimit || !strings.HasSuffix(out, "observation-end\n") || strings.Contains(out, "\nobservation-error\n") || strings.HasPrefix(out, "observation-error\n") {
				return false, false
			}
			return openBackground([]byte(out), oldest), true
		}
		files, err := filepath.Glob(filepath.Join(r.Env.UserHome, ".claude", "projects", "*", s.SID+".jsonl"))
		if err != nil {
			return false, false
		}
		for _, path := range files {
			fi, err := os.Stat(path)
			if err != nil {
				return false, false
			}
			if !t.IsZero() && fi.ModTime().After(t) {
				return true, true
			}
			f, err := os.Open(path)
			if err != nil {
				return false, false
			}
			b, err := io.ReadAll(io.LimitReader(f, backgroundReadLimit+1))
			f.Close()
			if err != nil || len(b) > backgroundReadLimit {
				return false, false
			}
			if openBackground(b, oldest) {
				return true, true
			}
		}
		return false, true
	}
	return false, true
}

// openBackground reports whether the transcript shows a background job started after oldest with no completion. A
// launch is the result of a tool call (a background shell, an async agent, a skill forked into the background or a
// monitor). A completion is a task notification with a status, or the result of a call that stopped the task. A notification quoted in a tool result is not one.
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
				if m, status := bgTaskID.FindStringSubmatch(n), bgStatus.FindStringSubmatch(n); m != nil && status != nil {
					switch strings.TrimSpace(status[1]) {
					case "completed", "failed", "stopped", "cancelled", "killed":
						delete(started, m[1])
					}
				}
			}
		}
		var res struct {
			RetrievalStatus string `json:"retrieval_status"`
			Task            struct {
				ID     string `json:"task_id"`
				Status string `json:"status"`
			} `json:"task"`
			BackgroundTaskID string `json:"backgroundTaskId"`
			AgentID          string `json:"agentId"`
			IsAsync          bool   `json:"isAsync"`
			StoppedID        string `json:"task_id"`
			StoppedType      string `json:"task_type"`
			MonitorID        string `json:"taskId"`
			TimeoutMs        *int   `json:"timeoutMs"`
			Status           string `json:"status"`
			Background       bool   `json:"background"`
		}
		if l.Type != "user" || json.Unmarshal(l.ToolUseResult, &res) != nil {
			continue
		}
		if res.RetrievalStatus == "success" {
			switch res.Task.Status {
			case "completed", "failed", "stopped", "cancelled", "killed":
				delete(started, res.Task.ID)
			}
		}
		if res.StoppedType != "" {
			delete(started, res.StoppedID)
		}
		id := res.BackgroundTaskID
		if res.IsAsync || res.Status == "forked" && res.Background {
			id = res.AgentID
		} else if res.TimeoutMs != nil {
			id = res.MonitorID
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
