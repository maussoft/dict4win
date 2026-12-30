//go:build linux

// On Linux, dict4win is the same tray app with GTK 4, see package gtkui.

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
		fmt.Println("dict4win", version)
		return
	}
	store.UserAgent = "dict4win/" + version
	os.Exit(gtkui.Run(version, gtkui.Options{Autostart: *autostart}))
}
