//go:build windows

package ui

// The About window, laid out like the one of the other programs of the
// series: the logo on the left; on the right the name, the version, a
// one-line description, the speech engine, the author's copyright, the
// licence and a link to the project. No buttons: Esc, Enter or the window's
// close button close it.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/maussoft/dict4win/internal/startup"
	"github.com/maussoft/dict4win/internal/update"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
	"golang.org/x/sys/windows"
)

func inRect(rc win.RECT, pt win.POINT) bool {
	return pt.X >= rc.Left && pt.X < rc.Right && pt.Y >= rc.Top && pt.Y < rc.Bottom
}

func (a *App) showAbout() {
	wnd := newModal(a.owner(), ui.OptsModal().Title("About "+appName).Size(ui.Dpi(460, 212)), 0)
	x, w := 124, 320
	text := func(t string, y, h int) *ui.Static { return label(wnd, t, x, y, w, h, 0) }
	ver := "Version " + a.version
	if !update.IsRelease(a.version) {
		ver = "Development build (" + a.version + ")"
	}
	title := text(appName, 20, 34)
	text(ver, 58, 20)
	text("Speech to text in the notification area.", 86, 20)
	text("Speech recognition: "+a.engine.About()+".", 108, 20)
	text(fmt.Sprintf("© %d %s (author: Maurits van der Schee)", max(time.Now().Year(), 2026), author), 136, 20)
	text("Released under the MIT License.", 158, 20)

	wnd.On().WmCommandAccelMenu(uint16(co.ID_OK), func() { closeModal(wnd) })     // Enter
	wnd.On().WmCommandAccelMenu(uint16(co.ID_CANCEL), func() { closeModal(wnd) }) // Esc

	msg := messageFont()
	normal := createFont(&msg)
	big := msg
	big.Height = big.Height * 2
	big.Weight = 600
	titleFont := createFont(&big)
	iconSize := ui.DpiX(72)
	hInst, _ := a.wnd.Hwnd().HInstance()
	icon := loadIconScaledDown(uintptr(hInst), iconApp, iconSize)

	wnd.On().WmCreate(func(_ ui.WmCreate) int {
		for _, c := range wnd.Hwnd().EnumChildWindows() {
			c.SendMessage(co.WM_SETFONT, win.WPARAM(normal), 1)
		}
		title.Hwnd().SendMessage(co.WM_SETFONT, win.WPARAM(titleFont), 1)
		return 0
	})
	// The link is painted by the window itself, in the accent colour.
	var linkRect win.RECT
	wnd.On().WmPaint(func() {
		var ps win.PAINTSTRUCT
		hdcW, err := wnd.Hwnd().BeginPaint(&ps)
		if err != nil {
			return
		}
		defer wnd.Hwnd().EndPaint(&ps)
		hdc := uintptr(hdcW)
		if icon != 0 {
			procDrawIconEx.Call(hdc, uintptr(ui.DpiX(26)), uintptr(ui.DpiY(24)), icon, uintptr(iconSize), uintptr(iconSize), 0, 0, 3) // DI_NORMAL
		}
		old, _, _ := procSelectObject.Call(hdc, normal)
		left, top := int32(ui.DpiX(x)), int32(ui.DpiY(180))
		linkRect = win.RECT{Left: left, Top: top, Right: left + textWidth(hdc, repoURL), Bottom: top + int32(ui.DpiY(20))}
		procSetBkMode.Call(hdc, 1)
		procSetTextColor.Call(hdc, uintptr(colors.accent))
		u, _ := syscall.UTF16FromString(repoURL)
		r := linkRect
		procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), ^uintptr(0), uintptr(unsafe.Pointer(&r)), 0x0020|0x0800) // DT_SINGLELINE|DT_NOPREFIX
		procSelectObject.Call(hdc, old)
	})
	wnd.On().WmSetCursor(func(p ui.WmSetCursor) bool {
		if p.Hwnd() != wnd.Hwnd() || p.Raw.LParam.LoWord() != 1 { // not our client area
			return wnd.Hwnd().DefWindowProc(co.WM_SETCURSOR, p.Raw.WParam, p.Raw.LParam) != 0
		}
		pt, err := win.GetCursorPos()
		if err == nil {
			wnd.Hwnd().ScreenToClientPt(&pt)
		}
		if err == nil && inRect(linkRect, pt) {
			procSetCursor.Call(loadCursor(idcHand))
		} else {
			procSetCursor.Call(loadCursor(idcArrow))
		}
		return true
	})
	wnd.On().WmLButtonUp(func(p ui.WmMouse) {
		if inRect(linkRect, p.Pos()) {
			openUnelevated(repoURL)
		}
	})
	a.showModal(wnd)

	if icon != 0 {
		procDestroyIcon.Call(icon)
	}
	deleteObject(normal)
	deleteObject(titleFont)
}

// installed reports whether this is the copy that the MSI installed, in
// Program Files\dict4win, and not a portable exe.
func installed() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	for _, name := range []string{"ProgramW6432", "ProgramFiles"} {
		if base := os.Getenv(name); base != "" &&
			strings.EqualFold(filepath.Clean(filepath.Dir(exe)), filepath.Join(base, appName)) {
			return true
		}
	}
	return false
}

// checkForUpdates runs from the menu; see updatecheck.go.
func (a *App) checkForUpdates() {
	h := a.hooks()
	h.note = "Meeting notes that are being taken are saved first."
	checkUpdates(h)
}

// updateFolder makes a new folder for the installer of an update. dict4win
// runs as administrator and so does the installer that it starts: the
// folder is in the temporary folder of Windows, where a program without
// those rights cannot change the files of another. The folders of earlier
// updates are removed.
func updateFolder() (string, error) {
	root, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		return "", err
	}
	temp := filepath.Join(root, "Temp")
	if old, err := filepath.Glob(filepath.Join(temp, appName+"-update-*")); err == nil {
		for _, dir := range old {
			os.RemoveAll(dir)
		}
	}
	return os.MkdirTemp(temp, appName+"-update-")
}

// startsAtSignIn reports whether Windows starts dict4win when a user signs
// in. Asking Windows takes a moment, so the answer is kept.
func (a *App) startsAtSignIn() bool {
	if a.autostart == 0 {
		a.autostart = 1
		if startup.Enabled() {
			a.autostart = 2
		}
	}
	return a.autostart == 2
}

func (a *App) setAutostart(on bool) {
	var err error
	if on {
		var exe string
		if exe, err = os.Executable(); err == nil {
			err = startup.Enable(exe)
		}
	} else {
		err = startup.Disable()
	}
	if err != nil {
		a.failed("Could not change the start of "+appName+" in Windows.", err)
		a.autostart = 0
		return
	}
	a.autostart = 1 + int(boolArg(on))
}

func (a *App) toggleAutostart() {
	on := !a.startsAtSignIn()
	if on && !installed() {
		exe, _ := os.Executable()
		text := "Windows will start this copy of " + appName + " with the rights of an administrator when you sign in:\n\n" + exe +
			"\n\nKeep it in a folder that only administrators can change, such as Program Files. Somebody who can replace the file would get those rights."
		if a.msgBox(text, co.MB_OKCANCEL|co.MB_ICONEXCLAMATION) != co.ID_OK {
			return
		}
	}
	a.setAutostart(on)
}
