package hm

import (
	"fmt"
	"strings"
)

// The Board page (/board): the answer of /api/obs/v1/board as columns of cards. Design: docs/design/obs-ui.md.

// boardShown is how many cards of one cause a column shows before "and N more".
const boardShown = 5

var boardEmpty = map[string]string{
	"queued":  "Nothing waits to start.",
	"working": "No session is building.",
	"ci":      "Nothing waits for CI.",
	"merge":   "Nothing waits to merge.",
	"held":    "No task is held.",
}

// causeName is the heading of a group: its cause, or what "trouble without a named cause" means on the board.
// Held needs none: the column is the reason.
func causeName(col string, g BoardGroup) string {
	if g.Cause == "" && g.Bad && col != "held" {
		return "Over the stage limit"
	}
	return g.Cause
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// boardLine is the sentence above the columns: how much is open, what waits for the owner (ownerWaiting, which also
// counts questions that hold no card) and how much is trouble.
func boardLine(b *Board, waiting int) string {
	open, bad := 0, 0
	for _, c := range b.Columns {
		if c.ID == "done" {
			continue
		}
		open += c.Count
		for _, g := range c.Groups {
			if c.ID != "held" && g.Bad {
				bad += g.Count
			}
		}
	}
	out := "No open task."
	if open > 0 {
		out = plural(open, "open task", "open tasks") + "."
	}
	if waiting > 0 {
		out += " " + waitsLine(waiting) + "."
	}
	if bad > 0 {
		out += " " + plural(bad, "is", "are") + " in trouble."
	}
	return out
}

// doneLine is today's finished tasks as one sentence.
func doneLine(d BoardDone) string {
	var parts []string
	if d.Merged > 0 {
		parts = append(parts, fmt.Sprintf("%d merged", d.Merged))
	}
	if d.FailedRefiled > 0 {
		parts = append(parts, fmt.Sprintf("%d failed and re-filed", d.FailedRefiled))
	}
	if d.Failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed, not re-filed", d.Failed))
	}
	if d.Cancelled > 0 {
		parts = append(parts, fmt.Sprintf("%d cancelled", d.Cancelled))
	}
	if len(parts) == 0 {
		return "Nothing finished today."
	}
	return strings.Join(parts, ", ") + "."
}

// cardParts splits a group's cards into the ones shown and the ones behind "and N more". One card is never hidden alone.
func cardParts(g BoardGroup) [][]BoardCard {
	n := min(len(g.Cards), boardShown)
	if g.Count == boardShown+1 && len(g.Cards) == g.Count {
		n = g.Count
	}
	return [][]BoardCard{g.Cards[:n], g.Cards[n:]}
}

var boardQuiet = map[string]string{"working": "At work", "ci": "Checks running", "held": "Needs your answer"}

// groupName is the label a group folds under: its cause, or what the lane's ordinary cards are doing.
func groupName(col string, g BoardGroup) string {
	return or(causeName(col, g), or(boardQuiet[col], "Other"))
}

// holdsCard says whether the task opened in the panel is among these cards, so the fold around it renders open.
func holdsCard(cards []BoardCard, pn *boardPanel) bool {
	for _, c := range cards {
		if pn != nil && c.Key != "" && c.Key == pn.Key {
			return true
		}
	}
	return false
}

// panelSteps is how many of the latest steps the panel lists.
const panelSteps = 6

// boardPanel is one task beside the board (/board?t=<key>): a compact Investigate summary of its run (state, the
// phase it is in, its latest steps, then its facts). Every stage fact is read from the run view, which walks the one
// stage machine (stageSpans) that Investigate and Flow walk; the panel computes no stage of its own. Task is empty
// when the key names no task.
type boardPanel struct {
	Key, Task, Title, PR string
	Foreign              bool // from another machine's log: its title is not here
	Run                  *RunView
	Phase                *RunPhase // where the task is, or the last phase it reached
	Steps                []RunRow  // the latest attempt's newest steps, newest first
	Earlier              int       // steps of that attempt the panel leaves out
}

// boardPanel builds the panel from the events already loaded. It reads no prompt file and leaves the cached board
// alone, so an open panel costs one trace.
func (s *obsServer) boardPanel(o *Obs, key string) *boardPanel {
	pn := &boardPanel{Key: key}
	t := o.Tasks[key]
	if t == nil {
		return pn
	}
	rd := s.redactor()
	pn.Task, pn.PR, pn.Foreign = t.Task, httpsURL(t.PR), t.Origin != s.r.Machine()
	if !pn.Foreign {
		if x, err := s.r.Store.Task(t.Task); err == nil && x != nil {
			pn.Title = rd.title(x.Title)
		}
	}
	tr := &TraceV1{API: ObsAPI, Key: t.Key, PR: pn.PR, Outcome: t.Row.Outcome, Trace: buildTrace(t), Prompts: map[int]*TracePrompt{}}
	tr.UsageRead = o.UsageRead
	pn.Run = runViewLimits(rd.trace(tr), o.Now, StuckLimits(s.r.Store))
	pn.Run.Facts = taskFacts(t, pn.Run, o.TaskSessions(t))
	pn.Phase = panelPhase(pn.Run)
	if len(pn.Run.Attempts) > 0 {
		rows := pn.Run.Attempts[0].Rows
		for i := len(rows) - 1; i >= 0 && len(pn.Steps) < panelSteps; i-- {
			pn.Steps = append(pn.Steps, rows[i])
		}
		pn.Earlier = len(rows) - len(pn.Steps)
	}
	return pn
}

// panelPhase picks the phase the run view marks current, or else the last one it reached. It only selects from
// RunView.Phases: the run view decides where the task is.
func panelPhase(v *RunView) *RunPhase {
	var last *RunPhase
	for i := range v.Phases {
		switch ph := &v.Phases[i]; {
		case ph.Now:
			return ph
		case ph.Reached:
			last = ph
		}
	}
	return last
}

// The compact board spends lane width on work; all stages remain available as a
// comparison view and empty stages retain their status in one disclosure.
func (p *obsPage) BoardAll() bool { return p.Sel.Get("view") == "all" }

func (p *obsPage) BoardColumns() []BoardColumn {
	var out []BoardColumn
	for _, col := range p.BoardPg.Columns {
		if p.BoardAll() || col.Count > 0 {
			out = append(out, col)
		}
	}
	return out
}

func (p *obsPage) BoardEmpty() []BoardColumn {
	if p.BoardAll() {
		return nil
	}
	var out []BoardColumn
	for _, col := range p.BoardPg.Columns {
		if col.Count == 0 {
			out = append(out, col)
		}
	}
	return out
}

func (p *obsPage) BoardQ(kv ...string) string {
	if p.BoardAll() {
		kv = append([]string{"view", "all"}, kv...)
	}
	return p.Q("/board", kv...)
}
