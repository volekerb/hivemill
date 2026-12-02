//go:build linux

package freshbox

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type hiddenPrompt struct {
	bytes.Buffer
	ready chan struct{}
}

func (w *hiddenPrompt) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	select {
	case w.ready <- struct{}{}:
	default:
	}
	return n, err
}

func TestHiddenTokenRestoresTerminalAfterInputOrCancellation(t *testing.T) {
	for _, cancelInput := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelInput), func(t *testing.T) {
			master, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer unix.Close(master)
			if err = unix.IoctlSetPointerInt(master, unix.TIOCSPTLCK, 0); err != nil {
				t.Fatal(err)
			}
			number, err := unix.IoctlGetInt(master, unix.TIOCGPTN)
			if err != nil {
				t.Fatal(err)
			}
			in, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer in.Close()
			before, err := unix.IoctlGetTermios(int(in.Fd()), unix.TCGETS)
			if err != nil {
				t.Fatal(err)
			}
			before.Lflag |= unix.ECHO
			if err = unix.IoctlSetTermios(int(in.Fd()), unix.TCSETS, before); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			prompt := &hiddenPrompt{ready: make(chan struct{}, 1)}
			type result struct {
				data []byte
				err  error
			}
			done := make(chan result, 1)
			go func() { b, e := readHidden(ctx, in, prompt); done <- result{b, e} }()
			select {
			case <-prompt.ready:
			case <-ctx.Done():
				t.Fatal("hidden prompt did not appear")
			}
			hidden, err := unix.IoctlGetTermios(int(in.Fd()), unix.TCGETS)
			if err != nil || hidden.Lflag&unix.ECHO != 0 {
				t.Fatal("token input echoes", err)
			}
			token := strings.Repeat("fixture", 4)
			if cancelInput {
				cancel()
			} else if _, err = unix.Write(master, []byte(token+"\n")); err != nil {
				t.Fatal(err)
			}
			var got result
			select {
			case got = <-done:
			case <-time.After(4 * time.Second):
				t.Fatal("token read did not end")
			}
			if cancelInput {
				if got.err != context.Canceled {
					t.Fatalf("cancel error=%v", got.err)
				}
			} else if got.err != nil || string(got.data) != token {
				t.Fatal("token input failed", got.err)
			}
			after, err := unix.IoctlGetTermios(int(in.Fd()), unix.TCGETS)
			if err != nil || *after != *before {
				t.Fatal("terminal settings not restored", err)
			}
			if !strings.Contains(prompt.String(), "hidden") || strings.Contains(prompt.String(), token) {
				t.Fatal("unsafe hidden prompt")
			}
		})
	}
}
