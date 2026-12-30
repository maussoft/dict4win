//go:build linux

// Command dict4lin is dict4win for Linux: a tray app that types what you
// say in the active window, or takes meeting notes.
package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"

	"github.com/maussoft/dict4win/internal/gtkui"
	_ "github.com/maussoft/dict4win/internal/speech/tinyasr"
	"github.com/maussoft/dict4win/internal/store"
)

// version is set at build time (-ldflags -X main.version=...).
var version = "dev"

func main() {
	runtime.LockOSThread() // GTK has to stay on one thread
	autostart := flag.Bool("autostart", false, "started by the desktop at sign in")
	showVersion := flag.Bool("version", false, "print the version")
	flag.Parse()
	if *showVersion {
		fmt.Println("dict4lin", version)
		return
	}
	store.UserAgent = "dict4lin/" + version
	os.Exit(gtkui.Run(version, gtkui.Options{Autostart: *autostart}))
}
