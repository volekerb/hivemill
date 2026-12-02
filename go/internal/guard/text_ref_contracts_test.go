package guard

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNativeTextAndRefContracts(t *testing.T) {
	dir := t.TempDir()
	term := "zebra" + "corp"
	host := "boxy-host-" + "7"
	terms := filepath.Join(dir, "terms")
	empty := filepath.Join(dir, "empty")
	input := filepath.Join(dir, "input")
	ip := strings.Join([]string{"10", "1", "2", "3"}, ".")
	privateHost := strings.Join([]string{"box", "tail1234", "ts", "net"}, ".")
	for name, body := range map[string]string{terms: term + "\n" + host + "\n", empty: "\n", input: "ok\nip " + ip + "\n"} {
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name       string
		args       []string
		env, input string
		code       int
		out, err   string
	}{
		{"allowed identifiers", []string{"text", "-"}, terms, "Fixes T-0515, M8698, G-021, L-048, PR #309, v1.2.3, 127.0.0.1, 192.0.2.7, /home/user/x, a@example.com\n", 0, "0 hits\n", "2 owner term(s) loaded"},
		{"masked findings", []string{"text", "-"}, terms, "host " + ip + " and " + privateHost + " and " + term + "\n", 1, "4 hits\n", "2 owner term(s) loaded"},
		{"file line", []string{"text", input}, terms, "", 1, "rfc1918 line 2 ", ""},
		{"missing input", []string{"text", filepath.Join(dir, "absent")}, terms, "", 2, "", "cannot read"},
		{"missing terms", []string{"text", "-"}, "", "hi\n", 2, "", "no owner terms loaded"},
		{"empty terms", []string{"text", "-"}, empty, "hi\n", 2, "", "no owner terms loaded"},
		{"optional terms before", []string{"--no-terms", "text", "-"}, "", "hi\n", 0, "0 hits\n", ""},
		{"optional terms after", []string{"text", "-", "--no-terms"}, "", "hi\n", 0, "0 hits\n", ""},
		{"explicit terms", []string{"--terms-file", terms, "text", "-"}, "", term, 1, "owner-term line 1 ", "2 owner term(s) loaded"},
		{"unreadable terms", []string{"--terms-file", filepath.Join(dir, "absent"), "text", "-"}, "", "hi\n", 2, "", ""},
		{"clean refs", []string{"--no-terms", "ref", "factory/t-0527", "v1.2.3"}, "", "", 0, "0 hits\n", ""},
		{"ip ref", []string{"--no-terms", "ref", "factory/" + ip}, "", "", 1, "rfc1918 ref:", ""},
		{"owner ref", []string{"ref", "factory/" + term + "-fix"}, terms, "", 1, "owner-term ref:", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv(termsVar, c.env)
			var out, stderr strings.Builder
			code := CIPublicTextGuardMain(c.args, strings.NewReader(c.input), &out, &stderr)
			if code != c.code || !strings.Contains(out.String(), c.out) || !strings.Contains(stderr.String(), c.err) {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, out.String(), stderr.String())
			}
			if code == 0 && out.String() != "0 hits\n" {
				t.Fatalf("unexpected clean output: %q", out.String())
			}
			for _, secret := range []string{term, host, ip, privateHost, "tail1234"} {
				if strings.Contains(out.String()+stderr.String(), secret) {
					t.Fatal("output exposed a private value")
				}
			}
			if c.name == "masked findings" {
				for _, id := range []string{"rfc1918 ", "ipv4 ", "private-host ", "owner-term "} {
					if !strings.Contains(out.String(), id) {
						t.Fatalf("missing finding %s", id)
					}
				}
			}
		})
	}
	t.Setenv(termsVar, terms)
	got, err := ciTermsOrFail("", nil)
	if err != nil || !reflect.DeepEqual(got, []string{host, term}) {
		t.Fatalf("environment terms: %v %v", got, err)
	}
	t.Setenv(termsVar, "")
	got, err = ciTermsOrFail("", []string{terms})
	if err != nil || !reflect.DeepEqual(got, []string{host, term}) {
		t.Fatalf("explicit terms: %v %v", got, err)
	}
	if _, err = ciTermsOrFail("", nil); err == nil {
		t.Fatal("missing terms accepted")
	}
}

func TestNativeTextLargeInput(t *testing.T) {
	// A generous ceiling accommodates race instrumentation and shared CI hosts;
	// it still catches pathological scans of a bounded 200 KB input.
	text := strings.Repeat("Fixes T-0515 in the worker guard, version 1.2.3, see PR #309 and mail a@example.com\n", 2600)[:200000]
	start := time.Now()
	if hits := ciCheckText(text, newCIScanner(nil, true)); len(hits) != 0 {
		t.Fatalf("clean input had %d findings", len(hits))
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("200 KB API scan exceeded five seconds")
	}
	t.Setenv(termsVar, "")
	var out, stderr strings.Builder
	start = time.Now()
	if code := CIPublicTextGuardMain([]string{"--no-terms", "text", "-"}, strings.NewReader(text), &out, &stderr); code != 0 || out.String() != "0 hits\n" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, out.String(), stderr.String())
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("200 KB command scan exceeded five seconds")
	}
}
