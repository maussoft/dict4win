//go:build windows

package ui

// Press to type: a key, F9 unless another is chosen, that starts typing
// and, pressed again, ends it with Enter. It is a hotkey without
// modifiers, which programs do not get while dict4win has it.

import "fmt"

const hotkeyPress = 2

// The keys that press to type can use, with the same names as on Linux.
var pressKeys = []struct {
	name string
	vk   uintptr
}{
	{"F8", 0x77},
	{"F9", 0x78},
	{"F10", 0x79},
	{"F12", 0x7B},
	{"Pause", 0x13},
	{"Scroll Lock", 0x91},
	{"Menu", 0x5D},
}

const defaultPressKey = "F9"

// pressKeyOf returns the name and virtual key of a key of pressKeys, or of
// the default key when there is no such key.
func pressKeyOf(name string) (string, uintptr) {
	for _, k := range pressKeys {
		if k.name == name {
			return k.name, k.vk
		}
	}
	if name != defaultPressKey {
		return pressKeyOf(defaultPressKey)
	}
	return "", 0
}

// pressKeyName is the name of the key of press to type.
func (a *App) pressKeyName() string {
	name, _ := pressKeyOf(a.cfg.PressKey)
	return name
}

// registerPressKey takes the key of press to type when it is on, and lets
// go of it when it is off.
func (a *App) registerPressKey() error {
	h := uintptr(a.wnd.Hwnd())
	if a.pressKey {
		procUnregisterHotKey.Call(h, hotkeyPress)
		a.pressKey = false
	}
	if !a.cfg.PressToType {
		return nil
	}
	name, vk := pressKeyOf(a.cfg.PressKey)
	if r, _, err := procRegisterHotKey.Call(h, hotkeyPress, modNoRepet, vk); r == 0 {
		return fmt.Errorf("another program uses %s (%v)", name, err)
	}
	a.pressKey = true
	return nil
}

// togglePressToType switches press to type on or off.
func (a *App) togglePressToType() {
	a.cfg.PressToType = !a.cfg.PressToType
	if err := a.registerPressKey(); err != nil {
		a.cfg.PressToType = false
		a.failed("Press to type cannot use "+a.pressKeyName()+".", err)
	}
	a.saveSettings()
	a.refresh()
}

// setPressKey chooses the key of press to type, and switches it on.
func (a *App) setPressKey(name string) {
	old, wasOn := a.cfg.PressKey, a.cfg.PressToType
	a.cfg.PressKey, a.cfg.PressToType = name, true
	if err := a.registerPressKey(); err != nil {
		a.cfg.PressKey, a.cfg.PressToType = old, wasOn
		a.registerPressKey()
		a.failed("Press to type cannot use "+name+".", err)
	}
	a.saveSettings()
	a.refresh()
}

// pressToggle runs when the key of press to type is pressed: it starts
// typing, or ends it, which types the last words with Enter once the
// recognizer has gone over them once more. Pressed while the last one
// still finishes, it starts again after; while typing that was switched on
// with the hotkey, or notes, run, it does nothing.
func (a *App) pressToggle() {
	s := &a.listen
	switch {
	case s.press && s.stopping:
		s.next, s.nextPress = modeTyping, !s.nextPress
		if !s.nextPress {
			s.next = modeOff
		}
	case s.press:
		a.stop()
	case s.busy():
	default:
		a.start(modeTyping, true)
	}
}
