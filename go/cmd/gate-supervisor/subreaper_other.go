//go:build !linux

package main

import "errors"

func enableSubreaper() error { return errors.New("gate-supervisor requires Linux") }
func stopAdoptedChildren()   {}
