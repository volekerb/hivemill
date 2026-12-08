package guard

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

// The guard export (T-0767): the hivemill daemon writes one plain JSON file every minute with the guard-relevant rows of the
// factory DB, so the binary decides own_goal, git_push_pin, test_sandbox, public_text_repos / frozen_repos,
// scrub_terms_file and factory_remote_url (T-1200) itself; the Python hook is never run. Go opens no sqlite (stdlib only).
//
//	<FACTORY_HOME>/run/guard-export.json   mode 0600, written atomically
//	{"version":1, "generated_at":"<RFC 3339>", "config":{"public_text_repos":..,"frozen_repos":..,
//	 "scrub_terms_file":..,"test_sandbox":..,"factory_remote_url":..}, "agent_goals":{"<agent>":"<goal id>"}, "task_worktrees":{"T-0001":"<path>"}}
//
// It lives in run/ (git-ignored), not state/: state/ is committed and pushed, and a timestamp that changes every minute
// would add a commit per minute.
//
// Where the DB file does not exist the hook's "no DB" branch is taken without the export (as before). Where the DB
// exists, a decision that needs these values fails closed (exit 2) when the file is missing, unreadable, unparsable,
// of an unknown version, or older than GuardExportMaxAge.

// GuardExportMaxAge is how old generated_at may be. The runner daemon (`hivemill daemon`) rewrites the file every
// minute, and pushes it to a clone machine while a clone run is active there; fifteen minutes tolerates a slow or
// restarting daemon and still fails closed when the daemon is dead (a coder cannot push, a worker cannot read its goal,
// until the daemon rewrites it or the runner operator runs `hivemill guard export` to write the runner's copy now; a
// worker asks its planner or owner).
const GuardExportMaxAge = 15 * time.Minute

// guardExportVersion is the only layout this reader understands.
const guardExportVersion = 1

// guardNow is the clock of the staleness check (tests replace it).
var guardNow = time.Now

type guardExport struct {
	LeadGoals   map[string][]string `json:"lead_goals"`
	Version     int                 `json:"version"`
	GeneratedAt string              `json:"generated_at"`
	Config      map[string]string   `json:"config"`
	AgentGoals  map[string]string   `json:"agent_goals"`
	Worktrees   map[string]string   `json:"task_worktrees"`
	at          time.Time           // generated_at, parsed once by parseExport
}

// cachedExport is the parsed export of the last read, keyed on the path and the sha256 of the bytes read (T-2330):
// every load reads the file again, a changed file is parsed again, and a read that fails never falls back to a
// cached result. The age check runs on every load, so a cached export still goes stale. cachedExportMu guards it.
var cachedExportMu sync.Mutex

var cachedExport struct {
	path string
	sum  [sha256.Size]byte
	done bool
	exp  *guardExport
	err  error
}

// guardExportPath is <FACTORY_HOME>/run/guard-export.json; FACTORY_HOME defaults to the live home, as for the DB.
func guardExportPath() string {
	home := os.Getenv("FACTORY_HOME")
	if home == "" {
		home = mustHost().liveHome
	}
	return pyJoin(pyJoin(home, "run"), "guard-export.json")
}

// exportFail is the fail-closed error (a Delegate with Closed set): the binary exits 2, never an allow.
func exportFail(why string) error {
	return &Delegate{Why: why, Closed: true}
}

// loadExport reads the export on every call and parses it again when its content changed (see cachedExport).
func loadExport() (*guardExport, error) {
	p := guardExportPath()
	raw, err := readExportBytes(p)
	if err != nil {
		cachedExportMu.Lock()
		cachedExport.done = false // fail closed: an unreadable file never reuses an earlier verdict
		cachedExportMu.Unlock()
		return nil, err
	}
	sum := sha256.Sum256(raw)
	cachedExportMu.Lock()
	defer cachedExportMu.Unlock()
	if !cachedExport.done || cachedExport.path != p || cachedExport.sum != sum {
		cachedExport.exp, cachedExport.err = parseExport(p, raw)
		cachedExport.path, cachedExport.sum, cachedExport.done = p, sum, true
	}
	if cachedExport.err != nil {
		return nil, cachedExport.err
	}
	if err := checkExportAge(p, cachedExport.exp); err != nil {
		return nil, err
	}
	return cachedExport.exp, nil
}

// readExport reads, parses and age-checks the export at path, with no cache.
func readExport(path string) (*guardExport, error) {
	raw, err := readExportBytes(path)
	if err != nil {
		return nil, err
	}
	e, err := parseExport(path, raw)
	if err != nil {
		return nil, err
	}
	if err := checkExportAge(path, e); err != nil {
		return nil, err
	}
	return e, nil
}

const exportFix = "the runner daemon (`hivemill daemon`) rewrites it every minute, and pushes it to a clone machine while a clone run is active there; the runner operator can run `hivemill guard export` to write the runner's copy now (a worker asks its planner or owner)"

// readExportBytes reads the export file; a missing or unreadable file is the fail-closed error.
func readExportBytes(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, exportFail("the guard export " + path + " does not exist; " + exportFix)
		}
		return nil, exportFail(fmt.Sprintf("the guard export %s cannot be read (%v); %s", path, err, exportFix))
	}
	return raw, nil
}

// parseExport validates the layout of the export bytes; the age is checked apart, on every load.
func parseExport(path string, raw []byte) (*guardExport, error) {
	var e guardExport
	if err := json.Unmarshal(raw, &e); err != nil {
		return nil, exportFail(fmt.Sprintf("the guard export %s is not valid JSON (%v); %s", path, err, exportFix))
	}
	if e.Version != guardExportVersion || e.Config == nil || e.AgentGoals == nil || e.Worktrees == nil {
		return nil, exportFail("the guard export " + path + " has an unknown layout; " + exportFix)
	}
	at, err := time.Parse(time.RFC3339, e.GeneratedAt)
	if err != nil {
		return nil, exportFail("the guard export " + path + " has no valid generated_at; " + exportFix)
	}
	e.at = at
	return &e, nil
}

// checkExportAge refuses a parsed export whose generated_at is further than GuardExportMaxAge from now.
func checkExportAge(path string, e *guardExport) error {
	if age := guardNow().Sub(e.at); age > GuardExportMaxAge || age < -GuardExportMaxAge {
		return exportFail(fmt.Sprintf("the guard export %s is stale (generated_at %s, limit %s); %s",
			path, e.GeneratedAt, GuardExportMaxAge, exportFix))
	}
	return nil
}

// exportNeeded loads the export for a decision that reads the DB; (nil, nil) means "no DB file": the hook's own
// no-DB branch applies and the caller treats every value as absent.
func exportNeeded() (*guardExport, error) {
	if dbMissing() {
		return nil, nil
	}
	return loadExport()
}

// ownGoal is a port of Analyzer.own_goal: agents.goal_id of $FACTORY_AGENT, "" for none.
func ownGoal() (string, error) {
	agent := os.Getenv("FACTORY_AGENT")
	if agent == "" {
		return "", nil
	}
	e, err := exportNeeded()
	if e == nil {
		return "", err
	}
	// agent_goals is rewritten by the runner daemon (once a minute), not by session creation: an agent started since
	// the last rewrite is absent from the map for up to one minute and reads as "no goal" (own-goal decisions deny, which
	// is the safe side). A stale or missing export fails closed (exit 2, see GuardExportMaxAge).
	return e.AgentGoals[agent], nil
}

// taskWorktree is a port of Analyzer.task_worktree: realpath of tasks.worktree for the task, ok false for none.
func taskWorktree(task string) (string, bool, error) {
	e, err := exportNeeded()
	if e == nil {
		return "", false, err
	}
	w := e.Worktrees[strings.ToUpper(task)]
	if w == "" {
		return "", false, nil
	}
	return pyRealpath(w), true, nil
}

// testSandboxOn is a port of Analyzer.test_sandbox_on: config test_sandbox is 1.
func testSandboxOn() (bool, error) {
	e, err := exportNeeded()
	if e == nil {
		return false, err
	}
	return strings.TrimFunc(e.Config["test_sandbox"], pyIsSpace) == "1", nil
}

// scrubTermsFile is cfg.get("scrub_terms_file") of PublicText: "" for none.
func scrubTermsFile() (string, error) {
	e, err := exportNeeded()
	if e == nil {
		return "", err
	}
	return e.Config["scrub_terms_file"], nil
}
