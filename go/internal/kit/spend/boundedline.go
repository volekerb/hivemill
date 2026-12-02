package spend

import (
	"bufio"
	"context"
	"fmt"
)

// Check the limit while reading, rather than after ReadBytes has allocated an entire oversized line.
func readBoundedLine(ctx context.Context, r *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		part, err := r.ReadSlice('\n')
		if len(part) > limit-len(line) {
			return nil, fmt.Errorf("transcript line exceeds %d bytes", limit)
		}
		line = append(line, part...)
		if err != bufio.ErrBufferFull {
			return line, err
		}
	}
}
