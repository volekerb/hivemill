package freshbox

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"sync"
	"time"
)

// Command describes one bounded invocation. Interactive login output goes only
// to the owner's terminal, never to the captured result or results file.
type Command struct {
	Args     []string
	Dir      string
	Timeout  time.Duration
	Input    io.Reader
	Terminal io.Writer
}
type CommandResult struct {
	Code      int
	Output    string
	Truncated bool
	Started   bool
}

const outputLimit = 1024 * 1024

type capture struct {
	mu        sync.Mutex
	data      []byte
	truncated bool
}

func (b *capture) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	available := outputLimit - len(b.data)
	if len(p) > available {
		p = p[:available]
		b.truncated = true
	}
	b.data = append(b.data, p...)
	return n, nil
}
func (b *capture) result(code int) CommandResult {
	b.mu.Lock()
	defer b.mu.Unlock()
	data := b.data
	if b.truncated {
		// Never emit an incomplete final line: it may end halfway through a secret.
		if end := bytes.LastIndexByte(data, '\n'); end >= 0 {
			data = data[:end+1]
		} else {
			data = nil
		}
	}
	return CommandResult{Code: code, Output: string(data), Truncated: b.truncated}
}

// privilegedCommand never resolves a privileged executable from owner PATH.
// All application commands must be wrapped with UserCommand's clean environment.
func privilegedCommand(ctx context.Context, spec Command) (*exec.Cmd, error) {
	if len(spec.Args) == 0 {
		return nil, errors.New("empty fresh-box command")
	}
	paths := map[string]string{"runuser": "/usr/sbin/runuser", "useradd": "/usr/sbin/useradd"}
	path, ok := paths[spec.Args[0]]
	if !ok {
		return nil, errors.New("unsupported privileged fresh-box command")
	}
	c := exec.CommandContext(ctx, path, spec.Args[1:]...)
	c.Dir = spec.Dir
	c.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8"}
	c.Stdin = spec.Input
	c.WaitDelay = time.Second
	return c, nil
}

func runCaptured(ctx context.Context, c *exec.Cmd, terminal io.Writer) CommandResult {
	var b capture
	if terminal != nil {
		c.Stdout = terminal
		c.Stderr = terminal
	} else {
		c.Stdout = &b
		c.Stderr = &b
	}
	err := c.Start()
	started := err == nil
	if started {
		err = c.Wait()
	}
	code := 0
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			// Preserve useradd's exit9 race even when cancellation arrives at the
			// same instant. Replacing it with 124 could claim somebody else's user.
			code = exit.ExitCode()
		} else if ctx.Err() != nil {
			code = 124
		} else {
			code = 127
		}
	}
	result := b.result(code)
	result.Started = started
	return result
}

func (OSHost) Run(ctx context.Context, spec Command) CommandResult {
	if spec.Timeout <= 0 {
		return CommandResult{Code: 127}
	}
	ctx, cancel := context.WithTimeout(ctx, spec.Timeout)
	defer cancel()
	c, err := privilegedCommand(ctx, spec)
	if err != nil {
		return CommandResult{Code: 127}
	}
	return runCaptured(ctx, c, spec.Terminal)
}

type background struct {
	cmd    *exec.Cmd
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

func (p *background) Running() bool {
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *background) Stop() error {
	if p == nil {
		return nil
	}
	p.once.Do(p.cancel)
	<-p.done
	return nil
}

// Start records an owned process handle. Output is discarded rather than
// retaining unbounded daemon logs or persisting login material. Cleanup also
// verifies that no processes remain under the owned account's numeric UID.
func (OSHost) Start(ctx context.Context, spec Command) (Process, error) {
	ctx, cancel := context.WithCancel(ctx)
	c, err := privilegedCommand(ctx, spec)
	if err != nil {
		cancel()
		return nil, err
	}
	c.Stdout, c.Stderr = io.Discard, io.Discard
	if err = c.Start(); err != nil {
		cancel()
		return nil, err
	}
	p := &background{cmd: c, cancel: cancel, done: make(chan struct{})}
	go func() { _ = c.Wait(); close(p.done) }()
	return p, nil
}
