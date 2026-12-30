//go:build linux

// Package gtkui is dict4win on Linux: an icon in
// the tray of the desktop (a StatusNotifierItem on D-Bus) that types what
// you say in the active window, or takes meeting notes. Its dialogs are GTK
// 4; typing, the hotkey and the overlay use X11 (x11.go).
//
// All of it runs on the thread of GTK. The goroutines that listen, and the
// tray, reach it through post.
package gtkui

import (
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"fyne.io/systray"
	"github.com/jwijenbergh/puregotk/v4/gdk"
	"github.com/jwijenbergh/puregotk/v4/glib"
	"github.com/jwijenbergh/puregotk/v4/gtk"
	"github.com/maussoft/dict4win/internal/config"
	"github.com/maussoft/dict4win/internal/speech"
)

const (
	appName = "dict4win"
	repoURL = "https://github.com/maussoft/dict4win"
	author  = "Maussoft B.V."

	// The hotkey that starts and stops typing.
	hotkeyText = "Ctrl+Super+H"
)

// The icons of the tray: a grey microphone when it does not listen, blue
// while it types, red while it takes notes.
var (
	//go:embed icons/idle.png
	iconIdle []byte
	//go:embed icons/icon.png
	iconTyping []byte
	//go:embed icons/notes.png
	iconNotes []byte
)

// mode is what dict4win does.
type mode int

const (
	modeOff    mode = iota
	modeTyping      // types what you say in the active window
	modeNotes       // writes what you and the others in a call say to a file
)

// App is the program: the tray icon and what it starts.
type App struct {
	version string
	cfg     *config.Settings
	cfgDir  string
	engine  speech.Engine
	opts    Options

	loop     *glib.MainLoop
	quitting bool

	queueMu sync.Mutex
	queue   []func()
	onPost  glib.SourceFunc
	onTimer glib.SourceFunc

	menu    menu
	kbd     *keyboard // nil without X11
	kbdErr  error
	hotkey  bool
	overlay *overlay

	// pressDown tells that the key of press to type is held: it repeats.
	pressDown bool

	// How many dialogs are open: the menu waits for them.
	blocked int

	listen   listening
	lastTick time.Time
}

// Options are the command line arguments.
type Options struct {
	// Autostart tells that the desktop started the program at sign in.
	Autostart bool
}

// menu is the menu of the tray icon.
type menu struct {
	typing, notes, language, openNotes, notesFolder, lowCPU, autostart, update, about, quit *systray.MenuItem
	press, pressKey                                                                         *systray.MenuItem
	pressKeys                                                                               []*systray.MenuItem // under pressKey, as pressKeys of x11.go
}

// Run shows the tray icon. It returns the exit code when the user quits.
func Run(version string, opts Options) int {
	a := &App{version: version, opts: opts}
	unlock, err := singleInstance()
	if err != nil {
		fmt.Fprintln(os.Stderr, appName+":", err)
		notify(appName+" is running", "Its icon, a microphone, is in the tray of the panel.")
		return 0
	}
	defer unlock()

	var first bool
	a.cfgDir, _ = config.Dir()
	a.cfg, first = config.Load(a.cfgDir)
	e, err := speech.Get(a.cfg.Engine)
	if err != nil {
		a.cfg.Engine = config.Default().Engine
		if e, err = speech.Get(a.cfg.Engine); err != nil {
			fmt.Fprintln(os.Stderr, appName+":", err)
			return 1
		}
	}
	a.engine = e
	if _, ok := speech.Find(e, a.cfg.Language); !ok {
		// The language of the desktop, else English.
		l, ok := speech.Match(e, userLocale())
		if !ok {
			l, _ = speech.Find(e, "en")
		}
		a.cfg.Language = l.Code
	}

	// On Wayland with XWayland, the dialogs and the overlay use X11 too, as
	// typing and the hotkey can only use X11.
	if os.Getenv("DISPLAY") != "" && os.Getenv("GDK_BACKEND") == "" {
		os.Setenv("GDK_BACKEND", "x11")
	}
	glib.SetPrgname(appName)
	glib.SetApplicationName(appName)
	if !gtk.InitCheck() {
		fmt.Fprintln(os.Stderr, appName+": there is no display to show dialogs on")
		return 1
	}
	gtk.WindowSetDefaultIconName(appName)
	loadStyle()
	a.loop = glib.NewMainLoop(glib.MainContextDefault(), false)
	a.onPost = func(uintptr) bool {
		a.runQueue()
		return false
	}
	a.onTimer = func(uintptr) bool {
		a.tick()
		return true
	}

	if a.kbd, a.kbdErr = openKeyboard(); a.kbdErr == nil {
		if err := a.kbd.grabHotkey(); err != nil {
			slog.Warn("hotkey", "err", err)
		} else {
			a.hotkey = true
		}
		if a.cfg.PressToType {
			if err := a.grabPressKey(); err != nil {
				slog.Warn("press to type", "err", err)
				a.cfg.PressToType = false
			}
		}
		a.overlay = newOverlay()
	} else {
		slog.Warn("typing", "err", a.kbdErr)
	}
	// The hotkey, typing that waits for the keys to go up, and the clock in
	// the tooltip.
	glib.TimeoutAddFull(0, 50, &a.onTimer, 0, nil)

	start, end := systray.RunWithExternalLoop(func() { a.post(a.trayReady) }, nil)
	start()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-stop
		signal.Stop(stop) // the next one ends the program
		a.post(func() { a.exit() })
	}()

	if first {
		a.saveSettings() // from now on it is not the first run
		text := "Click the microphone in the tray to type what you say or to take meeting notes."
		if a.hotkey {
			text = "Press " + hotkeyText + " to type what you say in any window, and again to stop. Click the microphone in the tray for meeting notes."
		}
		notify(appName+" is running", text)
	}
	a.loop.Run()

	a.abandonListening()
	if a.overlay != nil {
		a.overlay.destroy()
	}
	a.listen.models.Close()
	end()
	return 0
}

// post runs a function on the thread of GTK, later.
func (a *App) post(fn func()) {
	a.queueMu.Lock()
	a.queue = append(a.queue, fn)
	first := len(a.queue) == 1
	a.queueMu.Unlock()
	if first {
		glib.IdleAddFull(0, &a.onPost, 0, nil)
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
		if !a.quitting {
			fn()
		}
	}
}

// tick runs every 50 ms.
func (a *App) tick() {
	if a.kbd != nil {
		for _, ev := range a.kbd.keyEvents() {
			switch {
			case ev.code == a.kbd.hotkey && ev.press:
				if a.blocked == 0 {
					a.toggle(modeTyping)
				}
			case ev.code == a.kbd.pressKey && ev.press:
				if !a.pressDown { // the key repeats while it is held
					a.pressDown = true
					if a.blocked == 0 {
						a.pressToggle()
					}
				}
			case ev.code == a.kbd.pressKey:
				a.pressDown = false
			}
		}
		if a.listen.mode == modeTyping || a.listen.text.Pending() != "" {
			a.flushTyping()
		}
	}
	if a.listen.mode == modeNotes && time.Since(a.lastTick) > 20*time.Second {
		a.refresh() // the time in the tooltip
	}
}

// trayReady makes the menu, once the tray icon is there.
func (a *App) trayReady() {
	systray.SetTitle(appName)
	m := &a.menu
	m.typing = systray.AddMenuItemCheckbox("Type what I say", "", false)
	m.notes = systray.AddMenuItemCheckbox("Take meeting notes", "", false)
	m.press = systray.AddMenuItemCheckbox("Press to type", "", false)
	systray.AddSeparator()
	m.language = systray.AddMenuItem("Language", "")
	m.openNotes = systray.AddMenuItem("Open the meeting notes", "")
	m.notesFolder = systray.AddMenuItem("Meeting notes folder...", "")
	systray.AddSeparator()
	m.pressKey = systray.AddMenuItem("Key for press to type", "")
	for _, k := range pressKeys {
		m.pressKeys = append(m.pressKeys, m.pressKey.AddSubMenuItemCheckbox(k.name, "", false))
	}
	m.lowCPU = systray.AddMenuItemCheckbox("Use less CPU", "", a.cfg.LowCPU)
	m.autostart = systray.AddMenuItemCheckbox("Start when I sign in", "", startsAtSignIn())
	m.update = systray.AddMenuItem("Check for updates...", "")
	m.about = systray.AddMenuItem("About "+appName, "")
	systray.AddSeparator()
	m.quit = systray.AddMenuItem("Quit", "")
	actions := map[*systray.MenuItem]func(){
		m.typing:      func() { a.toggle(modeTyping) },
		m.press:       a.togglePressToType,
		m.notes:       func() { a.toggle(modeNotes) },
		m.language:    a.chooseLanguage,
		m.openNotes:   a.openNotes,
		m.notesFolder: a.chooseNotesFolder,
		m.lowCPU:      a.toggleLowCPU,
		m.autostart:   a.toggleAutostart,
		m.update:      func() { openURL(repoURL + "/releases/latest") },
		m.about:       a.showAbout,
		m.quit:        a.quit,
	}
	for i, item := range m.pressKeys {
		actions[item] = func() { a.setPressKey(pressKeys[i].name) }
	}
	for item, f := range actions {
		go func() {
			for range item.ClickedCh {
				a.post(func() {
					if a.blocked > 0 && item != m.quit {
						presentDialogs()
						return
					}
					f()
				})
			}
		}()
	}
	a.refresh()
}

func (a *App) saveSettings() {
	if err := a.cfg.Save(a.cfgDir); err != nil {
		a.failed("Could not save the settings.", err)
	}
}

func (a *App) language() speech.Language {
	l, _ := speech.Find(a.engine, a.cfg.Language)
	return l
}

// refresh shows the state in the tray icon and its menu.
func (a *App) refresh() {
	a.lastTick = time.Now()
	l := a.language().Name
	s := &a.listen
	var tip string
	icon := iconIdle
	switch {
	case s.stopping:
		tip = "finishing..."
	case s.starting:
		tip = "starting..."
	case s.mode == modeTyping && s.press:
		tip = "typing what you say in " + l + "; " + a.pressKeyName() + " ends it with Enter"
	case s.mode == modeTyping:
		tip = "typing what you say in " + l
		if a.hotkey {
			tip += "; " + hotkeyText + " stops"
		}
	case s.mode == modeNotes:
		tip = fmt.Sprintf("taking meeting notes in %s since %s (%s)", l,
			s.since.Format("15:04"), time.Since(s.since).Truncate(time.Minute))
	default:
		tip = "not listening"
		if a.cfg.PressToType {
			tip += "; " + a.pressKeyName() + " types what you say"
		} else if a.hotkey {
			tip += "; " + hotkeyText + " types what you say"
		}
	}
	switch s.mode {
	case modeTyping:
		icon = iconTyping
	case modeNotes:
		icon = iconNotes
	}
	systray.SetIcon(icon)
	systray.SetTooltip(appName + ": " + tip)

	m := &a.menu
	if m.typing == nil {
		return // the tray is not there yet
	}
	idle := !s.busy()
	typing := "Type what I say"
	if a.hotkey {
		typing += "    " + hotkeyText
	}
	m.typing.SetTitle(typing)
	setChecked(m.typing, s.mode == modeTyping)
	setChecked(m.notes, s.mode == modeNotes)
	setEnabled(m.typing, !s.stopping && a.kbd != nil)
	setEnabled(m.notes, !s.stopping)
	m.language.SetTitle("Language: " + l + "...")
	setEnabled(m.language, idle)
	setEnabled(m.notesFolder, idle)
	press := "Press to type"
	if a.cfg.PressToType {
		press += "    " + a.pressKeyName()
	}
	m.press.SetTitle(press)
	setChecked(m.press, a.cfg.PressToType)
	setEnabled(m.press, idle && a.kbd != nil)
	m.pressKey.SetTitle("Key for press to type: " + a.pressKeyName())
	setEnabled(m.pressKey, idle && a.kbd != nil)
	for i, item := range m.pressKeys {
		setChecked(item, pressKeys[i].name == a.pressKeyName())
	}
	setChecked(m.lowCPU, a.cfg.LowCPU)
	setEnabled(m.lowCPU, idle)
	setChecked(m.autostart, startsAtSignIn())
}

func setChecked(m *systray.MenuItem, on bool) {
	if m.Checked() != on {
		if on {
			m.Check()
		} else {
			m.Uncheck()
		}
	}
}

func setEnabled(m *systray.MenuItem, on bool) {
	if m.Disabled() == on {
		if on {
			m.Enable()
		} else {
			m.Disable()
		}
	}
}

func (a *App) toggleLowCPU() {
	a.cfg.LowCPU = !a.cfg.LowCPU
	a.saveSettings()
	a.refresh()
}

func (a *App) openNotes() {
	dir := a.notesFolder()
	os.MkdirAll(dir, 0o755)
	openURL(dir)
}

// quit ends dict4win. Meeting notes that are being taken get the words so
// far: the last pass of the recognizer is not waited for.
func (a *App) quit() {
	if a.blocked > 0 {
		a.exit() // the dialogs end with it
		return
	}
	if a.listen.mode == modeNotes && !a.listen.stopping {
		if a.ask("Stop taking meeting notes?", appName+" is taking meeting notes. Stop and quit?", "Quit", "Cancel") != 0 {
			return
		}
	}
	a.exit()
}

func (a *App) exit() {
	a.quitting = true
	a.loop.Quit()
}

// notesFolder is where meeting notes go.
func (a *App) notesFolder() string {
	if a.cfg.NotesFolder != "" {
		return a.cfg.NotesFolder
	}
	return filepath.Join(documentsDir(), "Meeting notes")
}

// documentsDir returns the folder of documents of the user (XDG_DOCUMENTS_DIR).
func documentsDir() string {
	home, _ := os.UserHomeDir()
	if out, err := exec.Command("xdg-user-dir", "DOCUMENTS").Output(); err == nil {
		if d := strings.TrimSpace(string(out)); d != "" && d != home {
			return d
		}
	}
	return filepath.Join(home, "Documents")
}

// openURL opens a file, folder or web page in the program of the desktop.
func openURL(target string) {
	cmd := exec.Command("xdg-open", target)
	if err := cmd.Start(); err != nil {
		slog.Warn("open", "target", target, "err", err)
		return
	}
	go cmd.Wait()
}

// userLocale returns the language of the desktop as a tag such as nl-NL.
func userLocale() string {
	for _, v := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		s := os.Getenv(v)
		if s == "" {
			continue
		}
		if i := strings.IndexAny(s, ".@"); i >= 0 {
			s = s[:i]
		}
		if s == "C" || s == "POSIX" {
			return "en"
		}
		return strings.ReplaceAll(s, "_", "-")
	}
	return "en"
}

// singleInstance makes sure that one dict4win runs per user; the lock goes
// with the process.
func singleInstance() (unlock func(), err error) {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = os.TempDir()
	}
	f, err := os.OpenFile(filepath.Join(dir, appName+"-"+fmt.Sprint(os.Getuid())+".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return func() {}, nil // without a lock, a second one may run
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("it runs already")
	}
	return func() { f.Close() }, nil
}

func (a *App) failed(text string, err error) {
	detail := ""
	if err != nil {
		detail = err.Error()
	}
	a.ask(text, detail, "Close")
}

// loadStyle sets the look of the overlay and the dialogs.
func loadStyle() {
	css := gtk.NewCssProvider()
	css.LoadFromString(style)
	gtk.StyleContextAddProviderForDisplay(gdk.DisplayGetDefault(), css, 600) // GTK_STYLE_PROVIDER_PRIORITY_APPLICATION
}

const style = `
window.overlay { background: transparent; }
box.overlay {
	background: alpha(@theme_bg_color, 0.94);
	border: 1px solid alpha(@theme_fg_color, 0.15);
	border-radius: 8px;
	padding: 10px 16px;
}
label.dot { color: #d12f2f; }
label.dim { opacity: 0.6; }
box.dialog { padding: 18px; }
label.heading { font-weight: bold; }
`
