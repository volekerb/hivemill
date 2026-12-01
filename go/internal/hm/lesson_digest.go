package hm

import (
	"fmt"
	"strings"
)

// DigestLessons combines changes within the digest day with current backlog counts.
// A nil section means that no lessons exist, not that the backlog is empty.
type DigestLessons struct {
	New                  []DigestLesson `json:"new"`
	Applied              []DigestLesson `json:"applied"`
	Verified             []DigestLesson `json:"verified"`
	Open                 int            `json:"open"`
	AwaitingVerification int            `json:"awaiting_verification"`
}
type DigestLesson struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Roles    string   `json:"roles"`
	Status   string   `json:"status"`
	Evidence string   `json:"evidence,omitempty"`
	PRs      []string `json:"prs,omitempty"`
}

func (s *SQLite) digestLessons(in func(string) bool) (*DigestLessons, error) {
	lessons, err := s.Lessons("", "")
	if err != nil || len(lessons) == 0 {
		return nil, err
	}
	d := &DigestLessons{New: []DigestLesson{}, Applied: []DigestLesson{}, Verified: []DigestLesson{}}
	for _, l := range lessons {
		row := DigestLesson{ID: l.ID, Title: l.Title, Roles: l.Roles, Status: l.Status, Evidence: l.Evidence}
		switch l.Status {
		case "open":
			d.Open++
		case "applied":
			d.AwaitingVerification++
		}
		if in(l.Created) {
			d.New = append(d.New, row)
		}
		if in(l.AppliedAt) {
			detail, err := s.Lesson(l.ID)
			if err != nil {
				return nil, err
			}
			seen := map[string]bool{}
			for _, link := range detail.Links {
				if link.PR != "" && !seen[link.PR] {
					row.PRs = append(row.PRs, link.PR)
					seen[link.PR] = true
				}
			}
			d.Applied = append(d.Applied, row)
		}
		if in(l.VerifiedAt) {
			d.Verified = append(d.Verified, row)
		}
	}
	return d, nil
}

func (d *DigestLessons) markdown(b *strings.Builder) {
	if d == nil {
		return
	}
	line := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	fmt.Fprint(b, "\n## Lessons\n\n### New\n")
	for _, l := range d.New {
		fmt.Fprintf(b, "- %s [%s] %s (%s)\n", l.ID, line(l.Roles), line(l.Title), l.Status)
	}
	fmt.Fprint(b, "\n### Applied\n")
	for _, l := range d.Applied {
		fmt.Fprintf(b, "- %s %s — %s\n", l.ID, line(l.Title), or(strings.Join(l.PRs, ", "), "no PR recorded"))
	}
	fmt.Fprint(b, "\n### Verified\n")
	for _, l := range d.Verified {
		fmt.Fprintf(b, "- %s %s — %s\n", l.ID, line(l.Title), line(l.Evidence))
	}
	fmt.Fprintf(b, "\nOpen: %d · applied, awaiting verification: %d (current totals)\n", d.Open, d.AwaitingVerification)
}
