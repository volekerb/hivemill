//go:build !linux && !darwin

package hm

import "errors"

func waitReleaseExit(int) error {
	return errors.New("release process supervision requires Linux or macOS")
}
