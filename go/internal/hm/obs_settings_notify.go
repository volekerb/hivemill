package hm

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// /settings/notifications: how owner alerts reach the owner (alert_cmd and the ntfy topic, set or not set only: the
// command and the topic are private), which events alert, the dedupe intervals (editable, through Store.SetCfg), the
// morning digest's time, and the integrations (GitHub read-only; Slack and Linear later).

// notifyMax is the largest interval the page accepts: one day, in the key's unit. Raising an interval means fewer
// alerts, so the page only lowers one (notifyCheck); raising it, or going past a day, is the owner's decision in the
// boss chat.
func notifyMax(unit string) int {
	switch unit {
	case "h":
		return 24
	case "min":
		return 1440
	}
	return 86400
}

// notifyKeys are the editable intervals, with the smallest value each accepts.
var notifyKeys = []struct {
	key, name, help, unit string
	min                   int
}{
	{"alert_every_s", "Dead-man alert, at most every", "health --alert sends at most one dead-man alert per this many seconds.", "s", 60},
	{"blocker_alert_s", "Nothing could start for", "One owner alert names the blocking tasks after this long with no task startable.", "s", 60},
	{"ask_alert_h", "Open questions older than", "Owner questions older than this go out together in one alert.", "h", 1},
	{"idle_alert_min", "Idle with an active goal for", "No dispatch for this long while a goal is active; 0 uses the hours below.", "min", 0},
	{"idle_alert_h", "Idle, in hours", "Used when the minutes above are 0.", "h", 1},
	{"ci_timeout_s", "CI checks still pending after", "One owner alert per run; the run stays.", "s", 60},
}

// notifyEvents are the owner alert kinds the runner sends (alert.go and its callers).
var notifyEvents = [][2]string{
	{"hivemill runner is down", "the dead-man check: the last good pass is too old (health --alert, every 5 minutes)"},
	{"hivemill-idle", "no dispatch while a goal is active"},
	{"hivemill-asks", "owner questions waiting longer than the interval"},
	{"hivemill-blocked", "no task can start: the blocking tasks are named"},
	{"hivemill-held / hivemill-t3-held", "a run is held for the owner, or on a T3 hard limit"},
	{"hivemill-gate-timeout", "a run is held after its gate timed out"},
	{"hivemill-ci", "a PR's checks fail or stay pending"},
	{"red-main / main-ci", "main turned red, or main CI could not run"},
	{"hivemill-planner", "the planner is stuck or stopped"},
	{"hivemill stable passes fail", "a stable-channel project's passes fail in a row"},
	{"hivemill-standby", "the standby check of the backups failed"},
	{"hivemill-digest", "the morning digest"},
	{"hivemill-*-answer", "the boss or planner answered a question for you"},
}

type notifyRow struct {
	Key, Name, Help, Unit, Value, Source, Err string
}

type notifyRepo struct{ Project, Repo string }

type notifyPage struct {
	AlertCmd, Ntfy     bool
	AlertSource        string
	NtfyChanged        string
	Delivery           string
	Events             [][2]string
	Rows               []notifyRow
	Digest, DigestFrom string
	Repos              []notifyRepo
}

var digestCalRe = regexp.MustCompile(`OnCalendar=\S*\s(\d{1,2}):(\d{2})`)
var digestPlistRe = regexp.MustCompile(`(?s)<key>Hour</key>\s*<integer>(\d{1,2})</integer>\s*<key>Minute</key>\s*<integer>(\d{1,2})</integer>`)

// digestTime is the morning digest's time from the installed timer (systemd) or agent (launchd), else the template's.
// Only the hour and minute are taken from the file.
func digestTime(userHome string) (string, string) {
	for _, c := range []struct {
		path string
		re   *regexp.Regexp
	}{
		{filepath.Join(userHome, ".config", "systemd", "user", "hivemill-digest.timer"), digestCalRe},
		{filepath.Join(userHome, "Library", "LaunchAgents", "hivemill.digest.plist"), digestPlistRe},
	} {
		if b, err := os.ReadFile(c.path); err == nil {
			if m := c.re.FindSubmatch(b); m != nil {
				h, _ := strconv.Atoi(string(m[1]))
				mi, _ := strconv.Atoi(string(m[2]))
				return fmt.Sprintf("%02d:%02d", h, mi), "installed timer"
			}
		}
	}
	if b, err := Asset("hivemill.digest.plist.in"); err == nil {
		if m := digestPlistRe.FindSubmatch(b); m != nil {
			h, _ := strconv.Atoi(string(m[1]))
			mi, _ := strconv.Atoi(string(m[2]))
			return fmt.Sprintf("%02d:%02d", h, mi), "default"
		}
	}
	return "not installed", "default"
}

func (s *obsServer) notifyPage(entered, errs map[string]string) *notifyPage {
	n := &notifyPage{Events: notifyEvents, AlertSource: s.settingsSource("alert_cmd")}
	n.AlertCmd = strings.TrimSpace(s.r.Store.Cfg("alert_cmd")) != ""
	n.Ntfy, n.NtfyChanged = fileState(filepath.Join(s.r.Env.UserHome, ".config", "factory", "ntfy-topic"))
	switch {
	case n.AlertCmd:
		n.Delivery = "Every alert is written to logs/alerts.log, then alert_cmd runs with the title and text."
	case GOOS == "darwin":
		n.Delivery = "Every alert is written to logs/alerts.log and shown as a notification on this Mac. Set alert_cmd in the boss chat to send it elsewhere."
	default:
		n.Delivery = "Every alert is only written to logs/alerts.log. Set alert_cmd in the boss chat to have it sent to you."
	}
	for _, d := range notifyKeys {
		help := fmt.Sprintf("%s Whole numbers from %d to %d; only lowers here, raise it in the boss chat.", d.help, max(d.min, 1), notifyMax(d.unit))
		if d.key == "idle_alert_min" {
			help = fmt.Sprintf("%s Whole numbers from 1 to %d; only lowers here. Switching to the hours (0) or raising it is done in the boss chat.", d.help, notifyMax(d.unit))
		}
		r := notifyRow{Key: d.key, Name: d.name, Help: help, Unit: d.unit, Value: strings.TrimSpace(s.r.Store.Cfg(d.key)),
			Source: s.settingsSource(d.key), Err: errs[d.key]}
		if v, ok := entered[d.key]; ok {
			r.Value = v
		}
		n.Rows = append(n.Rows, r)
	}
	n.Digest, n.DigestFrom = digestTime(s.r.Env.UserHome)
	if sq, ok := s.r.Store.(*SQLite); ok {
		if ps, err := sq.Projects(); err == nil {
			for _, p := range ps {
				n.Repos = append(n.Repos, notifyRepo{Project: p.ID, Repo: or(p.GHRepo, "not set")})
			}
		}
	}
	sort.Slice(n.Repos, func(i, j int) bool { return n.Repos[i].Project < n.Repos[j].Project })
	return n
}

// postNotify saves the changed intervals, all or nothing, through Store.SetCfg.
func (s *obsServer) postNotify(w http.ResponseWriter, req *http.Request, sess string) {
	allowed := map[string]int{}
	for _, d := range notifyKeys {
		allowed[d.key] = d.min
	}
	for k := range req.PostForm {
		if k == "csrf" {
			continue
		}
		if _, ok := allowed[k]; !ok {
			msg := k + " is not editable here"
			if consoleReserved(k) {
				msg = k + " is owner-reserved: change it in the boss chat"
			}
			http.Error(w, msg, http.StatusForbidden)
			return
		}
	}
	type change struct{ key, old, val string }
	var changes []change
	entered, errs := map[string]string{}, map[string]string{}
	for _, d := range notifyKeys {
		if _, sent := req.PostForm[d.key]; !sent {
			continue
		}
		v := strings.TrimSpace(req.PostForm.Get(d.key))
		old := strings.TrimSpace(s.r.Store.Cfg(d.key))
		if v == old {
			continue
		}
		entered[d.key] = v
		if msg := notifyCheck(s.r.Store, d.key, d.unit, d.min, old, v); msg != "" {
			errs[d.key] = msg
			continue
		}
		changes = append(changes, change{d.key, old, v})
	}
	saved := 0
	if len(errs) == 0 {
		for _, c := range changes {
			if err := s.r.Store.SetCfg(c.key, c.val); err != nil {
				errs[c.key] = err.Error()
				break
			}
			s.consoleAudit(req, c.key, c.old, c.val)
			saved++
		}
	}
	if len(errs) > 0 {
		x := &settingsExt{Notify: s.notifyPage(entered, errs), Err: "Nothing was saved."}
		if saved > 0 {
			x.Err = fmt.Sprintf("Saved %d, then stopped at an error.", saved)
		}
		s.settingsRender(w, req, sess, "notifications", "Settings: notifications", x, http.StatusUnprocessableEntity)
		return
	}
	settingsDone(w, req, "/settings/notifications", "notify-saved."+strconv.Itoa(saved))
}

// notifyCheck refuses an interval outside min..notifyMax, or above its current value: a longer interval silences
// alerts. idle_alert_min 0 means "use idle_alert_h", so it compares as idle_alert_h hours and is never offered here.
func notifyCheck(st Store, key, unit string, min int, old, v string) string {
	n, err := strconv.Atoi(v)
	if key == "idle_alert_min" {
		min = 1
	}
	if err != nil || n < min || n > notifyMax(unit) {
		return fmt.Sprintf("enter a whole number from %d to %d", min, notifyMax(unit))
	}
	o, err := strconv.Atoi(old)
	if err != nil {
		return "the current interval could not be verified; change it in the boss chat"
	}
	if key == "idle_alert_min" && o == 0 {
		o = cfgInt(st, "idle_alert_h") * 60 // the hours are in force: compare in minutes
	}
	if n > o {
		return fmt.Sprintf("an interval only shortens here: at most %d; lengthen it in the boss chat", o)
	}
	return ""
}
