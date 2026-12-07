package hm

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// An event log is only ever appended to, and the page reads every log on every request. Each log is kept parsed as it
// was last read, and a later read parses only the bytes added since. A log that shrank, was replaced (another file
// under its path), or whose first or last read bytes changed is parsed again from the start.

// obsLine is one event line of a log, with the hash that tells the same line read from another log.
type obsLine struct {
	h [32]byte
	e Event
}

// obsLog is one log as last read. Lines are the valid lines before off, which is the end of the last line read that
// ended in a newline: a last line still being written is parsed again on every read, as a full read would parse it.
type obsLog struct {
	mu    sync.Mutex
	info  os.FileInfo // the file the lines are of (os.SameFile)
	size  int64       // its size and modification time when last read
	mtime time.Time
	off   int64
	lines []obsLine
	head  []byte // the first and the last bytes before off, to notice a rewrite
	tail  []byte
}

const (
	obsLogCheck = 4096 // bytes compared at each end of the read part
	obsLogsMax  = 64   // logs kept; more (a test's temporary files) starts over
)

var (
	obsLogsMu sync.Mutex
	obsLogs   = map[string]*obsLog{}

	loadObsCalls atomic.Int64 // loadObs calls, for the tests
)

// readObsLog is the valid lines of the log at path, in file order: the same lines, hashes and events as parsing the
// whole file. The lines and their events (Data maps included) are shared with every other reader: never modify them.
func readObsLog(path string) ([]obsLine, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			obsLogsMu.Lock()
			delete(obsLogs, path)
			obsLogsMu.Unlock()
		}
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	obsLogsMu.Lock()
	c := obsLogs[path]
	if c == nil {
		if len(obsLogs) >= obsLogsMax {
			clear(obsLogs)
		}
		c = &obsLog{}
		obsLogs[path] = c
	}
	obsLogsMu.Unlock()

	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.continues(f, fi) {
		c.reset()
	}
	c.info, c.size, c.mtime = fi, fi.Size(), fi.ModTime()
	if _, err := f.Seek(c.off, io.SeekStart); err != nil {
		c.reset()
		return nil, err
	}
	var open []obsLine // the last line, when it has no newline yet
	pos, ended := c.off, false
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	sc.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		n, tok, err := bufio.ScanLines(data, atEOF)
		if n > 0 {
			pos, ended = pos+int64(n), data[n-1] == '\n'
		}
		return n, tok, err
	})
	for sc.Scan() {
		var line []obsLine
		h := sha256.Sum256(sc.Bytes())
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Event != "" {
			line = []obsLine{{h: h, e: e}}
		}
		if ended {
			c.lines, c.off = append(c.lines, line...), pos
		} else {
			open = line
		}
	}
	if err := sc.Err(); err != nil {
		c.reset()
		return nil, err
	}
	if err := c.keepEnds(f); err != nil {
		c.reset()
		return nil, err
	}
	out := c.lines[:len(c.lines):len(c.lines)] // a reader's append copies, never writing into the kept lines
	return append(out, open...), nil
}

// continues says the lines kept are the start of the file as it is now: the same file, not shorter, not changed in
// place (a newer modification time without growth), and the same bytes at both ends of the part read.
func (c *obsLog) continues(f *os.File, fi os.FileInfo) bool {
	if c.info == nil || !os.SameFile(c.info, fi) || fi.Size() < c.off {
		return false
	}
	if fi.Size() <= c.size && !fi.ModTime().Equal(c.mtime) {
		return false
	}
	return sameAt(f, c.head, 0) && sameAt(f, c.tail, c.off-int64(len(c.tail)))
}

// keepEnds records the bytes continues compares.
func (c *obsLog) keepEnds(f *os.File) error {
	n := min(c.off, obsLogCheck)
	c.head, c.tail = make([]byte, n), make([]byte, n)
	if _, err := f.ReadAt(c.head, 0); err != nil && n > 0 {
		return err
	}
	if _, err := f.ReadAt(c.tail, c.off-n); err != nil && n > 0 {
		return err
	}
	return nil
}

func sameAt(f *os.File, want []byte, at int64) bool {
	got := make([]byte, len(want))
	if _, err := f.ReadAt(got, at); err != nil && len(want) > 0 {
		return false
	}
	return bytes.Equal(got, want)
}

// reset forgets the lines read, to parse the file again from the start.
func (c *obsLog) reset() {
	c.info, c.size, c.mtime, c.off, c.lines, c.head, c.tail = nil, 0, time.Time{}, 0, nil, nil, nil
}
