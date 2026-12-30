//go:build linux

package gtkui

// The desktop around dict4lin: its notifications, and starting at sign in.

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/godbus/dbus/v5"
)

// notify shows a notification of the desktop (org.freedesktop.Notifications).
func notify(summary, body string) {
	conn, err := dbus.SessionBus()
	if err != nil {
		slog.Warn("notify", "err", err)
		return
	}
	obj := conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications")
	call := obj.Call("org.freedesktop.Notifications.Notify", 0,
		appName, uint32(0), appName, summary, body, []string{}, map[string]dbus.Variant{}, int32(-1))
	if call.Err != nil {
		slog.Warn("notify", "err", call.Err)
	}
}

// autostartFile is the desktop entry that starts dict4lin at sign in.
func autostartFile() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "autostart", appName+".desktop")
}

func startsAtSignIn() bool {
	f := autostartFile()
	if f == "" {
		return false
	}
	_, err := os.Stat(f)
	return err == nil
}

func (a *App) toggleAutostart() {
	if err := setAutostart(!startsAtSignIn()); err != nil {
		a.failed("Could not change whether "+appName+" starts when you sign in.", err)
	}
	a.refresh()
}

// setAutostart adds or removes the desktop entry. It starts the program
// that runs now, where it is.
func setAutostart(on bool) error {
	f := autostartFile()
	if f == "" {
		return fmt.Errorf("there is no folder for settings")
	}
	if !on {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	entry := strings.Join([]string{
		"[Desktop Entry]",
		"Type=Application",
		"Name=" + appName,
		"Comment=Types what you say, or takes meeting notes",
		"Exec=" + desktopQuote(exe) + " --autostart",
		"Icon=" + appName,
		"Terminal=false",
		"X-GNOME-Autostart-enabled=true",
		"",
	}, "\n")
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		return err
	}
	return os.WriteFile(f, []byte(entry), 0o644)
}

// desktopQuote quotes a path for Exec= of a desktop entry.
func desktopQuote(s string) string {
	if !strings.ContainsAny(s, " \t\"'\\$`") {
		return s
	}
	r := strings.NewReplacer(`\`, `\\\\`, `"`, `\\"`, "`", "\\\\`", `$`, `\\$`)
	return `"` + r.Replace(s) + `"`
}
