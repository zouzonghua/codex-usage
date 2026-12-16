//go:build !linux

package main

func closeCodex() error {
	return nil
}

func closeAgy() error {
	return nil
}
