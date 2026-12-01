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
	"held":    "Nothing waits for you.",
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

// boardLine is the sentence above the columns: how much is open and how much of it is trouble.
func boardLine(b *Board) string {
	open, bad, held := 0, 0, 0
	for _, c := range b.Columns {
		if c.ID == "done" {
			continue
		}
		open += c.Count
		for _, g := range c.Groups {
			if c.ID == "held" {
				held += g.Count
			} else if g.Bad {
				bad += g.Count
			}
		}
	}
	if open == 0 {
		return "No open task."
	}
	out := plural(open, "open task", "open tasks") + "."
	if held > 0 {
		out += " " + plural(held, "waits", "wait") + " for you."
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
