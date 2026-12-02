package guard

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Replacement for the remaining Python PushModeTests: real Git ranges through
// the command entrypoint, with explicit locations and non-disclosure assertions.
func TestNativePushCommandContracts(t *testing.T) {
	term := "zebra" + "corp"
	ip := strings.Join([]string{"10", "7", "7", "7"}, ".")
	host := strings.Join([]string{"box", "tail1234", "ts", "net"}, ".")
	token := "sk" + "-ant-" + "api03-" + "A1b2C3d4E5F6g7H8i9J0"
	for _, scenario := range []string{"clean", "message", "author", "committer", "line", "intermediate", "path", "ip allowlist", "legacy allowlist", "token allowlist", "owner allowlist", "message allowlist", "bad revision", "option revision", "merge base", "merge branch", "merge addition", "merge message", "api"} {
		t.Run(scenario, func(t *testing.T) {
			ptHermeticGit(t)
			dir := t.TempDir()
			g := func(args ...string) string { return strings.TrimSpace(runGit(t, dir, args...)) }
			write := func(name, body string) { putFile(t, filepath.Join(dir, name), []byte(body)) }
			commit := func(msg string) string { g("add", "-A"); g("commit", "-q", "-m", msg); return g("rev-parse", "HEAD") }
			g("init", "-q", "-b", "main")
			write("README.md", "base\n")
			base := commit("base")
			terms, allow := filepath.Join(t.TempDir(), "terms"), filepath.Join(t.TempDir(), "allow")
			putFile(t, terms, []byte(term+"\n"))
			putFile(t, allow, nil)
			t.Setenv(termsVar, terms)
			path, body, message := "a.txt", "fine\nversion 1.2.3 T-0527\n", "change"
			code, want, absent := 1, "", ""
			switch scenario {
			case "clean":
				code = 0
			case "message":
				message = "about " + ip
				want = ":message "
			case "author":
				t.Setenv("GIT_AUTHOR_EMAIL", "alice"+"@"+"corp.test")
				want = ":author "
			case "committer":
				t.Setenv("GIT_COMMITTER_NAME", term)
				want = ":committer "
			case "line":
				path = "docs/a.md"
				body = "ok\nssh " + host + "\n"
				want = "private-host docs/a.md:2 "
			case "intermediate", "api":
				body = "ip " + ip + "\n"
				want = "rfc1918 a.txt:1 "
			case "path":
				path = "notes-" + term + ".txt"
				want = ":path "
			case "ip allowlist", "legacy allowlist":
				path = "fixtures/ip.txt"
				body = "lan " + ip + "\n"
				want = "ipv4 fixtures/ip.txt:1 "
				absent = "rfc1918 "
				entry := "fixtures/ip.txt:rfc1918:lan 10  # synthetic fixture\n"
				if scenario == "legacy allowlist" {
					entry = "fixtures/ip.txt:lan 10  # synthetic fixture\n"
				}
				putFile(t, allow, []byte(entry))
			case "token allowlist":
				path = "fixtures/f.txt"
				body = "token " + token + "\n"
				code = 0
			case "owner allowlist":
				path = "fixtures/f.txt"
				body = term + "\n"
				want = "owner-term fixtures/f.txt:1 "
				putFile(t, allow, []byte("fixtures/f.txt:email:.*  # synthetic\n"))
			case "message allowlist":
				message = "about " + ip
				want = ":message "
				putFile(t, allow, []byte("a.txt:rfc1918:.*  # synthetic\n"))
			case "bad revision":
				base = "no-such-revision"
				code = 2
			case "option revision":
				base = "--output=x"
				code = 2
			}
			if strings.HasPrefix(scenario, "merge ") {
				g("checkout", "-q", "-b", "feature")
				feature := "fine\n"
				if scenario == "merge branch" {
					feature = "ip " + ip + "\n"
				}
				write("feature.txt", feature)
				commit("feature")
				g("checkout", "-q", "main")
				write("base-only.txt", "ip "+ip+"\n")
				shared := "one\ntwo\nthree\nfour\nfive\nsix\nseven\n"
				write("shared.txt", shared)
				base = commit("main moves")
				g("checkout", "-q", "feature")
				g("merge", "-q", "--no-commit", "--no-ff", "main")
				message = "Merge main"
				absent = "base-only.txt"
				switch scenario {
				case "merge base":
					code = 0
				case "merge branch":
					want = "rfc1918 feature.txt:1 "
				case "merge addition":
					write("shared.txt", shared+"ip "+ip+"\n")
					want = "rfc1918 shared.txt:8 "
				case "merge message":
					message += " " + term
					want = ":message "
				}
				commit(message)
			} else {
				write(path, body)
				commit(message)
			}
			ptHermeticGit(t)
			if scenario == "intermediate" {
				write(path, "clean\n")
				commit("remove")
			}
			scan := func() (int, string, string) {
				var out, stderr strings.Builder
				c := CIPublicTextGuardMain([]string{"push", "--repo", dir, "--allowlist", allow, base, "HEAD"}, strings.NewReader(""), &out, &stderr)
				return c, out.String(), stderr.String()
			}
			if scenario == "token allowlist" {
				if c, _, _ := scan(); c != 1 {
					t.Fatalf("token was not blocked before allowlisting: %d", c)
				}
				putFile(t, allow, []byte("fixtures/f.txt:anthropic-key:sk-ant-  # synthetic\n"))
			}
			got, out, stderr := scan()
			if got != code || (want != "" && !strings.Contains(out, want)) || (absent != "" && strings.Contains(out, absent)) {
				t.Fatalf("code=%d want=%d stdout=%q stderr=%q", got, code, out, stderr)
			}
			if code == 0 && out != "0 hits\n" {
				t.Fatalf("unexpected clean output: %q", out)
			}
			for _, secret := range []string{term, ip, host, "tail1234", token, "alice" + "@" + "corp.test"} {
				if strings.Contains(out+stderr, secret) {
					t.Fatal("private value leaked")
				}
			}
			if scenario == "merge addition" && !strings.HasSuffix(out, "2 hits\n") {
				t.Fatalf("expected both IP patterns: %q", out)
			}
			if scenario == "api" {
				al, err := ciLoadAllowlist(allow, io.Discard)
				if err != nil {
					t.Fatal(err)
				}
				hits, err := ciCheckPush(dir, base, "HEAD", newCIScanner([]string{term}, true), al)
				if err != nil {
					t.Fatal(err)
				}
				var ids []string
				for _, hit := range hits {
					ids = append(ids, hit.id)
				}
				if fmt.Sprint(ids) != "[rfc1918 ipv4]" {
					t.Fatalf("unexpected API hits: %v", hits)
				}
			}
		})
	}
}

func TestNativeTextDottedRuns(t *testing.T) {
	sc := newCIScanner(nil, true)
	for _, run := range []string{"x.", "1.", "a.b.c."} {
		start := time.Now()
		ciCheckText(strings.Repeat(run, 200000/len(run)), sc)
		// Race instrumentation is much slower for the regex engine; retain a
		// bounded scan without enforcing an uninstrumented timing under -race.
		if time.Since(start) > 15*time.Second {
			t.Fatalf("200 KB %q scan exceeded fifteen seconds", run)
		}
	}
	hits := ciCheckText("ip "+strings.Join([]string{"010", "1", "1", "1"}, "."), sc)
	if len(hits) != 1 || hits[0].id != "ipv4" {
		t.Fatalf("zero-padded address: %v", hits)
	}
}
