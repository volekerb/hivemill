package freshexport

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestExportIdentityLeaksAreMasked(t *testing.T) {
	for _, kind := range []string{"owner", "email"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t, nil)
			marker := "synthetic-owner-identity-marker"
			identity := marker + " <dev@example.com>"
			terms := filepath.Join(e.root, "terms.txt")
			write(t, terms, marker+"\n", 0600)
			t.Setenv(termsEnv, terms)
			if kind == "email" {
				marker = "private-person" + "@private.example"
				identity = "Dev <" + marker + ">"
			}
			args := append([]string{"--ci-dir", e.ci}, common(e, filepath.Join(e.root, "out"), "--public-repo", "example-org/hivemill", "--author", identity)...)
			var out, errs bytes.Buffer
			rc := Main(args, &out, &errs)
			if rc != 1 || !strings.Contains(out.String(), "FAIL - do not publish") {
				t.Fatalf("identity not gated: %d %s %s", rc, out.String(), errs.String())
			}
			if strings.Contains(out.String()+errs.String(), marker) {
				t.Fatal("identity leak printed")
			}
		})
	}
}

func TestExportWorkingTreeEncodingIsScanned(t *testing.T) {
	e := newEnv(t, nil)
	write(t, filepath.Join(e.src, ".gitattributes"), "*.u16 working-tree-encoding=UTF-16\n", 0644)
	units := utf16.Encode([]rune("host 192.168." + "0.9\n"))
	data := []byte{0xff, 0xfe}
	for _, u := range units {
		data = binary.LittleEndian.AppendUint16(data, u)
	}
	write(t, filepath.Join(e.src, "leak.u16"), string(data), 0644)
	commitFixture(t, e)
	r := e.goRun(t, common(e, filepath.Join(e.root, "out"), "--public-repo", "example-org/hivemill")...)
	if r.rc != 1 || !strings.Contains(r.out, "rfc1918") {
		t.Fatalf("encoded leak escaped: %+v", r)
	}
	if strings.Contains(r.out+r.err, "192.168."+"0.9") {
		t.Fatal("encoded leak printed")
	}
}

func TestExportUsageAndExtractedStateCleanup(t *testing.T) {
	for _, kind := range []string{"missing author", "bad date", "generated state"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t, nil)
			out := filepath.Join(e.root, "out")
			args := common(e, out, "--public-repo", "example-org/hivemill")
			switch kind {
			case "missing author":
				args = []string{"--repo", e.src, "--out", out}
			case "bad date":
				args = append(args, "--date", "2026-03-04T00:00:00+0200")
			case "generated state":
				write(t, filepath.Join(e.src, "state/record.txt"), "x\n", 0644)
				commitFixture(t, e)
			}
			r := e.goRun(t, args...)
			if r.rc != 2 {
				t.Fatalf("case accepted: %+v", r)
			}
			entries, err := os.ReadDir(out)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatal("failed export left partial tree")
			}
			if kind == "generated state" && !strings.Contains(r.err, "generated state") {
				t.Fatalf("wrong refusal: %s", r.err)
			}
		})
	}
}
