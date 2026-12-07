package hm

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// coldHomeServer is a handler on a fixture whose transcript scan waits for release; its clock stands still, so only a
// published scan can make the cached summary stale.
func coldHomeServer(t *testing.T, fail bool) (http.Handler, *obsServer, func()) {
	t.Helper()
	r := pollingToolFixture(t)
	r.Log.Machine = "box-a"
	now := time.Now().UTC().Format(time.RFC3339)
	e := ev(now, "session.started", "T-0001", "", "p1", "s-one", "task", nil)
	e.Machine = "box-a"
	writeEvents(t, r.Log.Path, e)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	s := h.(*obsServer)
	frozen := time.Now()
	s.now = func() time.Time { return frozen }
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	t.Cleanup(func() { finish(); waitUsageRefresh(t, s) })
	s.readUsage = func(ids []string) (map[string]SessUsage, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		if fail {
			return nil, errors.New("fixture read failed")
		}
		return readObsUsages(r.Env.UserHome, ids)
	}
	go s.warmUsages()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("startup did not start pricing")
	}
	return h, s, func() { finish(); waitUsageRefresh(t, s) }
}

func coldSummary(t *testing.T, h http.Handler) Summary {
	t.Helper()
	var sum Summary
	if err := json.Unmarshal([]byte(rawColdGet(t, h, "/api/obs/v1/summary")), &sum); err != nil {
		t.Fatal(err)
	}
	return sum
}

// While the scan is pending, Home is served from one summary build, and still says the costs are being calculated.
// The scan's end, failed or not, makes that summary stale at once (not after summaryTTL: the clock stands still).
func TestObsColdHomeBuildsSummaryOnceWhilePending(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[fail], func(t *testing.T) {
			h, _, release := coldHomeServer(t, fail)
			builds := summaryBuilds.Load()
			for range 5 {
				if body := rawColdGet(t, h, "/"); !strings.Contains(body, "Calculating") {
					t.Fatal("a pending Home does not say the costs are being calculated")
				}
			}
			if sum := coldSummary(t, h); !sum.Spend.UsageRead.Refreshing || !sum.Spend.UsageRead.Incomplete {
				t.Fatalf("pending summary lost its pending read: %+v", sum.Spend.UsageRead)
			}
			if n := summaryBuilds.Load() - builds; n > 1 {
				t.Fatalf("pending requests built the summary %d times", n)
			}
			release()
			builds = summaryBuilds.Load()
			sum := coldSummary(t, h)
			if n := summaryBuilds.Load() - builds; n != 1 {
				t.Fatalf("published scan rebuilt the summary %d times, want 1", n)
			}
			if fail {
				if !sum.Spend.UsageRead.Failed || sum.Spend.UsageRead.Refreshing {
					t.Fatalf("failed scan not in the summary: %+v", sum.Spend.UsageRead)
				}
				if body := rawColdGet(t, h, "/"); !strings.Contains(body, "Unavailable") {
					t.Fatal("Home does not say the costs are unavailable")
				}
			} else {
				if sum.Spend.UsageRead.Incomplete || sum.Spend.UsageRead.Refreshing || sum.Spend.UsageRead.At == "" {
					t.Fatalf("completed scan not in the summary: %+v", sum.Spend.UsageRead)
				}
				if body := rawColdGet(t, h, "/"); strings.Contains(body, "Calculating") {
					t.Fatal("Home still calculating after the scan")
				}
			}
			builds = summaryBuilds.Load()
			coldSummary(t, h)
			if n := summaryBuilds.Load() - builds; n != 0 {
				t.Fatalf("an unchanged scan rebuilt the summary %d times", n)
			}
		})
	}
}

// One Home request reads the events once and builds the summary at most once: home and the rail use the page's own.
func TestObsHomeLoadsOnce(t *testing.T) {
	r, _ := obsRunner(t)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	srv := h.(*obsServer)
	srv.warmUsages()
	waitUsageRefresh(t, srv)
	for i, want := range []int64{1, 0} { // stale cache, then the cached summary
		loads, builds := loadObsCalls.Load(), summaryBuilds.Load()
		if code, body := obsGet(t, h, "/"); code != 200 || strings.Contains(body, "render:") {
			t.Fatalf("/: %d", code)
		}
		loads, builds = loadObsCalls.Load()-loads-1, summaryBuilds.Load()-builds // obsGet's warmUsages reads once
		if loads != 1 || builds != want {
			t.Fatalf("request %d: %d event loads and %d summary builds, want 1 and %d", i, loads, builds, want)
		}
	}
}

// A summary built from Home's own load is the one summary() builds.
func TestObsSummaryFromPageMatches(t *testing.T) {
	t.Parallel()
	r, _ := obsRunner(t)
	for _, wide := range []bool{false, true} {
		h, err := r.obsHandler(wide)
		if err != nil {
			t.Fatal(err)
		}
		s := h.(*obsServer)
		frozen := time.Now()
		s.now = func() time.Time { return frozen }
		s.warmUsages()
		waitUsageRefresh(t, s)
		req := httptest.NewRequest("GET", "/", nil)
		req.Host = "127.0.0.1:7461"
		h.ServeHTTP(httptest.NewRecorder(), req)
		s.sumMu.Lock()
		fromPage := s.sum
		s.sum = nil
		s.sumMu.Unlock()
		fresh, err := s.summary()
		if err != nil {
			t.Fatal(err)
		}
		if fromPage == nil {
			t.Fatal("Home built no summary")
		}
		live := func(sum *Summary) Summary { // this machine's live readings move between two reads
			out := *sum
			out.Machines = append([]SummaryMachine(nil), sum.Machines...)
			for i := range out.Machines {
				out.Machines[i].MemMB, out.Machines[i].MachineReadings = nil, MachineReadings{}
			}
			return out
		}
		a, _ := json.Marshal(live(fromPage))
		b, _ := json.Marshal(live(fresh))
		if string(a) != string(b) {
			t.Fatalf("wide=%v: page-built summary differs:\n%s\n%s", wide, a, b)
		}
	}
}

// loadObsFull is loadObs as it was before the cache: every log parsed whole.
func loadObsFull(srcs []ObsSource) ([]Event, []string, error) {
	from := map[[32]byte]int{}
	var out []Event
	var machines []string
	for i, s := range srcs {
		machine := s.Label
		f, err := os.Open(s.Path)
		if os.IsNotExist(err) {
			machines = append(machines, machine)
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		var evs []Event
		named, all := map[string]bool{}, map[string]bool{}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 16<<20)
		for sc.Scan() {
			h := sha256.Sum256(sc.Bytes())
			var e Event
			if json.Unmarshal(sc.Bytes(), &e) != nil || e.Event == "" {
				continue
			}
			all[e.Machine] = true
			if j, ok := from[h]; ok && j != i {
				continue
			}
			from[h] = i
			if e.Machine != "" {
				named[e.Machine] = true
			}
			evs = append(evs, e)
		}
		err = sc.Err()
		f.Close()
		if err != nil {
			return nil, nil, err
		}
		if ms := setKeys(all); !s.Own && len(ms) == 1 {
			machine = ms[0]
		} else if !s.Own && len(ms) > 1 && !all[""] {
			machine = ""
		}
		machines = append(machines, machine)
		name := s.Label
		if ms := setKeys(named); !s.Own && len(ms) == 1 {
			name = ms[0]
		}
		for _, e := range evs {
			e.Machine, e.Harness = or(e.Machine, name), or(e.Harness, Harness)
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return evTime(out[i]).Before(evTime(out[j])) })
	return out, machines, nil
}

func sameAsFullLoad(t *testing.T, srcs []ObsSource, step string) {
	t.Helper()
	got, gm, err := loadObs(srcs)
	want, wm, werr := loadObsFull(srcs)
	if (err == nil) != (werr == nil) {
		t.Fatalf("%s: error %v, full read %v", step, err, werr)
	}
	if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(gm, wm) {
		t.Fatalf("%s: cached read differs from a full read:\n%+v %v\n%+v %v", step, got, gm, want, wm)
	}
}

func evLine(i int, machine string) string {
	b, _ := json.Marshal(Event{TS: time.Date(2026, 1, 1, 0, 0, i, 0, time.UTC).Format(time.RFC3339), Event: "task.note",
		TaskID: fmt.Sprintf("T-%04d", i), Machine: machine, Data: map[string]any{"n": float64(i)}})
	return string(b)
}

func appendTo(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func TestLoadObsIncremental(t *testing.T) {
	dir := t.TempDir()
	own, pulled := filepath.Join(dir, "events.jsonl"), filepath.Join(dir, "obs", "box-b", "events.jsonl")
	_ = os.MkdirAll(filepath.Dir(pulled), 0o700)
	srcs := []ObsSource{{Label: "box-a", Path: own, Own: true}, {Label: "b-alias", Path: pulled}, {Label: "gone", Path: filepath.Join(dir, "none")}}
	// a repeat within one log is kept, a copy in another log is dropped; junk, blank and CRLF lines as a full read sees them
	appendTo(t, own, evLine(1, "box-a")+"\n"+evLine(1, "box-a")+"\nnot json\n\n"+evLine(2, "box-a")+"\r\n")
	appendTo(t, pulled, evLine(2, "box-a")+"\r\n"+evLine(3, "box-b")+"\n")
	sameAsFullLoad(t, srcs, "first read")
	sameAsFullLoad(t, srcs, "unchanged")

	// a line still being written (no newline yet) counts as a full read counts it, and is read again once finished
	half := evLine(4, "")
	appendTo(t, own, half[:len(half)/2])
	sameAsFullLoad(t, srcs, "half a line")
	appendTo(t, own, half[len(half)/2:])
	sameAsFullLoad(t, srcs, "the line, without its newline")
	appendTo(t, own, "\n"+evLine(5, "box-a")+"\n")
	appendTo(t, pulled, evLine(6, "box-b")+"\n"+evLine(5, "box-a")+"\n")
	sameAsFullLoad(t, srcs, "appended")
	c := obsLogs[own]
	if c == nil || c.off == 0 || len(c.lines) == 0 {
		t.Fatal("the log was not kept")
	}
	kept := &c.lines[0]
	sameAsFullLoad(t, srcs, "appended again")
	if &obsLogs[own].lines[0] != kept {
		t.Fatal("an unchanged log was parsed again")
	}

	// shorter: parsed again
	if err := os.WriteFile(own, []byte(evLine(7, "box-a")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sameAsFullLoad(t, srcs, "truncated")
	// rewritten in place, longer, other first bytes
	if err := os.WriteFile(own, []byte(evLine(8, "box-a")+"\n"+evLine(9, "box-a")+"\n"+evLine(10, "box-a")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sameAsFullLoad(t, srcs, "rewritten")
	// replaced by another file of the same size (a pull renames its copy over the old one)
	b, _ := os.ReadFile(pulled)
	repl := strings.Replace(string(b), "box-b", "box-c", -1)
	tmp := pulled + ".new"
	if err := os.WriteFile(tmp, []byte(repl), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, pulled); err != nil {
		t.Fatal(err)
	}
	sameAsFullLoad(t, srcs, "replaced")
	// gone, then back
	if err := os.Remove(pulled); err != nil {
		t.Fatal(err)
	}
	sameAsFullLoad(t, srcs, "removed")
	appendTo(t, pulled, evLine(11, "box-b")+"\n")
	sameAsFullLoad(t, srcs, "back")
}

func TestLoadObsConcurrentAppends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	srcs := []ObsSource{{Label: "box-a", Path: path, Own: true}}
	appendTo(t, path, evLine(0, "box-a")+"\n")
	var wg sync.WaitGroup
	stop := make(chan struct{})
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				evs, _, err := loadObs(srcs)
				if err != nil {
					errs <- err
					return
				}
				for i, e := range evs { // every read is a prefix of the log, in order
					if e.TaskID != fmt.Sprintf("T-%04d", i) {
						errs <- fmt.Errorf("event %d is %s", i, e.TaskID)
						return
					}
				}
			}
		}()
	}
	for i := 1; i <= 200; i++ {
		line := evLine(i, "box-a") + "\n"
		appendTo(t, path, line[:10])
		appendTo(t, path, line[10:])
	}
	close(stop)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	sameAsFullLoad(t, srcs, "after the writes")
}

// Pages only read the shared events: after every page, wide and not, a read still equals a full one.
func TestObsPagesDoNotModifyCachedEvents(t *testing.T) {
	t.Parallel()
	r, _ := obsRunner(t)
	srcs := r.ObsSources(true)
	sameAsFullLoad(t, srcs, "before")
	for _, wide := range []bool{false, true} {
		h, err := r.obsHandler(wide)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/", "/now", "/spend", "/flow", "/quality", "/changelog", "/tasks", "/goals", "/board", "/limits",
			"/machines", "/task?k=box-a/T-1", "/api/obs/v1/summary", "/api/obs/v1/board", "/api/obs/v1/task?k=box-a/T-1", "/api/obs/now",
			"/api/obs/spend", "/api/obs/flow", "/api/portfolio", "/project?p=p1"} {
			obsGet(t, h, path)
		}
	}
	sameAsFullLoad(t, srcs, "after every page")
}

// OpenRuns is Runs without the finished ones, by the same rule activeRuns applies.
func TestOpenRunsMatchesRuns(t *testing.T) {
	_, s := testRunner(t, "")
	i := 0
	put := func(x Run) {
		i++
		x.Task = fmt.Sprintf("T-%04d", i)
		putRuns(t, s, &x)
	}
	for _, st := range []string{Working, Gated, Judging, Judged, Merging, Merged, Failed, Reverted, Cancelled, Held} {
		put(Run{State: st})
		put(Run{State: st, Eval: true})
	}
	put(Run{State: Failed, FailReason: "merge blocked: tier T3 needs the owner"})
	put(Run{State: Failed, FailReason: "merge blocked: conflicts"})
	put(Run{State: Failed, FailReason: "Merge Blocked: not this one"})
	put(Run{State: Failed, FailReason: "gate: merge blocked: not a prefix"})
	all, err := s.Runs()
	if err != nil {
		t.Fatal(err)
	}
	var want []Run
	for _, x := range all {
		if Active(x.State) || heldForOwner(&x) {
			want = append(want, x)
		}
	}
	got, err := s.OpenRuns()
	if err != nil {
		t.Fatal(err)
	}
	if len(want) < 12 || !reflect.DeepEqual(got, want) {
		t.Fatalf("open runs:\n%+v\nwant\n%+v", got, want)
	}
}

// refiled is cached, but a new re-file or a cancelled one shows at once.
func TestRefiledSeesChangesAtOnce(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	old := refileAdd(t, s, "zz-test old", "todo", "[]")
	if r.refiled()[old] {
		t.Fatal("refiled before any re-file")
	}
	re := refileAdd(t, s, "zz-test again", "todo", "[]")
	refileOf(t, s, re, old)
	if !r.refiled()[old] {
		t.Fatal("a new re-file is not seen")
	}
	cancelTask(t, s, re)
	if r.refiled()[old] {
		t.Fatal("a cancelled re-file still counts")
	}
}
