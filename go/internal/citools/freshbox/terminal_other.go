//go:build !linux

package freshbox

import (
	"context"
	"errors"
	"io"
	"os"
)

func readHidden(context.Context, *os.File, io.Writer) ([]byte, error) {
	return nil, errors.New("hidden login input requires Linux")
}
