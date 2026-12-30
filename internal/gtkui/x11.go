//go:build linux

package gtkui

// What GTK 4 cannot do, done with Xlib: typing in the window of another
// program (XTest), the hotkey (a key grab on the root window), and an
// overlay that floats over the other windows without taking the focus.
// The libraries are loaded at run time with purego, as GTK is, so there is
// no C compiler in the build. All of it runs on the thread of GTK; dict4win
// keeps its own connection to the X server for typing and the hotkey, and
// uses the one of GDK only for its own overlay window.
//
// On Wayland none of this exists for a program: dict4win then takes
// meeting notes, but does not type, and has no hotkey and no overlay.

import (
	"fmt"
	"os"
	"sync"
	"time"
	"unicode"

	"github.com/jwijenbergh/purego"
)

// Xlib values.
const (
	xKeyPress           = 2
	xKeyRelease         = 3
	xGrabModeAsync      = 1
	xControlMask        = 1 << 2
	xLockMask           = 1 << 1
	xMod2Mask           = 1 << 4 // Num Lock, mostly
	xMod4Mask           = 1 << 6 // Super
	xBadAccess          = 10
	xCWOverrideRedirect = 1 << 9
	xShapeInput         = 2
	xShapeSet           = 0
	xPropModeReplace    = 0
	xaAtom              = 4
	xaCardinal          = 6

	xkReturn = 0xff0d
	xkTab    = 0xff09
	xkShiftL = 0xffe1
	xkH      = 0x0068
)

// The keys that must be up before dict4win types: with Ctrl held, the text
// would be shortcuts.
var modifierKeysyms = []uintptr{
	0xffe1, 0xffe2, // Shift
	0xffe3, 0xffe4, // Control
	0xffe9, 0xffea, // Alt
	0xffeb, 0xffec, // Super
	0xfe03, // AltGr
}

var (
	xOpenDisplay               func(name uintptr) uintptr
	xDefaultRootWindow         func(dpy uintptr) uintptr
	xKeysymToKeycode           func(dpy uintptr, ks uintptr) uint8
	xkbKeycodeToKeysym         func(dpy uintptr, kc uint8, group, level int32) uintptr
	xDisplayKeycodes           func(dpy uintptr, min, max *int32) int32
	xGetKeyboardMapping        func(dpy uintptr, first uint8, count int32, per *int32) *uintptr
	xChangeKeyboardMapping     func(dpy uintptr, first, per int32, syms *uintptr, n int32) int32
	xFree                      func(p *uintptr) int32
	xSync                      func(dpy uintptr, discard int32) int32
	xFlush                     func(dpy uintptr) int32
	xQueryKeymap               func(dpy uintptr, keys *[32]byte) int32
	xGrabKey                   func(dpy uintptr, kc int32, mods uint32, w uintptr, owner, pmode, kmode int32) int32
	xUngrabKey                 func(dpy uintptr, kc int32, mods uint32, w uintptr) int32
	xkbSetDetectableAutoRepeat func(dpy uintptr, detectable int32, supported *int32) int32
	xPending                   func(dpy uintptr) int32
	xNextEvent                 func(dpy uintptr, ev *[24]uint64) int32
	xSetErrorHandler           func(h uintptr) uintptr
	xInternAtom                func(dpy uintptr, name string, onlyIfExists int32) uintptr
	xChangeProperty            func(dpy, w, prop, typ uintptr, format, mode int32, data *uintptr, n int32) int32
	xChangeWindowAttributes    func(dpy, w, mask uintptr, attrs *[14]uint64) int32
	xMoveWindow                func(dpy, w uintptr, x, y int32) int32
	xRaiseWindow               func(dpy, w uintptr) int32
	xTestFakeKeyEvent          func(dpy uintptr, kc uint32, press int32, delay uintptr) int32
	xShapeCombineRectangles    func(dpy, w uintptr, kind, x, y int32, rects uintptr, n, op, ordering int32) int32
	gdkX11SurfaceGetXid        func(surface uintptr) uintptr
	gdkX11DisplayGetXdisplay   func(display uintptr) uintptr
	gdkX11DisplayGetType       func() uintptr
	gTypeCheckInstanceIsA      func(instance, typ uintptr) int32
)

var (
	xLoadOnce sync.Once
	xLoadErr  error
	xErrCode  uint8 // the last error that the error handler saw
	xErrCB    uintptr
)

// loadX11 loads the libraries; it reports why it could not.
func loadX11() error {
	xLoadOnce.Do(func() { xLoadErr = loadX11Libs() })
	return xLoadErr
}

func loadX11Libs() (err error) {
	defer func() {
		if r := recover(); r != nil { // RegisterLibFunc panics on a missing symbol
			err = fmt.Errorf("%v", r)
		}
	}()
	open := func(names ...string) (uintptr, error) {
		var last error
		for _, n := range names {
			h, err := purego.Dlopen(n, purego.RTLD_NOW|purego.RTLD_GLOBAL)
			if err == nil {
				return h, nil
			}
			last = err
		}
		return 0, last
	}
	x11, err := open("libX11.so.6", "libX11.so")
	if err != nil {
		return err
	}
	xtst, err := open("libXtst.so.6", "libXtst.so")
	if err != nil {
		return err
	}
	xext, err := open("libXext.so.6", "libXext.so")
	if err != nil {
		return err
	}
	gtk, err := open("libgtk-4.so.1", "libgtk-4.so")
	if err != nil {
		return err
	}
	gobj, err := open("libgobject-2.0.so.0", "libgobject-2.0.so")
	if err != nil {
		return err
	}
	for _, f := range []struct {
		lib  uintptr
		fn   any
		name string
	}{
		{x11, &xOpenDisplay, "XOpenDisplay"},
		{x11, &xDefaultRootWindow, "XDefaultRootWindow"},
		{x11, &xKeysymToKeycode, "XKeysymToKeycode"},
		{x11, &xkbKeycodeToKeysym, "XkbKeycodeToKeysym"},
		{x11, &xDisplayKeycodes, "XDisplayKeycodes"},
		{x11, &xGetKeyboardMapping, "XGetKeyboardMapping"},
		{x11, &xChangeKeyboardMapping, "XChangeKeyboardMapping"},
		{x11, &xFree, "XFree"},
		{x11, &xSync, "XSync"},
		{x11, &xFlush, "XFlush"},
		{x11, &xQueryKeymap, "XQueryKeymap"},
		{x11, &xGrabKey, "XGrabKey"},
		{x11, &xUngrabKey, "XUngrabKey"},
		{x11, &xkbSetDetectableAutoRepeat, "XkbSetDetectableAutoRepeat"},
		{x11, &xPending, "XPending"},
		{x11, &xNextEvent, "XNextEvent"},
		{x11, &xSetErrorHandler, "XSetErrorHandler"},
		{x11, &xInternAtom, "XInternAtom"},
		{x11, &xChangeProperty, "XChangeProperty"},
		{x11, &xChangeWindowAttributes, "XChangeWindowAttributes"},
		{x11, &xMoveWindow, "XMoveWindow"},
		{x11, &xRaiseWindow, "XRaiseWindow"},
		{xtst, &xTestFakeKeyEvent, "XTestFakeKeyEvent"},
		{xext, &xShapeCombineRectangles, "XShapeCombineRectangles"},
		{gtk, &gdkX11SurfaceGetXid, "gdk_x11_surface_get_xid"},
		{gtk, &gdkX11DisplayGetXdisplay, "gdk_x11_display_get_xdisplay"},
		{gtk, &gdkX11DisplayGetType, "gdk_x11_display_get_type"},
		{gobj, &gTypeCheckInstanceIsA, "g_type_check_instance_is_a"},
	} {
		purego.RegisterLibFunc(f.fn, f.lib, f.name)
	}
	xErrCB = purego.NewCallback(func(dpy uintptr, ev *[40]byte) uintptr {
		xErrCode = ev[32] // error_code in XErrorEvent
		return 0
	})
	return nil
}

// trap runs f with an error handler that remembers the error instead of
// ending the program, as the one of Xlib does, and returns the error code
// (0 for none). GDK has its own handler, which it gets back after.
func trap(dpy uintptr, f func()) uint8 {
	xErrCode = 0
	old := xSetErrorHandler(xErrCB)
	f()
	xSync(dpy, 0)
	xSetErrorHandler(old)
	return xErrCode
}

// keyboard is the connection of dict4win to the X server, for typing and
// the hotkey.
type keyboard struct {
	dpy      uintptr
	root     uintptr
	scratch  uint8 // a key without symbols, for the characters that no key has
	shift    uint8
	mods     []uint8 // the keys of modifierKeysyms
	hotkey   uint8   // the key code of the hotkey, when it is grabbed
	pressKey uint8   // the key code of press to type, when it is grabbed
}

// openKeyboard connects to the X server of $DISPLAY.
func openKeyboard() (*keyboard, error) {
	if os.Getenv("DISPLAY") == "" {
		return nil, fmt.Errorf("there is no X11 display (Wayland only lets the desktop itself type)")
	}
	if err := loadX11(); err != nil {
		return nil, err
	}
	dpy := xOpenDisplay(0)
	if dpy == 0 {
		return nil, fmt.Errorf("cannot connect to the X11 display %s", os.Getenv("DISPLAY"))
	}
	k := &keyboard{dpy: dpy, root: xDefaultRootWindow(dpy)}
	k.shift = xKeysymToKeycode(dpy, xkShiftL)
	for _, ks := range modifierKeysyms {
		if kc := xKeysymToKeycode(dpy, ks); kc != 0 {
			k.mods = append(k.mods, kc)
		}
	}
	k.scratch = k.findScratch()
	// A key that is held repeats as presses only, without the releases in
	// between: holding the key of press to type is one press.
	var supported int32
	xkbSetDetectableAutoRepeat(dpy, 1, &supported)
	return k, nil
}

// findScratch returns a key code that has no symbols, or 0.
func (k *keyboard) findScratch() uint8 {
	var lo, hi, per int32
	xDisplayKeycodes(k.dpy, &lo, &hi)
	n := hi - lo + 1
	if n <= 0 {
		return 0
	}
	syms := xGetKeyboardMapping(k.dpy, uint8(lo), n, &per)
	if syms == nil || per <= 0 {
		return 0
	}
	defer xFree(syms)
	all := unsafeSlice(syms, int(n*per))
	for i := n - 1; i >= 0; i-- { // from the top, where keyboards have none
		empty := true
		for j := range per {
			if all[i*per+j] != 0 {
				empty = false
				break
			}
		}
		if empty {
			return uint8(lo + i)
		}
	}
	return 0
}

// modifiersDown reports whether Shift, Ctrl, Alt, Super or AltGr is held.
func (k *keyboard) modifiersDown() bool {
	var keys [32]byte
	xQueryKeymap(k.dpy, &keys)
	for _, kc := range k.mods {
		if keys[kc/8]&(1<<(kc%8)) != 0 {
			return true
		}
	}
	return false
}

// keysymOf returns the X keysym of a character.
func keysymOf(r rune) uintptr {
	switch {
	case r == '\n':
		return xkReturn
	case r == '\t':
		return xkTab
	case r >= 0x20 && r <= 0x7e, r >= 0xa0 && r <= 0xff:
		return uintptr(r)
	default:
		return 0x01000000 | uintptr(r)
	}
}

// typeText types text in the window that has the keyboard focus. Each
// character goes as the key that makes it, with Shift when it needs it; a
// character that no key makes goes on a free key, mapped for the moment,
// as xdotool does.
func (k *keyboard) typeText(text string) {
	remapped := false
	for _, r := range text {
		if !unicode.IsPrint(r) && r != '\n' && r != '\t' {
			continue
		}
		ks := keysymOf(r)
		kc := xKeysymToKeycode(k.dpy, ks)
		shift := false
		switch {
		case kc != 0 && xkbKeycodeToKeysym(k.dpy, kc, 0, 0) == ks:
		case kc != 0 && xkbKeycodeToKeysym(k.dpy, kc, 0, 1) == ks:
			shift = true
		default:
			kc = 0
		}
		if kc == 0 {
			if k.scratch == 0 {
				continue
			}
			syms := []uintptr{ks, ks}
			xChangeKeyboardMapping(k.dpy, int32(k.scratch), 2, &syms[0], 1)
			xSync(k.dpy, 0)
			// The program that gets the key has to see the new mapping first.
			time.Sleep(25 * time.Millisecond)
			kc, remapped = k.scratch, true
		}
		if shift {
			xTestFakeKeyEvent(k.dpy, uint32(k.shift), 1, 0)
		}
		xTestFakeKeyEvent(k.dpy, uint32(kc), 1, 0)
		xTestFakeKeyEvent(k.dpy, uint32(kc), 0, 0)
		if shift {
			xTestFakeKeyEvent(k.dpy, uint32(k.shift), 0, 0)
		}
		if kc == k.scratch {
			xSync(k.dpy, 0)
			time.Sleep(25 * time.Millisecond)
		}
	}
	if remapped {
		syms := []uintptr{0, 0}
		xChangeKeyboardMapping(k.dpy, int32(k.scratch), 2, &syms[0], 1)
	}
	xSync(k.dpy, 0)
}

// The keys that press to type can use. They do nothing on their own in
// most programs, and they are on most keyboards. The same names are in
// the settings on Windows.
var pressKeys = []struct {
	name   string
	keysym uintptr
}{
	{"F8", 0xffc5},
	{"F9", 0xffc6},
	{"F10", 0xffc7},
	{"F12", 0xffc9},
	{"Pause", 0xff13},
	{"Scroll Lock", 0xff14},
	{"Menu", 0xff67},
}

const defaultPressKey = "F9"

// pressKeyOf returns the name and keysym of a key of pressKeys, or of the
// default key when there is no such key.
func pressKeyOf(name string) (string, uintptr) {
	for _, k := range pressKeys {
		if k.name == name {
			return k.name, k.keysym
		}
	}
	if name != defaultPressKey {
		return pressKeyOf(defaultPressKey)
	}
	return "", 0
}

// lockMasks are the modifiers that a grab must not depend on: Caps Lock
// and Num Lock.
var lockMasks = []uint32{0, xLockMask, xMod2Mask, xLockMask | xMod2Mask}

// grab takes a key with modifiers for dict4win, with and without Caps Lock
// and Num Lock. It returns the key code, or an error when another program
// has it.
func (k *keyboard) grab(keysym uintptr, mods uint32, name string) (uint8, error) {
	kc := xKeysymToKeycode(k.dpy, keysym)
	if kc == 0 {
		return 0, fmt.Errorf("the keyboard has no %s", name)
	}
	code := trap(k.dpy, func() {
		for _, extra := range lockMasks {
			xGrabKey(k.dpy, int32(kc), mods|extra, k.root, 0, xGrabModeAsync, xGrabModeAsync)
		}
	})
	if code != 0 {
		k.ungrab(kc, mods)
		if code == xBadAccess {
			return 0, fmt.Errorf("another program uses %s", name)
		}
		return 0, fmt.Errorf("X11 error %d", code)
	}
	return kc, nil
}

func (k *keyboard) ungrab(kc uint8, mods uint32) {
	trap(k.dpy, func() {
		for _, extra := range lockMasks {
			xUngrabKey(k.dpy, int32(kc), mods|extra, k.root)
		}
	})
}

// grabHotkey takes Ctrl+Super+H, which starts and stops typing.
func (k *keyboard) grabHotkey() error {
	kc, err := k.grab(xkH, xControlMask|xMod4Mask, hotkeyText)
	k.hotkey = kc
	return err
}

// grabPressKey takes the key of press to type, without modifiers; with
// keysym 0 it lets go of it.
func (k *keyboard) grabPressKey(keysym uintptr, name string) error {
	if k.pressKey != 0 {
		k.ungrab(k.pressKey, 0)
		k.pressKey = 0
	}
	if keysym == 0 {
		return nil
	}
	kc, err := k.grab(keysym, 0, name)
	k.pressKey = kc
	return err
}

// keyEvent is a press or release of a grabbed key.
type keyEvent struct {
	code  uint8
	press bool
}

// keyEvents reads the events of the connection. It does not wait.
func (k *keyboard) keyEvents() []keyEvent {
	var evs []keyEvent
	var ev [24]uint64 // XEvent; the key code of an XKeyEvent is at byte 84
	for xPending(k.dpy) > 0 {
		xNextEvent(k.dpy, &ev)
		switch t := uint32(ev[0]); t {
		case xKeyPress, xKeyRelease:
			evs = append(evs, keyEvent{uint8(ev[10] >> 32), t == xKeyPress})
		}
	}
	return evs
}

// x11Window is a GDK surface on X11: its display and window.
type x11Window struct{ dpy, w uintptr }

// x11Of returns the X11 window of a GDK surface; false when GDK does not
// run on X11.
func x11Of(display, surface uintptr) (x11Window, bool) {
	if loadX11() != nil || display == 0 || surface == 0 {
		return x11Window{}, false
	}
	if gTypeCheckInstanceIsA(display, gdkX11DisplayGetType()) == 0 {
		return x11Window{}, false
	}
	return x11Window{gdkX11DisplayGetXdisplay(display), gdkX11SurfaceGetXid(surface)}, true
}

// float makes a window that the window manager leaves alone: no frame, no
// focus, not in the task bar, where it is put. Clicks go through it. It must
// run before the window is mapped.
func (x x11Window) float() {
	trap(x.dpy, func() {
		var attrs [14]uint64 // XSetWindowAttributes
		attrs[11] = 1        // override_redirect
		xChangeWindowAttributes(x.dpy, x.w, xCWOverrideRedirect, &attrs)
		typ := xInternAtom(x.dpy, "_NET_WM_WINDOW_TYPE_NOTIFICATION", 0)
		xChangeProperty(x.dpy, x.w, xInternAtom(x.dpy, "_NET_WM_WINDOW_TYPE", 0), xaAtom, 32, xPropModeReplace, &typ, 1)
		xShapeCombineRectangles(x.dpy, x.w, xShapeInput, 0, 0, 0, 0, xShapeSet, 0)
	})
}

// moveToTop puts the window at x, y (pixels of the screen), above the
// others.
func (x x11Window) moveToTop(left, top int32) {
	trap(x.dpy, func() {
		xMoveWindow(x.dpy, x.w, left, top)
		xRaiseWindow(x.dpy, x.w)
	})
}
