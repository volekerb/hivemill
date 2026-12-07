package hm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// redactFake is a localCIFake with an owner-terms file, so the real public-text guard runs over the tail.
func redactFake(t *testing.T) *localCIFake {
	t.Helper()
	f := newLocalCIFake(t, "none", "make test")
	terms := filepath.Join(t.TempDir(), "terms")
	if err := os.WriteFile(terms, []byte("zz-flagged-term\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.factoryCfg(t, "scrub_terms_file", terms)
	return f
}

const leftOut = "Log tail left out: the public-text guard did not pass it."

func TestPostLocalCIRedactsFlaggedLine(t *testing.T) {
	f := redactFake(t)
	f.run.LocalCI = &LocalCI{Head: headA, RC: 1, Tail: "zz-first-line\nfixture has zz-flagged-term in it\nFAIL zz-last-line"}
	f.r.postLocalCI(f.run)
	if len(f.comments) != 1 {
		t.Fatalf("comments %q", f.comments)
	}
	c := f.comments[0]
	for _, want := range []string{"exit 1 on head", "    zz-first-line\n", "    " + withheldLine + "\n", "    FAIL zz-last-line"} {
		if !strings.Contains(c, want) {
			t.Errorf("comment lacks %q: %q", want, c)
		}
	}
	for _, bad := range []string{"zz-flagged-term", leftOut} {
		if strings.Contains(c, bad) {
			t.Errorf("comment has %q: %q", bad, c)
		}
	}
}

func TestPostLocalCIRedactedStillFailsLeftOut(t *testing.T) {
	f := redactFake(t)
	var seen []string
	old := tailGuard
	t.Cleanup(func() { tailGuard = old })
	// a guard that refuses one line alone and every multi-line text, as a rule that spans lines would
	tailGuard = func(_ *Runner, _ []string, text string) (int, string) {
		seen = append(seen, text)
		if strings.Contains(text, "\n") || strings.Contains(text, "zz-bad") {
			return 1, "owner-term line 1 zz-***\n1 hits\n"
		}
		return 0, "0 hits\n"
	}
	f.run.LocalCI = &LocalCI{Head: headA, RC: 1, Tail: "zz-ok-line\nzz-bad-line"}
	f.r.postLocalCI(f.run)
	if len(f.comments) != 1 || !strings.Contains(f.comments[0], leftOut) || strings.Contains(f.comments[0], "zz-ok-line") {
		t.Fatalf("comments %q", f.comments)
	}
	if last := seen[len(seen)-1]; last != "zz-ok-line\n"+withheldLine {
		t.Errorf("the redacted tail was not checked as a whole: %q", seen)
	}
}

func TestPostLocalCIRedactPrivateAndNoGuardLeftOut(t *testing.T) {
	f := redactFake(t)
	f.run.LocalCI = &LocalCI{Head: headA, RC: 1, Tail: "zz-private-line\nzz-flagged-term", Private: true}
	f.r.postLocalCI(f.run)
	if len(f.comments) != 1 || !strings.Contains(f.comments[0], leftOut) || strings.Contains(f.comments[0], "zz-private-line") {
		t.Fatalf("private tail: %q", f.comments)
	}
	// without owner terms the guard cannot run: no line goes on the PR
	f.factoryCfg(t, "scrub_terms_file", "")
	t.Setenv("SCRUB_TERMS_FILE", "")
	f.run.LocalCI = &LocalCI{Head: headC, RC: 2, Tail: "zz-unchecked-line\nzz-flagged-term"}
	f.r.postLocalCI(f.run)
	if len(f.comments) != 2 || !strings.Contains(f.comments[1], leftOut) || strings.Contains(f.comments[1], "zz-unchecked-line") {
		t.Fatalf("missing guard: %q", f.comments)
	}
}

func TestPostLocalCIRedactBounded(t *testing.T) {
	f := redactFake(t)
	calls := 0
	old := tailGuard
	t.Cleanup(func() { tailGuard = old })
	tailGuard = func(r *Runner, args []string, text string) (int, string) {
		calls++
		return old(r, args, text)
	}
	lines := make([]string, localCITailLines+5)
	for i := range lines {
		lines[i] = "zz-flagged-term"
	}
	f.run.LocalCI = &LocalCI{Head: headA, RC: 1, Tail: strings.Join(lines, "\n")}
	f.r.postLocalCI(f.run)
	if calls != 1 || len(f.comments) != 1 || !strings.Contains(f.comments[0], leftOut) {
		t.Errorf("a tail past %d lines is not checked line by line: %d calls, %q", localCITailLines, calls, f.comments)
	}
}

func TestPostLocalCIRedactPrivateKeyLeftOut(t *testing.T) {
	f := redactFake(t)
	f.run.LocalCI = &LocalCI{Head: headA, RC: 1, Tail: "zz-before-line\n-----BEGIN EC PRIVATE " + "KEY-----\n" +
		"zzKeyBodyLineOne\nzzKeyBodyLineTwo\n-----END EC PRIVATE " + "KEY-----"}
	f.r.postLocalCI(f.run)
	if len(f.comments) != 1 || !strings.Contains(f.comments[0], leftOut) || strings.Contains(f.comments[0], "zzKeyBody") ||
		strings.Contains(f.comments[0], "zz-before-line") {
		t.Fatalf("a private key leaves the whole tail out: %q", f.comments)
	}
}

func TestPostLocalCIRedactKeyEndLeftOut(t *testing.T) {
	f := redactFake(t)
	// the BEGIN line is above the tail: only the END marker and a short key line are in it
	f.run.LocalCI = &LocalCI{Head: headA, RC: 1, Tail: "zz-flagged-term\nzzShortKeyTail==\n-----END RSA PRIVATE " + "KEY-----"}
	f.r.postLocalCI(f.run)
	if len(f.comments) != 1 || !strings.Contains(f.comments[0], leftOut) || strings.Contains(f.comments[0], "zzShortKeyTail") {
		t.Fatalf("a key's END line leaves the whole tail out: %q", f.comments)
	}
}

func TestPostLocalCIRedactGuardErrorLeftOut(t *testing.T) {
	f := redactFake(t)
	old := tailGuard
	t.Cleanup(func() { tailGuard = old })
	// the whole tail has hits, then the guard fails to run on a line: no line is posted
	tailGuard = func(_ *Runner, _ []string, text string) (int, string) {
		if strings.Contains(text, "\n") {
			return 1, "owner-term line 2 zz-***\n1 hits\n"
		}
		if strings.Contains(text, "zz-error") {
			return 2, ""
		}
		return 0, "0 hits\n"
	}
	f.run.LocalCI = &LocalCI{Head: headA, RC: 1, Tail: "zz-ok-line\nzz-error-line"}
	f.r.postLocalCI(f.run)
	if len(f.comments) != 1 || !strings.Contains(f.comments[0], leftOut) || strings.Contains(f.comments[0], "zz-ok-line") {
		t.Fatalf("a guard error leaves the whole tail out: %q", f.comments)
	}
}

func TestPostLocalCIRedactSecretHitLeftOut(t *testing.T) {
	f := redactFake(t)
	// a token rule hit: a secret may wrap onto lines the guard does not flag, so no line goes out
	f.run.LocalCI = &LocalCI{Head: headA, RC: 1, Tail: "zz-ok-line\napi_tok" + "en = zQ9x" + "W4mK7pL2vN8rT5wY1bC6dF3gH0jAs8Ek2Rt\nzz-wrap"}
	f.r.postLocalCI(f.run)
	if len(f.comments) != 1 || !strings.Contains(f.comments[0], leftOut) || strings.Contains(f.comments[0], "zz-ok-line") {
		t.Fatalf("a secret hit leaves the whole tail out: %q", f.comments)
	}
}
