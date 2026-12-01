package testcount

import (
	"bytes"
	"io"
)

func runGo(main func([]string, io.Writer, io.Writer) int, args ...string) (string, string, int) {
	var so, se bytes.Buffer
	code := main(args, &so, &se)
	return so.String(), se.String(), code
}
