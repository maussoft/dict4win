//go:build !linux

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "dict4lin is a Linux application; build it with GOOS=linux, or use dict4win on Windows")
	os.Exit(1)
}
