//go:build windows

package ui

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/maussoft/dict4win/internal/config"
	"github.com/maussoft/dict4win/internal/speech"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
	"golang.org/x/sys/windows"
)

const (
	appName   = "dict4win"
	className = "dict4win"
	repoURL   = "https://github.com/maussoft/dict4win"
	author    = "Maussoft B.V."

	// showMessage asks the dict4win that runs to show itself, from a
	// second one that starts.
	showMessage = "dict4win-show"

	// The icons, RT_GROUP_ICON in winres/winres.json.
	iconApp   = 1 // a blue microphone: the program, and in the tray "typing"
	iconIdle  = 2 // a grey microphone: not listening
	iconNotes = 3 // a red microphone: taking meeting notes

	wmTray = co.WM_APP + 1 // from the tray icon
	wmRun  = co.WM_APP + 2 // run what post queued

	timerType  = 1 // type what waits
	timerTray  = 2 // try again to add the tray icon
	timerClock = 3 // the time in the tooltip while taking notes

	hotkeyType = 1
	// The hotkey that starts and stops typing: Ctrl+Win+H, next to Win+H
	// of the dictation of Windows.
	hotkeyText = "Ctrl+Win+H"
	modControl = 0x0002
	modWin     = 0x0008
	modNoRepet = 0x4000
)

// Messages that windigo has no names for.
const (
	wmLButtonUp   = 0x0202
	wmRButtonUp   = 0x0205
	wmContextMenu = 0x007B
)

// mode is what dict4win does.
type mode int

const (
	modeOff    mode = iota
	modeTyping      // types what you say in the active window
	modeNotes       // writes what you and the others in a call say to a file
)

// Menu commands.
const (
	cmdType uint16 = 100 + iota
	cmdNotes
	cmdLanguage
	cmdOpenNotes
	cmdNotesFolder
	cmdLowCPU
	cmdAutostart
	cmdUpdate
	cmdAbout
	cmdQuit
	cmdPress
	cmdPressKey // and the ones after it, one for each of pressKeys
)

// App is the program: the tray icon and what it starts.
type App struct {
	wnd     *ui.Main // hidden, receives the messages
	version string
	cfg     *config.Settings
	cfgDir  string
	engine  speech.Engine
	opts    Options

	// What other goroutines need to reach the window.
	hwnd    atomic.Uintptr
	queueMu sync.Mutex
	queue   []func()

	tray tray

	// The dialogs that are open, the innermost last, and how many things
	// are open at all that the user has to answer first.
	modals   []*ui.Modal
	blocked  int
	menuOpen bool

	autostart int  // 0 not known, 1 off, 2 on
	hotkey    bool // the hotkey is registered
	pressKey  bool // the key of press to type is registered

	listen listening
}

// Options are the command line arguments.
type Options struct {
	// Autostart tells that Windows started the program when the user
	// signed in.
	Autostart bool
}

// Run shows the tray icon. It returns the exit code when the user quits.
func Run(version string, opts Options) int {
	a := &App{version: version, opts: opts}
	var first bool
	a.cfgDir, _ = config.Dir()
	a.cfg, first = config.Load(a.cfgDir)
	e, err := speech.Get(a.cfg.Engine)
	if err != nil {
		a.cfg.Engine = config.Default().Engine
		if e, err = speech.Get(a.cfg.Engine); err != nil {
			win.HWND(0).MessageBox(err.Error(), appName, co.MB_ICONERROR)
			return 1
		}
	}
	a.engine = e
	if _, ok := speech.Find(e, a.cfg.Language); !ok {
		// The language of Windows, else English.
		l, ok := speech.Match(e, userLocale())
		if !ok {
			l, _ = speech.Find(e, "en")
		}
		a.cfg.Language = l.Code
	}
	initTheme()
	a.wnd = ui.NewMain(ui.OptsMain().
		Title(appName).
		ClassName(className).
		ClassIconId(iconApp).
		Style(co.WS_POPUP).
		ExStyle(co.WS_EX_TOOLWINDOW).
		Size(0, 0).
		CmdShow(co.SW_HIDE))
	a.events(first)
	return a.wnd.RunAsMain()
}

// ShowRunning reports whether dict4win runs already, and when show is set
// asks it to show where it is.
func ShowRunning(show bool) bool {
	h, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(utf16Ptr(className))), 0)
	if h == 0 {
		return false
	}
	if show {
		// The other one runs as administrator and this one may not: it
		// cannot be put in front from here, but it may do so itself.
		var pid uint32
		procGetWindowThreadProcessId.Call(h, uintptr(unsafe.Pointer(&pid)))
		procAllowSetForegroundWindow.Call(uintptr(pid))
		if msg, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(utf16Ptr(showMessage)))); msg != 0 {
			procPostMessageW.Call(h, msg, 0, 0)
		}
	}
	return true
}

// post runs a function on the thread of the window, later. It is how the
// goroutines that listen reach the user interface.
func (a *App) post(fn func()) {
	a.queueMu.Lock()
	a.queue = append(a.queue, fn)
	a.queueMu.Unlock()
	if h := win.HWND(a.hwnd.Load()); h != 0 {
		h.PostMessage(wmRun, 0, 0)
	}
}

func (a *App) runQueue() {
	for {
		a.queueMu.Lock()
		if len(a.queue) == 0 {
			a.queueMu.Unlock()
			return
		}
		fn := a.queue[0]
		a.queue = a.queue[1:]
		a.queueMu.Unlock()
		fn()
	}
}

func (a *App) events(first bool) {
	on := a.wnd.On()
	on.WmCreate(func(_ ui.WmCreate) int {
		h := a.wnd.Hwnd()
		a.hwnd.Store(uintptr(h))
		allowDark(h) // for the menu
		a.tray.load(h)
		r, _, _ := procRegisterHotKey.Call(uintptr(h), hotkeyType, modControl|modWin|modNoRepet, 'H')
		a.hotkey = r != 0
		if err := a.registerPressKey(); err != nil {
			slog.Warn("press to type", "err", err)
			a.cfg.PressToType = false
		}
		a.refresh()
		if first {
			a.saveSettings() // from now on it is not the first run
			text := "Click the microphone in the notification area to type what you say or to take meeting notes."
			if a.hotkey {
				text = "Press " + hotkeyText + " to type what you say in any window, and again to stop. Click the microphone in the notification area for meeting notes."
			}
			if installed() && !a.startsAtSignIn() {
				a.setAutostart(true)
				text += " " + appName + " starts when you sign in; switch that off in its menu."
			}
			a.tray.balloon(appName+" is running", text)
		}
		a.runQueue()
		return 0
	})
	on.Wm(wmRun, func(ui.Wm) uintptr {
		a.runQueue()
		return 0
	})
	on.Wm(wmTray, func(p ui.Wm) uintptr {
		switch uint32(p.LParam) & 0xffff {
		case wmLButtonUp, wmRButtonUp, wmContextMenu:
			a.showMenu()
		}
		return 0
	})
	on.WmHotKey(func(p ui.WmHotKey) {
		switch p.HotKey() {
		case hotkeyType:
			a.toggle(modeTyping)
		case hotkeyPress:
			if a.blocked == 0 {
				a.pressToggle()
			}
		}
	})
	// Explorer started again, and its taskbar lost the icons.
	if created, err := win.RegisterWindowMessage("TaskbarCreated"); err == nil {
		on.Wm(created, func(ui.Wm) uintptr {
			a.tray.added = false
			a.refresh()
			return 0
		})
	}
	// A second dict4win started.
	if show, err := win.RegisterWindowMessage(showMessage); err == nil {
		on.Wm(show, func(ui.Wm) uintptr {
			a.tray.balloon(appName+" is running", "Its icon, a microphone, is in the notification area of the taskbar.")
			return 0
		})
	}
	on.WmTimer(timerType, func() {
		if !a.listen.typer.flush() {
			a.wnd.Hwnd().KillTimer(timerType)
		}
	})
	on.WmTimer(timerTray, func() {
		a.wnd.Hwnd().KillTimer(timerTray)
		a.refresh()
	})
	on.WmTimer(timerClock, func() { a.refresh() })

	on.Wm(co.WM_QUERYENDSESSION, func(ui.Wm) uintptr { return 1 })
	on.Wm(co.WM_ENDSESSION, func(p ui.Wm) uintptr {
		if p.WParam != 0 {
			// The session ends, or an installer asks the program to close
			// so that it can replace it. The notes so far are on disk.
			a.abandonListening()
			a.wnd.Hwnd().DestroyWindow()
		}
		return 0
	})

	for _, msg := range []co.WM{wmSettingChange, co.WM_SYSCOLORCHANGE, co.WM_THEMECHANGED} {
		on.Wm(msg, func(p ui.Wm) uintptr {
			if loadTheme() {
				allowDark(a.wnd.Hwnd())
			}
			return a.wnd.Hwnd().DefWindowProc(p.Msg, p.WParam, p.LParam)
		})
	}

	on.WmDestroy(func() {
		h := a.wnd.Hwnd()
		if a.hotkey {
			procUnregisterHotKey.Call(uintptr(h), hotkeyType)
		}
		if a.pressKey {
			procUnregisterHotKey.Call(uintptr(h), hotkeyPress)
		}
		a.abandonListening()
		theOverlay.destroy()
		a.tray.remove()
		a.hwnd.Store(0)
	})
}

func (a *App) saveSettings() {
	if err := a.cfg.Save(a.cfgDir); err != nil {
		a.msgBox("Could not save the settings.\n\n"+err.Error(), co.MB_ICONEXCLAMATION)
	}
}

func (a *App) language() speech.Language {
	l, _ := speech.Find(a.engine, a.cfg.Language)
	return l
}

// refresh shows the state in the tray icon.
func (a *App) refresh() {
	h := win.HWND(a.hwnd.Load())
	if h == 0 {
		return
	}
	l := a.language().Name
	var tip string
	switch s := &a.listen; {
	case s.stopping:
		tip = appName + ": finishing..."
	case s.starting:
		tip = appName + ": starting..."
	case s.mode == modeTyping && s.press:
		tip = appName + ": typing what you say in " + l + "\n" + a.pressKeyName() + " ends it with Enter"
	case s.mode == modeTyping:
		tip = appName + ": typing what you say in " + l
		if a.hotkey {
			tip += "\n" + hotkeyText + " stops"
		}
	case s.mode == modeNotes:
		tip = fmt.Sprintf("%s: taking meeting notes in %s\nsince %s (%s)", appName, l,
			s.since.Format("15:04"), time.Since(s.since).Truncate(time.Minute))
	default:
		tip = appName + ": not listening"
		if a.cfg.PressToType {
			tip += "\n" + a.pressKeyName() + " types what you say"
		} else if a.hotkey {
			tip += "\n" + hotkeyText + " types what you say"
		}
	}
	if !a.tray.show(a.listen.mode, tip) {
		h.SetTimer(timerTray, 2000) // the taskbar is not there yet
	}
}

// menuText makes a text safe for a menu, where & underlines a letter.
func menuText(s string) string { return strings.ReplaceAll(s, "&", "&&") }

// showMenu shows the menu of the tray icon and runs what was chosen.
func (a *App) showMenu() {
	h := a.wnd.Hwnd()
	if a.blocked > 0 { // a dialog is open: show that instead
		h.GetLastActivePopup().SetForegroundWindow()
		return
	}
	if a.menuOpen {
		return
	}
	menu, err := win.CreatePopupMenu()
	if err != nil {
		return
	}
	defer menu.DestroyMenu()
	item := func(id uint16, text string, enabled, checked bool) {
		flags := uintptr(mfString)
		if !enabled {
			flags |= mfGrayed
		}
		if checked {
			flags |= mfChecked
		}
		appendMenu(menu, flags, uintptr(id), text)
	}
	s := &a.listen
	idle := !s.busy()
	typeText := "&Type what I say"
	if a.hotkey {
		typeText += "\t" + hotkeyText
	}
	item(cmdType, typeText, !s.stopping, s.mode == modeTyping)
	item(cmdNotes, "Take &meeting notes", !s.stopping, s.mode == modeNotes)
	pressText := "&Press to type"
	if a.cfg.PressToType {
		pressText += "\t" + a.pressKeyName()
	}
	item(cmdPress, pressText, idle, a.cfg.PressToType)
	appendMenu(menu, mfSeparator, 0, "")
	item(cmdLanguage, "&Language: "+menuText(a.language().Name)+"...", idle, false)
	item(cmdOpenNotes, "&Open the meeting notes", true, false)
	item(cmdNotesFolder, "Meeting notes &folder...", idle, false)
	if keys, err := win.CreatePopupMenu(); err == nil { // destroyed with menu
		for i, k := range pressKeys {
			flags := uintptr(mfString)
			if k.name == a.pressKeyName() {
				flags |= mfChecked
			}
			appendMenu(keys, flags, uintptr(cmdPressKey)+uintptr(i), k.name)
		}
		flags := uintptr(mfPopup)
		if !idle {
			flags |= mfGrayed
		}
		appendMenu(menu, flags, uintptr(keys), "&Key for press to type: "+a.pressKeyName())
	}
	appendMenu(menu, mfSeparator, 0, "")
	item(cmdLowCPU, "Use less &CPU", idle, a.cfg.LowCPU)
	item(cmdAutostart, "&Start when I sign in", true, a.startsAtSignIn())
	item(cmdUpdate, "&Check for updates...", idle, false)
	item(cmdAbout, "A&bout "+appName, true, false)
	appendMenu(menu, mfSeparator, 0, "")
	item(cmdQuit, "&Quit", true, false)

	// The window has to be in the foreground, or the menu does not close
	// when the user clicks next to it.
	pt, _ := win.GetCursorPos()
	h.SetForegroundWindow()
	a.menuOpen = true
	id, _ := menu.TrackPopupMenu(co.TPM_RETURNCMD|co.TPM_RIGHTBUTTON, int(pt.X), int(pt.Y), h)
	a.menuOpen = false
	h.PostMessage(co.WM_NULL, 0, 0)
	a.command(uint16(id))
}

func (a *App) command(id uint16) {
	slog.Debug("menu", "id", id)
	switch id {
	case cmdType:
		a.toggle(modeTyping)
	case cmdNotes:
		a.toggle(modeNotes)
	case cmdLanguage:
		a.chooseLanguage()
	case cmdOpenNotes:
		dir := a.notesFolder()
		os.MkdirAll(dir, 0o755)
		openUnelevated(dir)
	case cmdNotesFolder:
		a.chooseNotesFolder()
	case cmdLowCPU:
		a.cfg.LowCPU = !a.cfg.LowCPU
		a.saveSettings()
	case cmdAutostart:
		a.toggleAutostart()
	case cmdUpdate:
		a.checkForUpdates()
	case cmdAbout:
		a.showAbout()
	case cmdQuit:
		a.quit()
	case cmdPress:
		a.togglePressToType()
	default:
		if i := int(id) - int(cmdPressKey); i >= 0 && i < len(pressKeys) {
			a.setPressKey(pressKeys[i].name)
		}
	}
}

// quit ends dict4win. Meeting notes that are being taken get the words so
// far: the last pass of the recognizer is not waited for.
func (a *App) quit() {
	if a.listen.mode == modeNotes && !a.listen.stopping {
		if a.msgBox("dict4win is taking meeting notes. Stop and quit?", co.MB_OKCANCEL|co.MB_ICONQUESTION) != co.ID_OK {
			return
		}
	}
	a.wnd.Hwnd().DestroyWindow()
}

// notesFolder is where meeting notes go.
func (a *App) notesFolder() string {
	if a.cfg.NotesFolder != "" {
		return a.cfg.NotesFolder
	}
	docs, err := windows.KnownFolderPath(windows.FOLDERID_Documents, 0)
	if err != nil {
		home, _ := os.UserHomeDir()
		docs = filepath.Join(home, "Documents")
	}
	return filepath.Join(docs, "Meeting notes")
}

// openUnelevated opens a file or folder in the program that Windows has
// for it. dict4win runs as administrator, and a program it starts would
// too; Explorer hands the file to the shell of the user instead, which
// opens it without those rights.
func openUnelevated(path string) {
	dir, err := windows.GetWindowsDirectory()
	if err != nil {
		return
	}
	verb, _ := windows.UTF16PtrFromString("open")
	exe, _ := windows.UTF16PtrFromString(filepath.Join(dir, "explorer.exe"))
	arg, _ := windows.UTF16PtrFromString(`"` + path + `"`)
	windows.ShellExecute(0, verb, exe, arg, nil, windows.SW_SHOWNORMAL)
}

func (a *App) failed(text string, err error) {
	if err != nil && !errors.Is(err, errCancelled) {
		text += "\n\n" + err.Error()
	}
	a.msgBox(text, co.MB_ICONEXCLAMATION)
}
