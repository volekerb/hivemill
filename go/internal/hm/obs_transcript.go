package hm

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	transcriptTextCap  = 64 << 10 // bytes kept of one turn's text, tool input or tool result
	transcriptTurnCap  = 500      // newest turns shown on the page
	transcriptClipRune = 80       // runes of a tool input in the summary line
	transcriptLineCap  = 16 << 20 // a transcript line larger than this is skipped
)

// Turn is one entry of a session transcript: Kind "user" or "assistant" (Text), or "tool" (Tool, Clip, Input, Result).
type Turn struct {
	TS        string // recorded message time, empty when absent or invalid
	ResultTS  string // tool result time
	Error     bool   // the tool result explicitly reports is_error
	Kind      string
	Text      string
	Cut       bool // Text was cut at the cap
	Tool      string
	Clip      string // one line of the input, for the summary
	Input     string
	InputCut  bool
	Result    string
	ResultCut bool
	HasResult bool
}

func (t Turn) Status() string {
	if !t.HasResult {
		return "No result recorded"
	}
	if t.Error {
		return "Error"
	}
	return "Result recorded"
}

func (t Turn) Elapsed() string {
	start, end := parseTS(t.TS), parseTS(t.ResultTS)
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return ""
	}
	if end.Sub(start) < time.Second {
		return "under 1s"
	}
	return dur(int64(end.Sub(start).Seconds()))
}

func transcriptTime(s string) string {
	if at, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return at.UTC().Format(time.RFC3339Nano)
	}
	return ""
}

// Transcript is what the session page shows: the newest turns, how many older ones were left out, or why there are none.
type Transcript struct {
	Turns   []Turn
	Omitted int
	Missing string // a sentence: there is no transcript to show
}

func (t *Transcript) ToolCount() int {
	n := 0
	for _, turn := range t.Turns {
		if turn.Kind == "tool" {
			n++
		}
	}
	return n
}

// SessionTranscript reads the transcript of one session from this machine's ~/.claude/projects (plain or gzipped)
// and folds it into turns. All text goes through ScrubSecrets. It never fails: no transcript gives a Missing sentence.
func SessionTranscript(userHome, id string) *Transcript {
	missing := &Transcript{Missing: "No transcript of this session is on this machine. It ran on another machine, or its file was cleaned up."}
	if id == "" || id != filepath.Base(id) || strings.ContainsAny(id, `/\`) || id == "." || id == ".." {
		return missing
	}
	root := filepath.Join(userHome, ".claude", "projects")
	for _, ext := range []string{".jsonl", ".jsonl.gz"} {
		hits, _ := filepath.Glob(filepath.Join(globEscape(root), "*", globEscape(id)+ext))
		for _, p := range hits {
			if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
				continue
			}
			if t, err := readTranscript(p); err == nil {
				return t
			}
		}
	}
	return missing
}

func globEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(s)
}

func readTranscript(path string) (*Transcript, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var src io.Reader = f
	if strings.HasSuffix(path, ".gz") {
		zr, err := gzip.NewReader(f)
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		src = zr
	}
	var turns []Turn
	pending := map[string]int{} // tool_use id -> absolute turn number
	dropped := 0                // turns already discarded from the front of turns
	br := bufio.NewReaderSize(src, 64<<10)
	for {
		line, err := readCappedLine(br)
		if len(line) > 0 {
			foldTranscriptLine(line, &turns, pending, dropped)
			if len(turns) > 2*transcriptTurnCap { // keep memory bounded: only the newest turns are shown
				drop := len(turns) - transcriptTurnCap
				turns = append([]Turn(nil), turns[drop:]...)
				dropped += drop
			}
		}
		if err != nil {
			break
		}
	}
	t := &Transcript{Omitted: dropped}
	if len(turns) > transcriptTurnCap {
		t.Omitted += len(turns) - transcriptTurnCap
		turns = turns[len(turns)-transcriptTurnCap:]
	}
	t.Turns = turns
	if len(turns) == 0 {
		t.Missing = "This session's transcript has no messages to show."
	}
	return t, nil
}

// readCappedLine reads one line. A line over transcriptLineCap (an inlined image, a huge file read) is consumed
// but not kept, so it returns nothing and costs no memory.
func readCappedLine(br *bufio.Reader) ([]byte, error) {
	var line []byte
	over := false
	for {
		part, isPrefix, err := br.ReadLine()
		if !over {
			if len(line)+len(part) > transcriptLineCap {
				over, line = true, nil
			} else {
				line = append(line, part...)
			}
		}
		if err != nil || !isPrefix {
			if over {
				line = nil
			}
			return line, err
		}
	}
}

type tBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
}

func foldTranscriptLine(line []byte, turns *[]Turn, pending map[string]int, dropped int) {
	var l struct {
		Type        string `json:"type"`
		Timestamp   string `json:"timestamp"`
		IsSidechain bool   `json:"isSidechain"`
		IsMeta      bool   `json:"isMeta"`
		Message     struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &l) != nil || l.IsSidechain || l.IsMeta || (l.Type != "user" && l.Type != "assistant") {
		return
	}
	var blocks []tBlock
	var s string
	if json.Unmarshal(l.Message.Content, &s) == nil {
		blocks = []tBlock{{Type: "text", Text: s}}
	} else if json.Unmarshal(l.Message.Content, &blocks) != nil {
		return
	}
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) == "" {
				continue
			}
			txt, cut := capText(b.Text)
			*turns = append(*turns, Turn{TS: transcriptTime(l.Timestamp), Kind: l.Type, Text: txt, Cut: cut})
		case "tool_use":
			in, cut := capText(prettyJSON(b.Input))
			*turns = append(*turns, Turn{TS: transcriptTime(l.Timestamp), Kind: "tool", Tool: ScrubSecrets(b.Name), Clip: clipLine(in), Input: in, InputCut: cut})
			if b.ID != "" {
				pending[b.ID] = dropped + len(*turns) - 1
			}
		case "tool_result":
			i, ok := pending[b.ToolUseID]
			delete(pending, b.ToolUseID)
			if !ok || i-dropped < 0 {
				continue
			}
			i -= dropped
			res, cut := capText(resultText(b.Content))
			(*turns)[i].Result, (*turns)[i].ResultCut, (*turns)[i].HasResult = res, cut, true
			(*turns)[i].ResultTS, (*turns)[i].Error = transcriptTime(l.Timestamp), b.IsError
		}
	}
}

// resultText is a tool result's content: a string, or a list of text blocks.
func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []tBlock
	if json.Unmarshal(raw, &parts) != nil {
		return string(raw)
	}
	var out []string
	for _, p := range parts {
		if p.Type == "text" {
			out = append(out, p.Text)
		}
	}
	if len(out) == 0 {
		return "[no text in this result]"
	}
	return strings.Join(out, "\n")
}

func prettyJSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return string(raw)
	}
	return string(b)
}

// capText scrubs secrets, then keeps at most transcriptTextCap bytes (whole runes) and says if it cut.
func capText(s string) (string, bool) {
	s = ScrubSecrets(s)
	if len(s) <= transcriptTextCap {
		return s, false
	}
	n := transcriptTextCap
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n], true
}

// clipLine is the first runes of a text on one line.
func clipLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= transcriptClipRune {
		return s
	}
	r := []rune(s)
	return string(r[:transcriptClipRune]) + "..."
}
