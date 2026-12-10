package hm

import (
	"fmt"
	"strings"
	"time"
)

// A merge note is something the owner should read after a run merged, that did not hold it: an unasked change the
// judge cleared in a risk-tier path (unasked.go), a pure addition under a guard path, or a touch of the gate's own
// files (merguard.go, Limit.Note). The runner records each as an event merge.note on the task, lists it in the daily
// digest and in the boss brief, as it does the boss's own decisions (boss_decision_log.go).

// Kinds of merge note.
const (
	noteKindUnasked = "unasked change"
	noteKindLimit   = "limit"
)

// MergeNote is one note on a merge.
type MergeNote struct {
	Task string    `json:"task"`
	Kind string    `json:"kind"`
	Text string    `json:"text"`
	Head string    `json:"head,omitempty"`
	At   time.Time `json:"at"`
}

// mergeNoteOf reads e as a merge note; ok is false for any other event.
func mergeNoteOf(e Event) (MergeNote, bool) {
	if e.Event != "merge.note" {
		return MergeNote{}, false
	}
	at, err := time.Parse(time.RFC3339, e.TS)
	if err != nil {
		return MergeNote{}, false
	}
	n := MergeNote{Task: e.TaskID, At: at}
	n.Kind, _ = e.Data["kind"].(string)
	n.Text, _ = e.Data["note"].(string)
	n.Head, _ = e.Data["head"].(string)
	return n, n.Text != ""
}

// MergeNotes are the notes recorded since a time, oldest first. The boss brief calls it on every owner prompt, so it
// reads only the end of the event log (eventsSince).
func (r *Runner) MergeNotes(since time.Time) ([]MergeNote, error) {
	evs, err := eventsSince(r.Log.Path, since)
	if err != nil {
		return nil, err
	}
	var out []MergeNote
	for _, e := range evs {
		if n, ok := mergeNoteOf(e); ok && !n.At.Before(since) {
			out = append(out, n)
		}
	}
	return out, nil
}

// Line is the note in one line.
func (n MergeNote) Line() string {
	return fmt.Sprintf("%s merged with a note, %s %s: %s", n.At.Format("2006-01-02 15:04"), n.Task, n.Kind, n.Text)
}

// recordMergeNotes records the notes of a merge that is about to go ahead at head: the limit notes the guard found and
// the notes of the judge's MERGE verdict of that head. Once per head and text, not again on each retry of a failed
// merge (as guardedEvent).
func (r *Runner) recordMergeNotes(run *Run, head string, limits []Limit) {
	type note struct{ kind, text string }
	var all []note
	for _, l := range limits {
		all = append(all, note{noteKindLimit, l.String()})
	}
	if n := len(run.Verdicts); n > 0 {
		if v := run.Verdicts[n-1]; v.Verdict == VerdictMerge && v.Head == head {
			for _, t := range v.Notes {
				all = append(all, note{noteKindUnasked, t})
			}
		}
	}
	if len(all) == 0 {
		return
	}
	var keys []string
	for _, x := range all {
		keys = append(keys, x.text)
	}
	key := head + " " + strings.Join(keys, "; ")
	if run.Noted == key {
		return
	}
	run.Noted = key
	for _, x := range all {
		_ = r.Log.Emit("merge.note", run, Event{Data: map[string]any{"kind": x.kind, "note": oneLine(x.text, 400), "head": head, "pr": run.PRURL}})
	}
}
