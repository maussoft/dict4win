//go:build !windows

package main

// uninstall has nothing to take away outside Windows.
func uninstall() error { return nil }
