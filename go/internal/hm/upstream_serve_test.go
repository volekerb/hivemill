package hm

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

const serveHome = "/srv/zz factory"

// sentUpstream is the command upstreamRun puts on the wire for args.
func sentUpstream(t *testing.T, home string, args ...string) string {
	t.Helper()
	var sent string
	r := &Runner{SSH: func(_, _ string, _ time.Duration, command string) (int, string, string) {
		sent = command
		return 0, "", ""
	}}
	if _, err := r.upstreamRun("w1", home, "", args...); err != nil {
		t.Fatal(err)
	}
	return sent
}

func TestUpstreamServeAccepts(t *testing.T) {
	hostile := "zz it's \"q\" $(id) `id`; rm -rf x && id | cat > y * ~ \\ #"
	acc := "1. works - cmd:true => exit 0\n2. docs - manual: read it"
	for name, args := range map[string][]string{
		"show":               {"task", "show", "T-0042"},
		"add":                upstreamAddArgs("G-007", "zz title", acc, "zz-box", -1),
		"add with priority":  upstreamAddArgs("G-007", "zz title", acc, "zz-box", 0),
		"add, hostile texts": upstreamAddArgs("G-007", hostile, hostile+"\n"+hostile, "zz box's", 3),
	} {
		for _, home := range []string{serveHome, "/srv/factory", "/srv/it's"} {
			got, err := UpstreamServeArgs(sentUpstream(t, home, args...), home)
			if err != nil || !slices.Equal(got, args) {
				t.Errorf("%s in %q: %q, %v", name, home, got, err)
			}
		}
	}

	// the command UpstreamAdd and UpstreamStatus really send
	r, s := testRunner(t, "")
	for k, v := range map[string]string{"upstream": "w1:" + serveHome, "upstream_goal": "G-007", "machine_name": "zz-box"} {
		if err := s.SetCfg(k, v); err != nil {
			t.Fatal(err)
		}
	}
	var verbs []string
	r.SSH = func(_, _ string, _ time.Duration, command string) (int, string, string) {
		args, err := UpstreamServeArgs(command, serveHome)
		if err != nil {
			t.Error(err)
			return 3, "", err.Error()
		}
		verbs = append(verbs, args[1])
		if args[1] == "add" {
			return 0, "T-0042 todo in G-007\n", ""
		}
		return 0, "T-0042 [todo] zz\n\nSpec:\nx\n", ""
	}
	if _, err := r.UpstreamAdd(UpstreamTask{Title: "zz", Spec: "s", Acceptance: "1. works - cmd:true => exit 0", Priority: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.UpstreamStatus("T-0042"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(verbs, []string{"add", "show"}) {
		t.Errorf("served %q", verbs)
	}
}

func TestUpstreamServeRefuses(t *testing.T) {
	show := []string{"task", "show", "T-0042"}
	good := sentUpstream(t, serveHome, show...)
	add := upstreamAddArgs("G-007", "zz", "1. a", "zz-box", 1)
	// script wraps a whole script as sshCommand does, so only the script differs from the accepted form
	script := func(tail string) string { return sshCommand(upstreamHead(serveHome) + tail) }
	with := func(i int, v string) []string {
		a := slices.Clone(add)
		a[i] = v
		return a
	}
	cases := map[string]string{
		"empty":                "",
		"blank":                " ",
		"plain command":        "id",
		"hivemill unwrapped":   "hivemill task show T-0042",
		"semicolon":            script("task show T-0042; rm -rf x"),
		"and":                  script("task show T-0042 && id"),
		"substitution":         script("task show $(id)"),
		"quoted substitution":  script(`task show "$(id)"`),
		"backticks":            script("task show `id`"),
		"newline":              script("task show T-0042\nid"),
		"pipe":                 script("task show T-0042 | sh"),
		"redirect":             script("task show T-0042 > x"),
		"input redirect":       script("task add < /etc/passwd"),
		"second hivemill call": script("task show T-0042; hivemill task show T-0042"),
		"glob":                 script("task show T-*"),
		"variable":             script("task show $T"),
		"outer semicolon":      good + "; rm -rf x",
		"outer and":            good + " && id",
		"outer substitution":   good + " $(id)",
		"outer backticks":      good + " `id`",
		"outer newline":        good + "\nid",
		"trailing newline":     good + "\n",
		"outer pipe":           good + " | sh",
		"outer redirect":       good + " > x",
		"env prefix":           "LD_PRELOAD=/tmp/x.so " + good,
		"other shell":          "bash" + strings.TrimPrefix(good, "sh"),
		"other PATH":           strings.Replace(good, "$HOME/.local/bin", "/tmp", 1),
		"quote closed early":   strings.Replace(good, "T-0042", "T-0042'; id; '", 1),
		"arg closes quote":     script("task add --title='a'; id; ''"),
		"unterminated quote":   script("task show 'T-0042"),
		"task cancel":          sentUpstream(t, serveHome, "task", "cancel", "T-0042"),
		"config":               sentUpstream(t, serveHome, "config", "upstream"),
		"upstream serve":       sentUpstream(t, serveHome, "upstream", "serve"),
		"no args":              sentUpstream(t, serveHome),
		"other home":           sentUpstream(t, "/srv/other", show...),
		"home with slash":      sentUpstream(t, serveHome+"/", show...),
		"show two":             sentUpstream(t, serveHome, "task", "show", "T-0042", "T-0043"),
		"show not an id":       sentUpstream(t, serveHome, "task", "show", "--all"),
		"bare add":             sentUpstream(t, serveHome, "task", "add"),
		"spec from a file":     sentUpstream(t, serveHome, with(4, "--spec-file=/etc/passwd")...),
		"acceptance file":      sentUpstream(t, serveHome, with(5, "--acceptance-file=/etc/passwd")...),
		"extra flag":           sentUpstream(t, serveHome, append(slices.Clone(add), "--acceptance-file=/etc/passwd")...),
		"extra flag at 8":      sentUpstream(t, serveHome, append(slices.Clone(add[:7]), "--draft")...),
		"no upstream-from":     sentUpstream(t, serveHome, with(6, "--upstream-from=")...),
		"bad goal":             sentUpstream(t, serveHome, with(2, "--goal=x")...),
		"two-line title":       sentUpstream(t, serveHome, with(3, "--title=a\nb")...),
		"negative priority":    sentUpstream(t, serveHome, with(7, "--priority=-1")...),
		"padded priority":      sentUpstream(t, serveHome, with(7, "--priority=+1")...),
		"owner words":          sentUpstream(t, serveHome, append(slices.Clone(add), "--owner-words=x")...),
	}
	for name, command := range cases {
		args, err := UpstreamServeArgs(command, serveHome)
		if !errors.Is(err, ErrRefused) || args != nil {
			t.Errorf("%s: %q was served as %q (err %v)", name, command, args, err)
		} else if strings.ContainsAny(err.Error(), "\r\n") {
			t.Errorf("%s: the refusal is not one line: %q", name, err)
		}
	}
}
