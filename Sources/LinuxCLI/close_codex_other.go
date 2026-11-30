//go:build !linux

package main

import "errors"

func closeCodex() error {
	return errors.New("--close-codex requires Linux")
}
