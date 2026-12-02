package hm

import (
	"bytes"
	"errors"
	"strings"
	"sync"
)

const releaseOutputLimit = 1 << 20
const releaseLineLimit = 64 << 10

// releaseTail bounds retained diagnostics independently of the on-disk log.
type releaseTail struct {
	mu   sync.Mutex
	data []byte
}

func (b *releaseTail) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if n >= releaseOutputLimit {
		b.data = append(b.data[:0], p[n-releaseOutputLimit:]...)
	} else {
		excess := len(b.data) + n - releaseOutputLimit
		if excess > 0 {
			copy(b.data, b.data[excess:])
			b.data = b.data[:len(b.data)-excess]
		}
		b.data = append(b.data, p...)
	}
	return n, nil
}
func (b *releaseTail) String() string { b.mu.Lock(); defer b.mu.Unlock(); return string(b.data) }

// releaseOutput redacts complete lines before publishing them. PEM state is per
// stream, so chunk boundaries and interleaved stdout/stderr cannot expose a key.
// Overlong lines fail the command rather than publish an unredactable fragment.
type releaseOutput struct {
	mu      sync.Mutex
	tail    releaseTail
	pending []byte
	pem     bool
	err     error
	emit    func(string)
	cancel  func()
}

func (w *releaseOutput) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	if w.err != nil {
		return n, nil
	}
	_, _ = w.tail.Write(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		end := len(p)
		if i >= 0 {
			end = i
		}
		if len(w.pending)+end > releaseLineLimit {
			w.err = errors.New("release output line exceeds 64 KiB; command stopped without publishing the partial line")
			w.pending = nil
			if w.cancel != nil {
				w.cancel()
			}
			return n, nil
		}
		w.pending = append(w.pending, p[:end]...)
		if i < 0 {
			break
		}
		w.line(string(w.pending))
		w.pending = nil
		p = p[end+1:]
	}
	return n, nil
}
func (w *releaseOutput) line(line string) {
	begin := strings.Contains(line, "-----BEGIN ") && strings.Contains(line, "PRIVATE KEY-----")
	if w.pem || begin {
		w.pem = !(strings.Contains(line, "-----END ") && strings.Contains(line, "PRIVATE KEY-----"))
		line = redactMask
	}
	if w.emit != nil {
		w.emit(redactRelease(line))
	}
}
func (w *releaseOutput) finish() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err == nil && len(w.pending) > 0 {
		// EOF may have cut a credential halfway through; do not publish a fragment.
		if w.emit != nil {
			w.emit("[unterminated output line omitted]")
		}
		w.pending = nil
	}
	return w.err
}
func (w *releaseOutput) String() string { return w.tail.String() }
