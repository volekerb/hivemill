package hm

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// A manual: criterion turns T3 auto-merge off, so the owner would first hear of it at merge. Filing (or promoting) a
// task with such criteria asks the owner once, up front: keep them (checked at merge, as before) or rewrite the task.

// manualRefPrefix starts the ref of a task's manual-criteria question: manual:<task>:<fingerprint of the set>.
const manualRefPrefix = "manual:"

// ManualCriteria are the manual: criteria only the owner can check. An external handoff is an outside reviewer's.
func ManualCriteria(acceptance string) []Criterion {
	var out []Criterion
	for _, c := range Criteria(acceptance) {
		if c.Kind == "manual" && !externalCriterion(c) {
			out = append(out, c)
		}
	}
	return out
}

// ManualList is the criteria one per line, as the question and `task lint` print them.
func ManualList(cs []Criterion) string {
	var b strings.Builder
	for _, c := range cs {
		fmt.Fprintf(&b, "  %d. %s\n", c.ID, truncate(strings.Join(strings.Fields(c.Text), " "), 200))
	}
	return b.String()
}

// manualRef keys the question on the set of manual criteria: a later update with the same set finds it and asks nothing.
func manualRef(task string, cs []Criterion) string {
	h := sha256.New()
	for _, c := range cs {
		fmt.Fprintf(h, "%s\x00", strings.Join(strings.Fields(c.Text), " "))
	}
	return manualRefPrefix + task + ":" + hex.EncodeToString(h.Sum(nil))[:12]
}

// AskManual files the owner question about a dispatchable task's manual criteria (0 = none to ask about). A question
// for the same set is never filed twice; an open one for an earlier set is withdrawn.
func (r *Runner) AskManual(task string) (int64, bool, error) {
	s, err := r.sq()
	if err != nil {
		return 0, false, err
	}
	t, err := s.Task(task)
	if err != nil {
		return 0, false, err
	}
	// a draft is asked at promotion; a release task has no criteria to check
	if t.Kind == KindRelease || t.Status == "draft" || t.Status == "done" || t.Status == "cancelled" {
		return 0, false, nil
	}
	cs := ManualCriteria(t.Acceptance)
	ref := manualRef(t.ID, cs)
	if _, err := s.db.Exec(`UPDATE hm_asks SET status='withdrawn', answered=? WHERE status='open' AND ref LIKE ? AND ref<>?`,
		s.now(), manualRefPrefix+t.ID+":%", ref); err != nil {
		return 0, false, err
	}
	if len(cs) == 0 {
		return 0, false, nil
	}
	q := fmt.Sprintf("%s %q has %d manual criteria no worker can prove, so it never auto-merges and you check them at merge:\n%s"+
		"Answer `keep` to check them at merge, or `rewrite` to send the task back to draft so they become test:, cmd: or flow: proofs.",
		t.ID, t.Title, len(cs), ManualList(cs))
	id, created, err := s.AddAsk(Ask{Ref: ref, Project: t.Project, Goal: t.Goal, Task: t.ID, Question: q, AskedBy: r.actor(), To: AskToPlanner}) // the planner keeps or rewrites a criterion; the boss may sign it off
	if err == nil && created {
		_ = r.Log.Emit("ask.added", nil, Event{Project: t.Project, Data: map[string]any{"id": id, "by": r.actor(), "task": t.ID, "goal": t.Goal}})
	}
	return id, created, err
}

// manualRewrite reports an answer that asks for the rewrite (any other answer keeps the criteria).
func manualRewrite(answer string) bool {
	_, body, _ := splitViaBoss(answer)
	f := strings.Fields(strings.ToLower(body))
	return len(f) > 0 && strings.Trim(f[0], ".,;:!`'\"") == "rewrite"
}

// manualRewriteRefusal says why a rewrite answer to question a cannot send its task back to draft ("" = it can, or
// the answer is no rewrite of a manual-criteria question).
func (r *Runner) manualRewriteRefusal(s *SQLite, a *Ask, answer string) string {
	if a == nil || !strings.HasPrefix(a.Ref, manualRefPrefix) || !manualRewrite(answer) {
		return ""
	}
	t, err := s.Task(a.Task)
	if err != nil {
		return err.Error()
	}
	if run, _ := s.Run(t.ID); run != nil && Active(run.State) {
		return fmt.Sprintf("%s has an active run (%s): `hivemill run stop %s` first, then answer rewrite", t.ID, run.State, t.ID)
	}
	if t.Status != "todo" && t.Status != "blocked" && t.Status != "draft" {
		return fmt.Sprintf("%s is %s, not todo: change its criteria by hand (`hivemill task update %s --acceptance-file F`)", t.ID, t.Status, t.ID)
	}
	return ""
}

// rewriteManual sends the task of an answered rewrite back to draft and frees the question's ref, so promoting it
// again with the same manual criteria asks again.
func (r *Runner) rewriteManual(s *SQLite, a *Ask) error {
	if _, err := s.db.Exec(`UPDATE hm_asks SET ref='used:' || id || ':' || ref WHERE id=? AND ref=?`, a.ID, a.Ref); err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE tasks SET status='draft', updated=? WHERE id=? AND status IN ('todo','blocked')`, s.now(), a.Task); err != nil {
		return err
	}
	_ = r.Log.Emit("task.drafted", nil, Event{TaskID: a.Task, GoalID: a.Goal, Project: a.Project,
		Data: map[string]any{"ask": a.ID, "why": "the owner asked to rewrite its manual criteria"}})
	return nil
}
