package hm

import "testing"

func TestPlainApproval(t *testing.T) {
	for _, c := range []struct {
		text string
		ok   bool
	}{
		{"yes", true}, {"ok", true}, {"OK.", true}, {"approve", true}, {"go ahead", true}, {"do it", true},
		{"approve 12", true}, {"approve #12 and #13", true}, {"yes to all", true}, {"approve all", true},
		{"yes, approve 12", true}, {"I read it, approve 12", true}, {"ok so: yes to all", true}, {"allow and run", true}, {"proceed", true}, {"yes, run it", true}, {"allow 12", true},
		{"no", false}, {"don't do it", false}, {"do it?", false}, {"approve it if CI passes", false},
		{"if it passes, approve 12", false}, {"maybe yes", false}, {"yes, but later", false},
		{"not now, approve 12 later", false}, {"wait, do it", false}, {"change X first", false}, {"don't allow it", false}, {"allow and run if green", false},
	} {
		if _, got := plainApproval(c.text); got != c.ok {
			t.Errorf("%q: plain approval %v, want %v", c.text, got, c.ok)
		}
	}
}

func TestParseAction(t *testing.T) {
	args, err := ParseAction("hivemill project gate www --gate 'make test'")
	if err != nil || len(args) != 5 || args[4] != "make test" {
		t.Fatalf("%q %v", args, err)
	}
	if got := ActionText(args); got != "hivemill project gate www --gate 'make test'" {
		t.Fatalf("ActionText %q", got)
	}
	if got := ActionArgs(Ask{Action: EncodeAction(args)}); len(got) != 5 {
		t.Fatalf("round trip %q", got)
	}
	for _, bad := range []string{"", "hivemill", "merge T-1 --owner-words=yes", "merge T-1 --reason x", "'open"} {
		if _, err := ParseAction(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
