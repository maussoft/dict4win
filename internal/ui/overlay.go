//go:build windows

package ui

// The overlay: a small window at the bottom of the screen with the words
// that are not final yet, while dict4win types what you say. It is never
// activated and clicks go through it, so the keyboard focus stays in the
// window that is typed in. windigo has no window of this kind (a top-level
// window next to the main one), so it is a plain Win32 window.

import (
	"strings"
	"syscall"
	"unsafe"

	"github.com/rodrigocfd/windigo/ui"
	"golang.org/x/sys/windows"
)

const (
	overlayClass = "dict4win overlay"

	wsPopup         = 0x80000000
	wsExTopmost     = 0x00000008
	wsExToolWindow  = 0x00000080
	wsExNoActivate  = 0x08000000
	wsExLayered     = 0x00080000
	wsExTransparent = 0x00000020

	swHide           = 0
	swShowNoActivate = 4
	swpNoActivate    = 0x0010
	hwndTopmost      = ^uintptr(0) // -1

	wmPaint         = 0x000F
	wmMouseActivate = 0x0021
	wmNcHitTest     = 0x0084
	maNoActivate    = 3
	htTransparent   = ^uintptr(0) // -1

	lwaAlpha = 0x2

	dtLeft       = 0x0000
	dtVCenter    = 0x0004
	dtSingleLine = 0x0020
	dtNoPrefix   = 0x0800
)

var procSetLayeredWindowAttributes = user32.NewProc("SetLayeredWindowAttributes")

type wndClassEx struct {
	size       uint32
	style      uint32
	wndProc    uintptr
	clsExtra   int32
	wndExtra   int32
	instance   uintptr
	icon       uintptr
	cursor     uintptr
	background uintptr
	menuName   *uint16
	className  *uint16
	iconSm     uintptr
}

type paintStruct struct {
	hdc         uintptr
	erase       int32
	rcPaint     rect
	restore     int32
	incUpdate   int32
	rgbReserved [32]byte
}

type rect struct{ left, top, right, bottom int32 }

type monitorInfo struct {
	size    uint32
	monitor rect
	work    rect
	flags   uint32
}

// overlay is the window; there is one.
type overlay struct {
	hwnd    uintptr
	text    string
	dim     bool // a state such as "Starting...", not words
	font    uintptr
	visible bool
}

var theOverlay overlay

var overlayProc = syscall.NewCallback(func(h, msg, wp, lp uintptr) uintptr {
	switch msg {
	case wmMouseActivate:
		return maNoActivate
	case wmNcHitTest:
		return htTransparent
	case wmPaint:
		theOverlay.paint(h)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(h, msg, wp, lp)
	return r
})

func (o *overlay) create() bool {
	if o.hwnd != 0 {
		return true
	}
	inst, _, _ := kernel32.NewProc("GetModuleHandleW").Call(0)
	wc := wndClassEx{wndProc: overlayProc, instance: inst, className: utf16Ptr(overlayClass), cursor: loadCursor(idcArrow)}
	wc.size = uint32(unsafe.Sizeof(wc))
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))) // fails harmlessly when it exists
	h, _, _ := procCreateWindowExW.Call(wsExTopmost|wsExToolWindow|wsExNoActivate|wsExLayered|wsExTransparent,
		uintptr(unsafe.Pointer(utf16Ptr(overlayClass))), uintptr(unsafe.Pointer(utf16Ptr(appName))),
		wsPopup, 0, 0, 0, 0, 0, 0, inst, 0)
	if h == 0 {
		return false
	}
	o.hwnd = h
	procSetLayeredWindowAttributes.Call(h, 0, 235, lwaAlpha)
	lf := messageFont()
	lf.Height = lf.Height * 5 / 4
	o.font = createFont(&lf)
	return true
}

// show shows text in the overlay, at the bottom of the screen that the
// window in front is on: words, or with dim a state. Without text it shows
// that dict4win listens.
func (o *overlay) show(text string, dim bool) {
	if !o.create() {
		return
	}
	o.text, o.dim = text, dim
	if !o.visible {
		o.place()
		procShowWindow.Call(o.hwnd, swShowNoActivate)
		o.visible = true
	}
	procInvalidateRect.Call(o.hwnd, 0, 1)
}

func (o *overlay) place() {
	fg, _, _ := procGetForegroundWindow.Call()
	mon, _, _ := procMonitorFromWindow.Call(fg, 2) // MONITOR_DEFAULTTONEAREST
	var mi monitorInfo
	mi.size = uint32(unsafe.Sizeof(mi))
	if r, _, _ := procGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi))); r == 0 {
		return
	}
	work := mi.work
	w := min(int32(ui.DpiX(640)), work.right-work.left-int32(ui.DpiX(40)))
	h := int32(ui.DpiY(44))
	x := work.left + (work.right-work.left-w)/2
	y := work.bottom - h - int32(ui.DpiY(24))
	procSetWindowPos.Call(o.hwnd, hwndTopmost, uintptr(x), uintptr(y), uintptr(w), uintptr(h), swpNoActivate)
}

func (o *overlay) hide() {
	if o.visible {
		procShowWindow.Call(o.hwnd, swHide)
		o.visible = false
	}
}

func (o *overlay) destroy() {
	if o.hwnd != 0 {
		procDestroyWindow.Call(o.hwnd)
		o.hwnd, o.visible = 0, false
	}
	deleteObject(o.font)
	o.font = 0
}

func (o *overlay) paint(h uintptr) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(h, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer procEndPaint.Call(h, uintptr(unsafe.Pointer(&ps)))
	bg, fg, dim := uint32(0x00F3F3F3), uint32(0x001A1A1A), uint32(0x00707070)
	if darkMode {
		bg, fg, dim = 0x00202020, 0x00FFFFFF, 0x00A0A0A0
	}
	var rc rect
	procGetClientRect.Call(h, uintptr(unsafe.Pointer(&rc)))
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), solidBrush(bg))
	old, _, _ := procSelectObject.Call(hdc, o.font)
	defer procSelectObject.Call(hdc, old)
	procSetBkMode.Call(hdc, 1) // TRANSPARENT

	pad := int32(ui.DpiX(16))
	// A red dot: dict4win is listening.
	dot := int32(ui.DpiX(10))
	cy := (rc.bottom - rc.top) / 2
	dr := rect{pad, cy - dot/2, pad + dot, cy + dot/2}
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&dr)), solidBrush(0x002F2FD1))

	text, color := o.text, fg
	if text == "" {
		text = "Listening..."
	}
	if text != o.text || o.dim {
		color = dim
	}
	tr := rect{pad + dot + pad/2, 0, rc.right - pad, rc.bottom}
	text = fitEnd(hdc, text, tr.right-tr.left)
	procSetTextColor.Call(hdc, uintptr(color))
	u, _ := windows.UTF16FromString(text)
	procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), ^uintptr(0), uintptr(unsafe.Pointer(&tr)), dtLeft|dtVCenter|dtSingleLine|dtNoPrefix)
}

// fitEnd shortens text from the start, at a word, until it fits in width:
// the newest words are at the end.
func fitEnd(hdc uintptr, text string, width int32) string {
	for textWidth(hdc, text) > width {
		i := strings.IndexByte(strings.TrimPrefix(text, "… "), ' ')
		if i < 0 {
			return text
		}
		text = "… " + strings.TrimPrefix(text, "… ")[i+1:]
	}
	return text
}
