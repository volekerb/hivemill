package guard

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Keep the shared allow/block corpus independent of scanner implementation.
// Both the native API and command entry point must satisfy each recorded case.
func TestNativePublicTextCorpus(t *testing.T) {
	term, host := "zebra"+"corp", "boxy-host-"+"7"
	body := "Ab1Cd2Ef3Gh4Ij5Kl6Mn7Op8Qr9St0Uv" + strings.Repeat("WxYz", 3)
	replacements := map[string]string{
		"{DOT}": ".", "{HOME}": "/ho" + "me/", "{LAN}": "192." + "168.1.5", "{AT}": "@",
		"{GHP}": "gh" + "p_" + strings.Repeat("A", 36), "{PAT}": "github" + "_pat_" + "A1b2C3d4E5F6g7H8i9J0k1",
		"{ANT}": "sk" + "-ant-" + "api03-" + "A1b2C3d4E5F6g7H8i9J0", "{AWS}": "AK" + "IA" + "ABCDEFGHIJKLMNOP",
		"{PEM}": "-----" + "BEGIN RSA " + "PRIVATE " + "KEY-----",
		"{RWT}": "RAILWAY_" + "TOKEN=" + "A1b2C3d4E5F6g7H8i9J0", "{OAUTH}": "client_" + "secret=" + "A1b2C3d4E5F6g7H8i9J0k1",
		"{HEI}": "the to" + "ken is " + body, "{HEIBODY}": body,
		"{HEISLASH}": "Ab1Cd2Ef3Gh4Ij5Kl6Mn7/Op8Qr9St0Uv" + strings.Repeat("WxYz", 3),
		"{GSEC}":     "api_" + "token=" + "A1b2C3d4E5F6g7H8i9J0k1",
		"{TERM}":     term, "{TERM_UP}": strings.ToUpper(term), "{TERMHOST}": host,
	}
	data, err := os.ReadFile(filepath.Join(g2RepoRoot(t), "go", "internal", "guard", "testdata", "public_text_corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ ID, Expect, Pattern, Text string }
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 40 {
		t.Fatal("corpus lost cases")
	}
	terms := filepath.Join(t.TempDir(), "terms.txt")
	if err := os.WriteFile(terms, []byte(term+"\n"+host+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SCRUB_TERMS_FILE", "")
	sc := newCIScanner([]string{term, host}, true)
	allowed, blocked, ids := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, c := range cases {
		if ids[c.ID] {
			t.Fatalf("duplicate id %q", c.ID)
		}
		ids[c.ID] = true
		if c.Expect == "allow" {
			allowed[c.Pattern] = true
		} else if c.Expect == "block" {
			blocked[c.Pattern] = true
		} else {
			t.Fatalf("invalid expectation %q", c.Expect)
		}
		t.Run(c.ID, func(t *testing.T) {
			text := c.Text
			for key, value := range replacements {
				text = strings.ReplaceAll(text, key, value)
			}
			var hits []string
			for _, hit := range ciCheckText(text, sc) {
				hits = append(hits, hit.id)
			}
			var out, errs bytes.Buffer
			code := CIPublicTextGuardMain([]string{"--terms-file", terms, "text", "-"}, strings.NewReader(text+"\n"), &out, &errs)
			if c.Expect == "block" {
				if !slices.Contains(hits, c.Pattern) || code != 1 || !strings.Contains(out.String(), c.Pattern+" line 1 ") {
					t.Fatalf("API %v; command exit %d: %s %s", hits, code, &out, &errs)
				}
			} else if len(hits) != 0 || code != 0 || strings.TrimSpace(out.String()) != "0 hits" {
				t.Fatalf("allowed case: API %v; exit %d: %s %s", hits, code, &out, &errs)
			}
			for _, secret := range []string{term, strings.ToUpper(term), host} {
				if strings.Contains(out.String()+errs.String(), secret) {
					t.Fatal("owner term leaked")
				}
			}
		})
	}
	patterns := []string{"owner-term"}
	for _, rule := range append(slices.Clone(genRules), extraRule...) {
		patterns = append(patterns, rule.id)
	}

	slices.Sort(patterns)
	patterns = slices.Compact(patterns)
	if len(blocked) != len(patterns) || len(allowed) < 10 {
		t.Fatal("corpus pattern coverage changed")
	}
	for _, pattern := range patterns {
		if !blocked[pattern] || !allowed[pattern] {
			t.Errorf("missing allow/block case for %s", pattern)
		}
	}
}
