package spend

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"factory/go/internal/tokens"
)

// NoTool labels a tiny-output request that called no tool (a short text answer, usually "still waiting").
const NoTool = "(no tool)"

// PollingCall is one tiny-output request: the session that paid for it, the tool call it made and its price.
type PollingCall struct {
	Session, Tool string
	USD           float64
	Unpriced      bool
}

var toolUseKey = []byte(`"tool_use"`)

// PollingCalls returns every tiny-output request of the given sessions (subagent files included), labelled with the
// tool call in its response. The requests and their prices are the ones Bucket.PollingCost sums.
func PollingCalls(ctx context.Context, root string, sessions []string) ([]PollingCall, error) {
	want := map[string]bool{}
	for _, s := range sessions {
		want[s] = true
	}
	var out []PollingCall
	seen := map[string]bool{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !d.Type().IsRegular() || !isTranscript(path) {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		parts := strings.Split(filepath.ToSlash(rel), "/")
		owner := transcriptStem(parts[len(parts)-1])
		if session, _, sub := subagentOf(parts); sub {
			owner = session
		}
		if !want[owner] {
			return nil
		}
		var tiny []Request
		if err := readFileContext(ctx, path, nil, func(r Request) {
			if !r.First && r.Usage.Output < TinyOutput {
				tiny = append(tiny, r)
			}
		}, nil, seen, true); err != nil {
			return fmt.Errorf("read transcript %s: %w", path, err)
		}
		if len(tiny) == 0 {
			return nil
		}
		tools, err := toolCalls(ctx, path)
		if err != nil {
			return err
		}
		for _, r := range tiny {
			tool := tools[r.Key]
			if tool == "" {
				tool = NoTool
			}
			usd, priced := tokens.Cost(r.Model, r.Usage, r.Speed)
			out = append(out, PollingCall{Session: owner, Tool: tool, USD: usd, Unpriced: !priced})
		}
		return nil
	})
	return out, err
}

// toolCalls maps each message of a transcript to the label of its first tool call. One message spans several lines,
// one per content block, so the call is usually not on the line that first reports the usage.
func toolCalls(ctx context.Context, path string) (map[string]string, error) {
	out := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var in io.Reader = f
	if strings.HasSuffix(path, ".gz") {
		z, err := gzip.NewReader(f)
		if err != nil {
			return nil, err
		}
		defer z.Close()
		in = z
	}
	br := bufio.NewReaderSize(in, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		raw, err := readBoundedLine(ctx, br, maxLineBytes)
		if len(raw) <= maxLineBytes && bytes.Contains(raw, toolUseKey) {
			var l struct {
				RequestID string `json:"requestId"`
				Message   struct {
					ID      string          `json:"id"`
					Content json.RawMessage `json:"content"`
				} `json:"message"`
			}
			var blocks []struct {
				Type  string `json:"type"`
				Name  string `json:"name"`
				Input struct {
					Command any `json:"command"`
				} `json:"input"`
			}
			if json.Unmarshal(raw, &l) == nil && l.Message.ID != "" && json.Unmarshal(l.Message.Content, &blocks) == nil {
				key := l.Message.ID + "\x00" + l.RequestID
				for _, b := range blocks {
					if b.Type == "tool_use" && out[key] == "" {
						command, _ := b.Input.Command.(string)
						out[key] = ToolLabel(b.Name, command)
					}
				}
			}
		}
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// ToolLabel names a tool call: the tool, and for Bash the program of its command ("Bash gh").
func ToolLabel(name, command string) string {
	if name != "Bash" {
		return name
	}
	if w := commandWord(command); w != "" {
		return name + " " + w
	}
	return name
}

// commandWord is the first word of a shell command that does something: comments, leading `cd` steps, variable
// assignments, `if`/`while`/`until` (with a bare `true` or test condition) and `timeout N` are skipped, and a path is cut to its base name. A word that is no plain program name gives "", and so
// does an assignment whose quoted or substituted value runs over several words.
func commandWord(command string) string {
	for _, line := range strings.Split(command, "\n") {
		words := strings.Fields(line)
		cond := false // the next word is the condition of an if or a loop
		for i := 0; i < len(words); i++ {
			w := words[i]
			test := cond && slices.Contains([]string{"true", ":", "[", "[[", "test"}, strings.TrimRight(w, ";"))
			cond = w == "if" || w == "while" || w == "until" || cond && w == "!"
			switch {
			case strings.HasPrefix(w, "#"):
				i = len(words)
			case test || w == "cd" || w == "set" || w == "export":
				// skip to the end of this step
				for i < len(words) && !endsStep(words[i]) {
					i++
				}
			case cond || w == "&&" || w == ";" || w == "!" || w == "do" || w == "then":
			case w == "timeout":
				// the program follows the options and the duration
				for i+1 < len(words) && strings.HasPrefix(words[i+1], "-") {
					i++
					if slices.Contains([]string{"-k", "-s", "--kill-after", "--signal"}, words[i]) { // these take the next word
						i++
					}
				}
				i++
			case isAssignment(w):
				if !wholeWord(w) {
					return ""
				}
			default:
				return programName(w)
			}
		}
	}
	return ""
}

func endsStep(w string) bool { return w == "&&" || strings.HasSuffix(w, ";") }

func isAssignment(w string) bool {
	name, _, ok := strings.Cut(w, "=")
	return ok && name != "" && !strings.ContainsAny(name, `/$("'-`)
}

// wholeWord reports that the word holds all of its value: no open quote or substitution that later words close.
func wholeWord(w string) bool {
	return strings.Count(w, `"`)%2 == 0 && strings.Count(w, `'`)%2 == 0 && !strings.Contains(w, "$(") && !strings.Contains(w, "`")
}

func programName(w string) string {
	w = strings.TrimRight(w[strings.LastIndex(w, "/")+1:], ";")
	notPlain := func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || slices.Contains([]rune("._-[+"), r))
	}
	if w == "" || len(w) > 32 || strings.IndexFunc(w, notPlain) >= 0 {
		return ""
	}
	return w
}
