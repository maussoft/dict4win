package main

import "github.com/maussoft/dict4win/internal/startup"

// uninstall takes away what dict4win changed in Windows: the scheduled task
// that starts it when a user signs in. The installer runs it, as
// administrator, when dict4win is removed. The downloaded files of the
// speech engines are in the cache folder of each user and stay.
func uninstall() error { return startup.Disable() }
