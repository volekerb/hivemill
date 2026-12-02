package tokens

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// Cases are ported from the Python tests (module names):
//
//	historical Cursor pane-limit fixtures; native parser coverage is retained
//	tests/test_web_cursor_limits.py   LIMIT_STATE, plan line and header pill text ("limited until 11-05")
const limitText = "You've hit your usage limit for Opus\n\nResets November 5, 2026\n\notherModelsLimitSwitchTarget composer-2.5\n"

func TestCursorLimits(t *testing.T) {
	t.Run("parse fixture limit error", func(t *testing.T) {
		p, ok := ParseLimitError(limitText)
		if !ok || p.Model != "Opus" || p.Reset != "2026-11-05" || p.SwitchTarget != "composer-2.5" {
			t.Fatalf("%+v %v", p, ok)
		}
	})
	t.Run("no error returns none", func(t *testing.T) {
		if p, ok := ParseLimitError("All normal\n"); ok {
			t.Fatalf("got %+v", p)
		}
	})
	t.Run("reset forms", func(t *testing.T) {
		for in, want := range map[string]string{
			"usage limit for X. resets on 2026-12-31":          "2026-12-31",
			"usage limit for X\nReset Dec 3, 2026":             "2026-12-03",
			"usage limit for X\nresets  February 30 2026":      "February 30 2026", // invalid day: kept as written
			"usage limit for X\nno reset here":                 "",
			"USAGE LIMIT FOR  Grok 4.7\nResets january 9 2027": "2027-01-09",
		} {
			p, ok := ParseLimitError(in)
			if !ok || p.Reset != want {
				t.Errorf("%q: reset %q ok=%v, want %q", in, p.Reset, ok, want)
			}
		}
		if p, _ := ParseLimitError(`usage limit for "Opus".`); p.Model != "Opus" {
			t.Errorf("quoted model: %q", p.Model)
		}
		if _, ok := ParseLimitError("usage limit reached"); ok {
			t.Error("no 'for <model>' must not parse")
		}
	})
	t.Run("plan line and header pill (test_web_cursor_limits)", func(t *testing.T) {
		state := LimitState{
			"composer-2.5":  {"status": "limited", "reset": "2026-11-05", "switch_target": "composer-2.5"},
			"grok-4.7-high": {"status": "ok"},
		}
		d := &DisplayData{Tier: PlanTier, Models: ModelRows(state), Hours: 2}
		if got := PlanLine(d); got != "Pro · limited until 11-05" {
			t.Errorf("plan line %q", got)
		}
		if got := HeaderPill(d); got != "Cursor usage · 2 h · Pro · limited until 11-05" {
			t.Errorf("pill %q", got)
		}
		d.Models = ModelRows(LimitState{})
		d.Hours = 1.5
		if got := HeaderPill(d); got != "Cursor usage · 1.5 h · Pro · ok" {
			t.Errorf("pill %q", got)
		}
		d.Models = ModelRows(LimitState{"grok-4.7-high": {"status": "limited"}})
		if got := PlanLine(d); got != "Pro · limited until unknown" {
			t.Errorf("no reset: %q", got)
		}
	})
	t.Run("slugs", func(t *testing.T) {
		if got := CursorModelSlugs(); !reflect.DeepEqual(got, []string{"composer-2.5", "grok-4.7-high"}) {
			t.Errorf("slugs %v", got)
		}
	})
}

type tickRig struct {
	sent   []string
	events []string
	pane   map[string]string
}

func (r *tickRig) deps() TickDeps {
	return TickDeps{
		RuntimeOf: func(a LiveAgent) string {
			if strings.HasPrefix(a.Name, "cursor-") {
				return "cursor"
			}
			return "claude"
		},
		ReadPane: func(n string) string { return r.pane[n] },
		OrgOf:    func(string) string { return "cursor" },
		Send: func(to, subject, body, kind, goal, task, sender, org string) error {
			r.sent = append(r.sent, strings.Join([]string{to, subject, kind, goal, task, sender, org}, "|")+"|"+body)
			return nil
		},
		Event: func(entity, id, action, detail string) error {
			r.events = append(r.events, entity+"|"+id+"|"+action+"|"+detail)
			return nil
		},
	}
}

func TestCursorTickRecord(t *testing.T) {
	setup(t)
	db, _ := openDB(t, false)
	if _, err := db.Exec(`INSERT INTO agents(name,role,goal_id,task_id,status,model,spawn_args,org) VALUES
	 ('cursor-coder-t-0878','coder','G-027','T-0878','live','grok-4.7-high','{"runtime":"cursor"}','cursor'),
	 ('claude-coder-t-1','coder','G-027','T-1','live','claude-sonnet-5-5',NULL,'claude')`); err != nil {
		t.Fatal(err)
	}
	rig := &tickRig{pane: map[string]string{"cursor-coder-t-0878": "working normally\n"}}
	// test_ok_until_limit_error: no error, no config row
	if err := TickRecord(db, rig.deps()); err != nil {
		t.Fatal(err)
	}
	if st, _ := LoadState(db); len(st) != 0 {
		t.Fatalf("state written without a limit: %v", st)
	}
	// test_limit_recorded_and_director_alerted
	rig.pane["cursor-coder-t-0878"] = limitText
	rig.pane["claude-coder-t-1"] = limitText // a Claude agent is never scanned
	if err := TickRecord(db, rig.deps()); err != nil {
		t.Fatal(err)
	}
	st, _ := LoadState(db)
	g := st["grok-4.7-high"]
	if g["status"] != "limited" || g["reset"] != "2026-11-05" || g["switch_target"] != "composer-2.5" || g["agent"] != "cursor-coder-t-0878" {
		t.Fatalf("state %v", st)
	}
	if st["composer-2.5"]["status"] != "ok" {
		t.Fatalf("other slug: %v", st)
	}
	if len(rig.sent) != 1 || !strings.HasPrefix(rig.sent[0], "director|Cursor limit: grok-4.7-high|alert|G-027|T-0878|tick|cursor|cursor-coder-t-0878 hit the Cursor usage limit for Opus; limited until 2026-11-05; switch target composer-2.5.") {
		t.Fatalf("alert: %q", rig.sent)
	}
	if len(rig.events) != 1 || rig.events[0] != `agent|cursor-coder-t-0878|cursor-limit|{"model": "grok-4.7-high", "reset": "2026-11-05", "switch_target": "composer-2.5"}` {
		t.Fatalf("event: %q", rig.events)
	}
	// same error again: throttled, no second alert
	if err := TickRecord(db, rig.deps()); err != nil {
		t.Fatal(err)
	}
	if len(rig.sent) != 1 {
		t.Fatalf("alerted twice: %q", rig.sent)
	}
	// test_ok_after_limit_clears
	rig.pane["cursor-coder-t-0878"] = "working normally\n"
	if err := TickRecord(db, rig.deps()); err != nil {
		t.Fatal(err)
	}
	st, _ = LoadState(db)
	if st["grok-4.7-high"]["status"] != "ok" || st["composer-2.5"]["status"] != "ok" {
		t.Fatalf("not cleared: %v", st)
	}
	// a state value that is not an object reads as empty
	db.Exec("UPDATE config SET value='[1]' WHERE key=?", ConfigKey)
	if st, _ := LoadState(db); len(st) != 0 {
		t.Fatalf("array state: %v", st)
	}
}

// TestCursorStateInterop preserves the shared config-row contract captured from
// web.cursor_limits at 399970e6. Neither direction needs a Python runtime.
func TestCursorStateInterop(t *testing.T) {
	setup(t)
	db, path := openDB(t, false)
	want := LimitState{
		"grok-4.7-high": {"status": "limited", "reset": "2026-11-05", "switch_target": nil, "agent": "é-agent"},
		"composer-2.5":  {"status": "ok"},
	}
	if err := SaveState(db, want); err != nil {
		t.Fatal(err)
	}
	raw := readRow(t, path)
	const saved = `{"composer-2.5": {"status": "ok"}, "grok-4.7-high": {"agent": "\u00e9-agent", "reset": "2026-11-05", "status": "limited", "switch_target": null}}`
	if raw != saved {
		t.Errorf("saved row = %q; want %q", raw, saved)
	}
	var got LimitState
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("decoded row = %v; want %v", got, want)
	}
	// Insert the historical writer's exact JSON directly, independently of SaveState.
	const historical = `{"composer-2.5": {"reset": "2026-12-01", "status": "limited", "switch_target": null}}`
	if _, err := db.Exec("UPDATE config SET value=? WHERE key=?", historical, ConfigKey); err != nil {
		t.Fatal(err)
	}
	st, err := LoadState(db)
	if err != nil {
		t.Fatal(err)
	}
	expected := LimitState{"composer-2.5": {"status": "limited", "reset": "2026-12-01", "switch_target": nil}}
	if !reflect.DeepEqual(st, expected) {
		t.Errorf("loaded row = %v; want %v", st, expected)
	}
}

func readRow(t *testing.T, path string) string {
	t.Helper()
	db, _ := openDBAt(t, path)
	var v string
	if err := db.QueryRow("SELECT value FROM config WHERE key=?", ConfigKey).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// Reference values below were captured from CPython 3.13.0 and the legacy
// modules at 399970e6 while the original Cursor interop tests passed.
func TestCursorModelSlugsMatchPython(t *testing.T) {
	want := []string{"composer-2.5", "grok-4.7-high"}
	if got := CursorModelSlugs(); !reflect.DeepEqual(got, want) {
		t.Errorf("slugs = %v; want %v", got, want)
	}
}

// Preserve every compensated-sum prefix and JSON escaping (including DEL).
func TestPySumAndDumpsMatchPython(t *testing.T) {
	xs := []float64{0.1, 0.2, 0.3, 1e-9, 0.7, 0.000123, 5.5, 0.125, 0.01, 0.0123}
	want := []float64{0.1, 0.30000000000000004, 0.6, 0.6000000010000001, 1.300000001, 1.300123001, 6.800123001, 6.925123001, 6.935123001, 6.947423001}
	for n := range xs {
		if got := pySum(xs[:n+1]...); got != want[n] {
			t.Errorf("prefix %d = %.17g; want %.17g", n+1, got, want[n])
		}
	}
	const encoded = `{"a": null, "b": "a\u007fb\u00e9\ud83d\ude00\u0001\""}`
	if got := pyDumps(map[string]any{"b": "a\x7fbé\U0001f600\x01\"", "a": nil}, true); got != encoded {
		t.Errorf("JSON = %s; want %s", got, encoded)
	}
}

// TestParseLimitErrorUnicodeSpace: Python's \s and \d are Unicode-aware; expected values are what
// web.cursor_limits.parse_limit_error returns for the same text.
func TestParseLimitErrorUnicodeSpace(t *testing.T) {
	cases := []struct {
		text string
		want LimitError
	}{
		{"usage limit for\u00a0grok-4.7-high. resets\u00a0on\u00a02026-12-01", LimitError{Model: "grok-4", Reset: "2026-12-01"}},
		{"usage limit for\vcomposer-2.5.\nresets Jan\u30002,\u00a02027", LimitError{Model: "composer-2", Reset: "2027-01-02"}},
		{"usage limit for x. resets 2026-\u0661\u0662-01 otherModelsLimitSwitchTarget\v:\u00a0composer-2.5\u00a0,",
			LimitError{Model: "x", Reset: "2026-\u0661\u0662-01", SwitchTarget: "composer-2.5"}},
	}
	for _, c := range cases {
		got, ok := ParseLimitError(c.text)
		if !ok || got != c.want {
			t.Errorf("ParseLimitError(%q) = %+v, %v; want %+v", c.text, got, ok, c.want)
		}
	}
	if got := pyStrip("\x1c\u00a0x\v\u2028"); got != "x" {
		t.Errorf("pyStrip = %q", got)
	}
}

// FuzzParseLimitError checks only that no input panics or hangs and that a hit needs the "usage limit" text.
func FuzzParseLimitError(f *testing.F) {
	for _, s := range []string{"", limitText, "usage limit for\u00a0x. resets\u00a0on\u00a02026-12-01", "usage limit for\v"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if _, ok := ParseLimitError(s); ok && !strings.Contains(strings.ToLower(s), "usage limit") {
			t.Fatalf("hit without usage limit text: %q", s)
		}
	})
}

// CPython 3.13 strptime reference: Unicode year and second day digits are
// accepted selectively; rejected date strings and prefix matches are retained.
func TestParseLimitErrorMonthNameUnicodeDigits(t *testing.T) {
	cases := []struct{ reset, want string }{
		{"Jan 2 ٢٠٢٧", "2027-01-02"},
		{"January 1٢ ２０２６", "2026-01-12"},
		{"Jan 2٠, 2027", "2027-01-20"},
		{"Jan ２ 2027", "Jan ２ 2027"},
		{"Jan ١٢ 2027", "Jan ١٢ 2027"},
		{"Jan 2 2027٠", "2027-01-02"},
		{"Jan 2 20٢", ""},
		{"Feb 1٩ 𝟐2027", "2202-02-19"},
		{"Mar 30 2027", "2027-03-30"},
		{"Mar 3١ 2027", "Mar 3١ 2027"},
	}
	for _, c := range cases {
		t.Run(c.reset, func(t *testing.T) {
			got, ok := ParseLimitError("usage limit for x. resets " + c.reset)
			if !ok || got.Reset != c.want {
				t.Errorf("reset = %q, matched=%v; want %q", got.Reset, ok, c.want)
			}
		})
	}
}
