package hm

import (
	"bufio"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const lockNo = "No, wait: the approval is withdrawn."

// openOther files an open question of task that is not the held one.
func (c *carryFixture) openOther(t *testing.T, task string) int64 {
	t.Helper()
	id, _, err := c.s.AddAsk(Ask{Task: task, Project: "www", Goal: "G-001", Question: "Is the plan for " + task + " still right?", AskedBy: "zz"})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// answered reports whether question id is answered.
func answered(t *testing.T, s *SQLite, id int64) bool {
	t.Helper()
	a, err := s.Ask(id)
	if err != nil || a == nil {
		t.Fatalf("ask #%d: %v %v", id, a, err)
	}
	return a.Status == "answered"
}

// holdAnswerLock takes the answer lock of task as another holder would, with the merge note note.
func holdAnswerLock(t *testing.T, r *Runner, task, note string) *runnerLock {
	t.Helper()
	l, err := r.lockErr(answerLockName(task), false)
	if err != nil {
		t.Fatal(err)
	}
	setMergeNote(l, note, "abc")
	t.Cleanup(func() { l.Close() })
	return l
}

func TestAnswerDuringMergeCall(t *testing.T) {
	t.Parallel()

	t.Run("an answer recorded before the merge call stops it", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		c.merging(t)
		id := c.openOther(t, c.run.Task)
		var out bytes.Buffer
		c.r.Out = &out
		if err := c.r.closeAsk(id, true, lockNo, "owner", ""); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "merged") {
			t.Fatalf("an answer before any merge call reports a merge: %q", out.String())
		}
		c.r.mergeNow(c.run, c.run.Head, true)
		putRuns(t, c.s, c.run)
		c.overruled(t, id)
	})

	t.Run("an answer during the merge call waits, is recorded and reports the merge", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		c.merging(t)
		id := c.openOther(t, c.run.Task)
		var out bytes.Buffer
		c.r.Out = &out
		started, release := make(chan struct{}), make(chan struct{})
		gh := c.r.Tools.GH
		c.r.Tools.GH = func(dir string, args ...string) (int, string, string) {
			if len(args) > 1 && args[0] == "pr" && args[1] == "merge" {
				close(started)
				<-release
			}
			return gh(dir, args...)
		}
		merged := make(chan struct{})
		go func() {
			defer close(merged)
			c.r.mergeNow(c.run, c.run.Head, true)
		}()
		<-started
		answerErr := make(chan error, 1)
		go func() { answerErr <- c.r.closeAsk(id, true, lockNo, "owner", "") }()
		select {
		case err := <-answerErr:
			t.Fatalf("the answer did not wait for the merge call: %v", err)
		case <-time.After(300 * time.Millisecond):
		}
		if answered(t, c.s, id) {
			t.Fatal("the answer was recorded while the merge call ran")
		}
		close(release)
		<-merged
		if err := <-answerErr; err != nil {
			t.Fatal(err)
		}
		if !answered(t, c.s, id) {
			t.Fatal("the answer was lost")
		}
		if c.run.State != Merged || len(c.merges) != 1 {
			t.Fatalf("state %s, hold %q, merges %d, want merged once", c.run.State, c.run.MergeHold, len(c.merges))
		}
		line := strings.TrimSpace(out.String())
		if strings.Count(line, "\n") != 0 || !strings.Contains(line, c.run.Task+": the PR "+c.run.PRURL+" was merged before this answer was recorded") {
			t.Fatalf("the answer does not report the merge in one line: %q", out.String())
		}
	})
}

func TestMergeAnswerLockLimits(t *testing.T) {
	t.Parallel()

	t.Run("the wait is bounded and the answer is recorded anyway", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		holdAnswerLock(t, c.r, c.run.Task, mergeNoteCalling)
		id := c.openOther(t, c.run.Task)
		var out bytes.Buffer
		c.r.Out, c.r.AnswerWait = &out, 300*time.Millisecond
		start := time.Now()
		if err := c.r.closeAsk(id, true, lockNo, "owner", ""); err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d < 300*time.Millisecond || d > 10*time.Second {
			t.Fatalf("the answer waited %s, want the 300ms limit", d)
		}
		if !answered(t, c.s, id) {
			t.Fatal("the answer was lost after the wait")
		}
		if !strings.Contains(out.String(), "may have been merged before this answer was recorded") {
			t.Fatalf("output %q", out.String())
		}
	})

	t.Run("a wait that ran out behind no merge call reports no merge", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		holdAnswerLock(t, c.r, c.run.Task, mergeNoteAnswer) // another answer that hangs
		id := c.openOther(t, c.run.Task)
		var out bytes.Buffer
		c.r.Out, c.r.AnswerWait = &out, 100*time.Millisecond
		if err := c.r.closeAsk(id, true, lockNo, "owner", ""); err != nil {
			t.Fatal(err)
		}
		if !answered(t, c.s, id) || strings.Contains(out.String(), "merged") || !strings.Contains(out.String(), "recorded without it") {
			t.Fatalf("answered %v, output %q", answered(t, c.s, id), out.String())
		}
	})

	t.Run("an approving answer reports nothing", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		holdAnswerLock(t, c.r, c.run.Task, mergeNoteCalling)
		id := c.openOther(t, c.run.Task)
		var out bytes.Buffer
		c.r.Out, c.r.AnswerWait = &out, 50*time.Millisecond
		if err := c.r.closeAsk(id, true, "approved", "owner", ""); err != nil {
			t.Fatal(err)
		}
		if !answered(t, c.s, id) || out.Len() != 0 {
			t.Fatalf("answered %v, output %q", answered(t, c.s, id), out.String())
		}
	})

	t.Run("a crashed holder blocks nobody", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		c.merging(t)
		file := filepath.Join(c.r.Env.StateDir(), "locks", answerLockName(c.run.Task)+".lock")
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(exe, "-test.run=^TestMergeAnswerLockHelperProcess$")
		cmd.Env = append(os.Environ(), "HIVEMILL_ANSWER_LOCK_HELPER="+file)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || !strings.HasPrefix(line, "locked") {
			_ = cmd.Process.Kill()
			t.Fatalf("helper: %q %v", line, err)
		}
		id := c.openOther(t, c.run.Task)
		var out bytes.Buffer
		c.r.Out, c.r.AnswerWait = &out, time.Minute
		answerErr := make(chan error, 1)
		go func() { answerErr <- c.r.closeAsk(id, true, lockNo, "owner", "") }()
		time.Sleep(200 * time.Millisecond) // the answer waits for the merge call
		if answered(t, c.s, id) {
			t.Fatal("the answer did not wait for the live holder")
		}
		_ = cmd.Process.Signal(syscall.SIGKILL) // the holder crashes in the merge call
		_ = cmd.Wait()
		start := time.Now()
		select {
		case err := <-answerErr:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the dead holder still blocks the answer")
		}
		if d := time.Since(start); d > 5*time.Second || !answered(t, c.s, id) {
			t.Fatalf("the answer waited %s for a dead holder (answered %v)", d, answered(t, c.s, id))
		}
		if !strings.Contains(out.String(), "may have been merged") {
			t.Fatalf("a merge call that ended in a crash is not reported: %q", out.String())
		}
		c.r.mergeNow(c.run, c.run.Head, true) // the runner takes the lock again: the answer holds the run
		putRuns(t, c.s, c.run)
		c.overruled(t, id)
	})

	t.Run("a note left by an older merge call reports only a crashed call, once", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		answer := func() string {
			t.Helper()
			id := c.openOther(t, c.run.Task)
			var out bytes.Buffer
			c.r.Out = &out
			if err := c.r.closeAsk(id, true, lockNo, "owner", ""); err != nil {
				t.Fatal(err)
			}
			if !answered(t, c.s, id) {
				t.Fatal("the answer was lost")
			}
			return out.String()
		}
		for _, note := range []string{mergeNoteMerged, mergeNoteCalled, mergeNoteOpen, mergeNoteLooking} {
			holdAnswerLock(t, c.r, c.run.Task, note).Close()
			if out := answer(); out != "" {
				t.Fatalf("note %s: output %q", note, out)
			}
		}
		holdAnswerLock(t, c.r, c.run.Task, mergeNoteCalling).Close() // a merge call that crashed
		if out := answer(); !strings.Contains(out, "may have been merged before this answer was recorded") {
			t.Fatalf("a crashed merge call: output %q", out)
		}
		if out := answer(); out != "" {
			t.Fatalf("the crashed call was reported twice: %q", out)
		}
	})

	t.Run("an answer that waited for another answer reports nothing", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		holdAnswerLock(t, c.r, c.run.Task, mergeNoteCalling).Close() // a crash left the note
		first := c.r.answerLock(c.run.Task, time.Minute)             // another answer records
		if first == nil || first.l == nil {
			t.Fatal("the first answer did not take the lock")
		}
		id := c.openOther(t, c.run.Task)
		var out bytes.Buffer
		c.r.Out = &out
		answerErr := make(chan error, 1)
		go func() { answerErr <- c.r.closeAsk(id, true, lockNo, "owner", "") }()
		time.Sleep(100 * time.Millisecond)
		first.release()
		if err := <-answerErr; err != nil {
			t.Fatal(err)
		}
		if !answered(t, c.s, id) || out.Len() != 0 {
			t.Fatalf("answered %v, output %q", answered(t, c.s, id), out.String())
		}
	})

	t.Run("every answer that waited for the merge call reports it", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		call := holdAnswerLock(t, c.r, c.run.Task, mergeNoteCalling) // the merge call
		out := &lockedBuffer{}
		c.r.Out = out
		ids := []int64{c.openOther(t, c.run.Task), c.openOther(t, c.run.Task)}
		if ids[0] == ids[1] {
			t.Fatal("one question, want two")
		}
		answerErr := make(chan error, len(ids))
		for _, id := range ids {
			go func() { answerErr <- c.r.closeAsk(id, true, lockNo, "owner", "") }()
		}
		time.Sleep(200 * time.Millisecond)
		setMergeNote(call, mergeNoteMerged, "abc")
		call.Close()
		for range ids {
			if err := <-answerErr; err != nil {
				t.Fatal(err)
			}
		}
		if n := strings.Count(out.String(), "was merged before this answer was recorded"); n != len(ids) {
			t.Fatalf("%d of %d answers reported the merge: %q", n, len(ids), out.String())
		}
	})

	t.Run("answers on other tasks do not wait", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		holdAnswerLock(t, c.r, c.run.Task, mergeNoteCalling)
		id := c.openOther(t, "T-0002")
		var out bytes.Buffer
		c.r.Out, c.r.AnswerWait = &out, 10*time.Second
		start := time.Now()
		if err := c.r.closeAsk(id, true, lockNo, "owner", ""); err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d > 2*time.Second || !answered(t, c.s, id) || out.Len() != 0 {
			t.Fatalf("waited %s, answered %v, output %q", d, answered(t, c.s, id), out.String())
		}
	})

	t.Run("without the lock nothing merges, the next pass does", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		c.merging(t)
		l := holdAnswerLock(t, c.r, c.run.Task, mergeNoteOpen)
		c.r.mergeNow(c.run, c.run.Head, true)
		if len(c.merges) != 0 || c.run.State != Merging || !strings.HasPrefix(c.run.MergeHold, answerBusyHold) {
			t.Fatalf("state %s, hold %q, merges %d, want no merge in this pass", c.run.State, c.run.MergeHold, len(c.merges))
		}
		putRuns(t, c.s, c.run)
		l.Close()
		for range 3 {
			if c.run.State != Merged {
				c.pass(t)
			}
		}
		if c.run.State != Merged || len(c.merges) != 1 {
			t.Fatalf("the next pass did not merge: state %s, hold %q, merges %d", c.run.State, c.run.MergeHold, len(c.merges))
		}
	})
}

// TestMergeAnswerLockHelperProcess is the merge call of another runner process: it takes the answer lock, says
// "locked" and waits to be killed. It does nothing in a normal test run.
func TestMergeAnswerLockHelperProcess(t *testing.T) {
	file := os.Getenv("HIVEMILL_ANSWER_LOCK_HELPER")
	if file == "" {
		t.Skip("helper process only")
	}
	_ = os.MkdirAll(filepath.Dir(file), 0o700)
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	setMergeNote(&runnerLock{File: f}, mergeNoteCalling, "abc")
	os.Stdout.WriteString("locked\n")
	time.Sleep(time.Minute)
}

// lockedBuffer is an output that answers in several goroutines may share.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *lockedBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *lockedBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}
