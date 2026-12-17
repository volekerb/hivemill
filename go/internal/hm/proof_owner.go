package hm

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// [runner] is a typed proof, never an escape hatch to a more privileged shell.
// Require one package, exact top-level Go test names and an unambiguous exit.
var runnerGo = regexp.MustCompile(`^cd go && go test -count=1 -v (\./[\w-]+(?:/[\w-]+)*) -run '(\^Test([A-Z0-9_]\w*|\([A-Z0-9_]\w*(?:\|[A-Z0-9_]\w*)+\))\$)'$`)

type goProof struct {
	pkg, pattern string
	names        []string
}

// Keep the ordinary shell tests "[ -f ... ]" and "[[ ... ]]" available.
// Unknown or malformed owner prefixes must never reach shell execution.
func (c Criterion) runnerProof() (*goProof, error) {
	if !c.RunnerOnly {
		if (c.Kind == "cmd" || c.Kind == "test") && strings.HasPrefix(c.Proof, "[") && !strings.HasPrefix(c.Proof, "[ ") && !strings.HasPrefix(c.Proof, "[[ ") {
			return nil, fmt.Errorf("unknown proof owner or malformed [runner] prefix")
		}
		return nil, nil
	}
	m := runnerGo.FindStringSubmatch(c.Proof)
	if c.Kind != "cmd" || c.Expect != "exit 0" || m == nil {
		return nil, fmt.Errorf("expected cmd: [runner] cd go && go test -count=1 -v ./PKG -run '^TestName$' => exit 0 (or '^Test(One|Two)$')")
	}
	p := &goProof{pkg: m[1], pattern: m[2]}
	seen := map[string]bool{}
	for _, suffix := range strings.Split(strings.Trim(m[3], "()"), "|") {
		name := "Test" + suffix
		if seen[name] {
			return nil, fmt.Errorf("duplicate runner test %s", name)
		}
		seen[name] = true
		p.names = append(p.names, name)
	}
	return p, nil
}

func (p *goProof) command(wt string) (string, []string) {
	return filepath.Join(wt, "go"), []string{"go", "test", "-count=1", "-v", p.pkg, "-run", p.pattern}
}

// Exit zero also covers no matches, partial matches and skipped tests.
func (p *goProof) verify(output string) error {
	passed := map[string]int{}
	for line := range strings.SplitSeq(output, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "--- SKIP: ") {
			return fmt.Errorf("runner test skipped: %s", strings.TrimSpace(line))
		}
		if result, ok := strings.CutPrefix(line, "--- PASS: "); ok {
			if name, _, ok := strings.Cut(result, " ("); ok {
				passed[name]++
			}
		}
	}
	for _, name := range p.names {
		if passed[name] != 1 {
			return fmt.Errorf("runner expected exactly one PASS for %s, got %d", name, passed[name])
		}
	}
	if len(passed) != len(p.names) {
		return fmt.Errorf("runner saw unexpected test results")
	}
	return nil
}

// ProofReceipt binds the gate's result to the parsed command and the commit.
// The criterion id, kind, verdict and evidence path belong to the enclosing Rerun.
type ProofReceipt struct {
	Head          string `json:"head"`
	Executor      string `json:"executor"`
	CommandSHA256 string `json:"command_sha256"`
	Expect        string `json:"expect"`
	Exit          *int   `json:"exit"`
}

func (c Criterion) receipt(head string) *ProofReceipt {
	expect := c.Expect
	if c.Kind == "test" {
		expect = "exit 0"
	}
	// Criteria already normalizes whitespace and removes surrounding backticks.
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%t\x00%s", c.Kind, c.RunnerOnly, c.Proof)))
	return &ProofReceipt{Head: head, Executor: "runner", CommandSHA256: fmt.Sprintf("%x", sum), Expect: expect}
}

func (x Rerun) proves(c Criterion, head string) bool {
	if x.ID != c.ID || x.OK == nil || !*x.OK {
		return false
	}
	got := x.Receipt
	if got == nil { // legacy evidence cannot establish a runner-only proof
		return !c.RunnerOnly && (x.Kind == "" || x.Kind == c.Kind)
	}
	want := c.receipt(head)
	if x.Kind != c.Kind || head == "" || got.Head != head || got.Executor != want.Executor || got.CommandSHA256 != want.CommandSHA256 || got.Expect != want.Expect || got.Exit == nil || x.Log == "" {
		return false
	}
	if exitRe.MatchString(want.Expect) {
		if ok, _ := ExpectOK(want.Expect, *got.Exit, ""); !ok {
			return false
		}
	}
	if c.RunnerOnly {
		_, err := c.runnerProof()
		return err == nil && commitRe.MatchString(head) && *got.Exit == 0
	}
	return true
}

// A duplicate record makes the result ambiguous even if one of them passed.
func (g *GateRecord) passingProof(c Criterion) *Rerun {
	var found *Rerun
	for i := range g.Reruns {
		x := &g.Reruns[i]
		if x.ID == c.ID {
			if found != nil || !x.proves(c, g.Head) {
				return nil
			}
			found = x
		}
	}
	return found
}
