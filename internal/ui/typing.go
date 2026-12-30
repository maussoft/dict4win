//go:build windows

package ui

// Typing in the active window. The final words go to the window that has
// the keyboard focus, as if they were typed, with SendInput and
// KEYEVENTF_UNICODE: every character arrives as itself, whatever the
// keyboard layout. Words that may still change are never typed; correcting
// them with Backspace would go wrong as soon as the user clicks somewhere
// else. Windows only lets a program type in a window of a program with the
// same rights or less, which is why dict4win runs as administrator.

import (
	"os"
	"unicode/utf16"

	"github.com/maussoft/dict4win/internal/listen"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/win"
)

const (
	vkShift   = 0x10
	vkControl = 0x11
	vkMenu    = 0x12 // Alt
	vkLWin    = 0x5B
	vkRWin    = 0x5C
)

// typer holds the text that waits to be typed.
type typer struct{ listen.Text }

func (t *typer) reset()          { t.Reset() }
func (t *typer) add(text string) { t.Add(text) }

// flush types what waits, unless a modifier key is down (the hotkey that
// was just pressed, or a shortcut being typed: Ctrl with the text would be
// shortcuts) or the window in front is one of dict4win. It reports whether
// something still waits.
func (t *typer) flush() bool {
	if t.Pending() == "" {
		return false
	}
	for _, vk := range []uintptr{vkShift, vkControl, vkMenu, vkLWin, vkRWin} {
		if s, _, _ := procGetAsyncKeyState.Call(vk); s&0x8000 != 0 {
			return true
		}
	}
	if fg, _, _ := procGetForegroundWindow.Call(); fg == 0 || ownWindow(fg) {
		return true
	}
	units := utf16.Encode([]rune(t.Pending()))
	inputs := make([]win.INPUT, 0, 2*len(units))
	for _, u := range units {
		for _, up := range []bool{false, true} {
			var in win.INPUT
			if u == '\n' {
				// Enter as the key: programs take a typed line feed as
				// nothing, or as a character.
				flags := co.KEYEVENTF(0)
				if up {
					flags = co.KEYEVENTF_KEYUP
				}
				in.SetKeybdInput(win.KEYBDINPUT{WVk: co.VK_RETURN, DwFlags: flags})
			} else {
				flags := co.KEYEVENTF_UNICODE
				if up {
					flags |= co.KEYEVENTF_KEYUP
				}
				in.SetKeybdInput(win.KEYBDINPUT{WScan: u, DwFlags: flags})
			}
			inputs = append(inputs, in)
		}
	}
	if _, err := win.SendInput(inputs); err != nil {
		return true // the input is blocked, for one by the secure desktop: try again later
	}
	t.Typed()
	return false
}

// ownWindow reports whether a window belongs to dict4win.
func ownWindow(h uintptr) bool {
	var pid uint32
	procGetWindowThreadProcessId.Call(h, uintptr(unsafePtr(&pid)))
	return pid == uint32(os.Getpid())
}
