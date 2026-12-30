//go:build !windows && !linux

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "dict4win runs on Windows and Linux; use dict4win-cli here")
	os.Exit(1)
}
