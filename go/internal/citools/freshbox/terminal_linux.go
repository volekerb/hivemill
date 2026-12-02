//go:build linux

package freshbox

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

func readHidden(ctx context.Context, in *os.File, out io.Writer) ([]byte, error) {
	fd := int(in.Fd())
	previous, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return nil, err
	}
	changed := *previous
	changed.Lflag &^= unix.ECHO
	if err = unix.IoctlSetTermios(fd, unix.TCSETS, &changed); err != nil {
		return nil, err
	}
	defer unix.IoctlSetTermios(fd, unix.TCSETS, previous)
	fmt.Fprint(out, "GitHub token (hidden): ")
	defer fmt.Fprintln(out)
	type answer struct {
		line string
		err  error
	}
	ready := make(chan answer, 1)
	go func() {
		line, err := bufio.NewReader(io.LimitReader(in, 65537)).ReadString('\n')
		ready <- answer{line, err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case a := <-ready:
		if a.err != nil && a.err != io.EOF {
			return nil, a.err
		}
		return []byte(tokenLine(a.line)), nil
	}
}
