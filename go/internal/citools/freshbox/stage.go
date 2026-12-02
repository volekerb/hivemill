package freshbox

import (
	"io"
	"os"
	"path/filepath"
)

func (OSHost) StageSelf() (string, func() error, error) {
	source, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	in, err := os.Open(source)
	if err != nil {
		return "", nil, err
	}
	defer in.Close()
	return stageExecutable(in, "/var/tmp")
}

func stageExecutable(in io.Reader, root string) (string, func() error, error) {
	dir, err := os.MkdirTemp(root, "hivemill-freshbox-")
	if err != nil {
		return "", nil, err
	}
	remove := func() error { return os.RemoveAll(dir) }
	path := filepath.Join(dir, "freshbox")
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0755)
	if err != nil {
		return "", remove, err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return "", remove, copyErr
	}
	if closeErr != nil {
		return "", remove, closeErr
	}
	// OpenFile modes are filtered by root's umask; explicitly publish an
	// executable file even when the owner uses a restrictive umask.
	if err = os.Chmod(path, 0755); err != nil {
		return "", remove, err
	}
	// Directory is populated while mode0700, then published read/execute only.
	if err = os.Chmod(dir, 0755); err != nil {
		return "", remove, err
	}
	return path, remove, nil
}
