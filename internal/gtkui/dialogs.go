//go:build linux

package gtkui

// Dialogs. Each runs until it is answered, with the main loop of GTK
// iterated inside, so that the code that asks reads as if it waits; what
// the goroutines post runs meanwhile. Purego has a limited number of
// callbacks for C and reuses one only for the same Go function, so all
// buttons share one callback, and all windows another.

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/jwijenbergh/puregotk/v4/gio"
	"github.com/jwijenbergh/puregotk/v4/glib"
	"github.com/jwijenbergh/puregotk/v4/gtk"
	"github.com/maussoft/dict4win/internal/store"
)

var (
	clickActions = map[uintptr]func(){}
	closeActions = map[uintptr]func(){}
	onClicked    = func(b gtk.Button) {
		if f := clickActions[b.GoPointer()]; f != nil {
			f()
		}
	}
	onCloseRequest = func(w gtk.Window) bool {
		if f := closeActions[w.GoPointer()]; f != nil {
			f()
		}
		return true // runDialog destroys it
	}
	onFolder   gio.AsyncReadyCallback = func(_, result, _ uintptr) { folderDone(result) }
	folderDone func(result uintptr)

	dialogs []*gtk.Window // the ones that are open, the newest last
)

// dialog is a window that asks something.
type dialog struct {
	win     *gtk.Window
	content *gtk.Box
	buttons *gtk.Box
	done    bool
	answer  int // the button chosen; -1 when the window was closed
	owned   []uintptr
}

func newDialog(title string) *dialog {
	d := &dialog{win: gtk.NewWindow(), answer: -1}
	d.win.SetTitle(title)
	d.win.SetResizable(false)
	d.win.SetDefaultSize(420, -1)
	d.content = gtk.NewBox(gtk.OrientationVerticalValue, 12)
	d.content.AddCssClass("dialog")
	d.buttons = gtk.NewBox(gtk.OrientationHorizontalValue, 8)
	d.buttons.SetHalign(gtk.AlignEndValue)
	d.buttons.SetMarginTop(6)
	d.win.SetChild(&d.content.Widget)
	closeActions[d.win.GoPointer()] = func() { d.done = true }
	d.win.ConnectCloseRequest(&onCloseRequest)
	return d
}

// label adds text; heading makes it bold.
func (d *dialog) label(text string, heading bool) *gtk.Label {
	l := gtk.NewLabel(text)
	l.SetWrap(true)
	l.SetMaxWidthChars(60)
	l.SetXalign(0)
	l.SetSelectable(!heading)
	if heading {
		l.AddCssClass("heading")
	}
	d.content.Append(&l.Widget)
	return l
}

// button adds a button at the bottom; choosing it ends the dialog with
// its number, unless f returns false.
func (d *dialog) button(text string, f func() bool) *gtk.Button {
	n := len(d.owned)
	b := gtk.NewButtonWithLabel(text)
	d.owned = append(d.owned, b.GoPointer())
	clickActions[b.GoPointer()] = func() {
		if f == nil || f() {
			d.answer, d.done = n, true
		}
	}
	b.ConnectClicked(&onClicked)
	d.buttons.Append(&b.Widget)
	return b
}

// run shows the dialog until it is answered and returns the answer.
func (a *App) runDialog(d *dialog) int {
	d.content.Append(&d.buttons.Widget)
	if first := d.buttons.GetFirstChild(); first != nil {
		d.win.SetDefaultWidget(first)
		first.GrabFocus()
	}
	a.blocked++
	dialogs = append(dialogs, d.win)
	d.win.Present()
	for !d.done && !a.quitting {
		glib.MainContextDefault().Iteration(true)
	}
	for i, w := range dialogs {
		if w == d.win {
			dialogs = append(dialogs[:i], dialogs[i+1:]...)
			break
		}
	}
	a.blocked--
	for _, p := range d.owned {
		delete(clickActions, p)
	}
	delete(closeActions, d.win.GoPointer())
	d.win.Destroy()
	return d.answer
}

// presentDialogs puts the dialogs in front, for when the tray is clicked
// while one is open.
func presentDialogs() {
	for _, w := range dialogs {
		w.Present()
	}
}

// dialogActive reports whether a dialog of dict4win has the focus: typing
// waits until it is gone.
func dialogActive() bool {
	for _, w := range dialogs {
		if w.IsActive() {
			return true
		}
	}
	return false
}

// ask shows a message with buttons and returns the number of the button
// chosen; -1 when the window was closed.
func (a *App) ask(heading, text string, buttons ...string) int {
	d := newDialog(appName)
	d.label(heading, true)
	if text != "" {
		d.label(text, false)
	}
	for _, b := range buttons {
		d.button(b, nil)
	}
	return a.runDialog(d)
}

// progress runs work on a goroutine with a dialog that shows how far it is
// and can cancel it.
func (a *App) progress(title, text string, work func(ctx context.Context, progress func(done, total int64)) error) error {
	d := newDialog(title)
	d.label(text, false)
	bar := gtk.NewProgressBar()
	bar.SetShowText(true)
	d.content.Append(&bar.Widget)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelled, finished := false, false
	d.button("Cancel", func() bool {
		cancelled = true
		cancel()
		return false // the dialog ends when the work does
	})

	var mu sync.Mutex
	var done, total int64
	var last time.Time
	result := make(chan error, 1)
	go func() {
		err := work(ctx, func(dn, tot int64) {
			mu.Lock()
			done, total = dn, tot
			show := time.Since(last) > 100*time.Millisecond
			if show {
				last = time.Now()
			}
			mu.Unlock()
			if show {
				a.post(func() {
					mu.Lock()
					dn, tot := done, total
					mu.Unlock()
					if tot > 0 {
						bar.SetFraction(float64(dn) / float64(tot))
						bar.SetText(fmt.Sprintf("%.1f of %.1f MB", float64(dn)/(1<<20), float64(tot)/(1<<20)))
					}
				})
			}
		})
		result <- err
		a.post(func() { finished, d.done = true, true })
	}()
	a.runDialog(d)
	if !finished {
		cancelled = true // the window was closed, or dict4win quits
		cancel()
	}
	err := <-result
	if cancelled {
		return context.Canceled
	}
	return err
}

// chooseLanguage lets the user pick the language to recognize.
func (a *App) chooseLanguage() {
	e := a.engine
	langs := e.Languages()
	dir, _ := store.Dir(e)
	names := make([]string, len(langs))
	selected := 0
	for i, l := range langs {
		names[i] = l.Name
		if files, err := e.Files(l.Code); err == nil && dir != "" && len(store.Missing(dir, files)) == 0 {
			names[i] += " (downloaded)"
		}
		if l.Code == a.cfg.Language {
			selected = i
		}
	}
	d := newDialog("Language")
	d.label("The language that you speak", true)
	d.label("A language that is not downloaded yet is downloaded the first time you use it.", false)
	dd := gtk.NewDropDownFromStrings(names)
	dd.SetSelected(uint32(selected))
	d.content.Append(&dd.Widget)
	d.button("OK", nil)
	d.button("Cancel", nil)
	if a.runDialog(d) != 0 {
		return
	}
	if i := int(dd.GetSelected()); i >= 0 && i < len(langs) && langs[i].Code != a.cfg.Language {
		a.cfg.Language = langs[i].Code
		a.saveSettings()
		a.refresh()
	}
}

// choosePressKey lets the user pick the key of press to type.
func (a *App) choosePressKey() {
	names := make([]string, len(pressKeys))
	selected := 0
	for i, k := range pressKeys {
		names[i] = k.name
		if k.name == a.pressKeyName() {
			selected = i
		}
	}
	d := newDialog("Key for press to type")
	d.label("The key that you press to type what you say", true)
	d.label("Press it, speak, and press it again: dict4win types what you said and presses Enter.", false)
	dd := gtk.NewDropDownFromStrings(names)
	dd.SetSelected(uint32(selected))
	d.content.Append(&dd.Widget)
	d.button("OK", nil)
	d.button("Cancel", nil)
	if a.runDialog(d) != 0 {
		return
	}
	if i := int(dd.GetSelected()); i >= 0 && i < len(pressKeys) {
		a.setPressKey(pressKeys[i].name)
	}
}

// chooseNotesFolder lets the user pick where meeting notes go.
func (a *App) chooseNotesFolder() {
	fd := gtk.NewFileDialog()
	defer fd.Unref()
	fd.SetTitle("Meeting notes folder")
	fd.SetModal(true)
	dir := a.notesFolder()
	if f := gio.FileNewForPath(dir); f != nil {
		fd.SetInitialFolder(f)
	}
	var path string
	done := false
	folderDone = func(result uintptr) {
		done = true
		if f, err := fd.SelectFolderFinish(&gio.AsyncResultBase{Ptr: result}); err == nil && f != nil {
			path = f.GetPath()
		}
	}
	a.blocked++
	fd.SelectFolder(nil, nil, &onFolder, 0)
	for !done && !a.quitting {
		glib.MainContextDefault().Iteration(true)
	}
	a.blocked--
	if path != "" && path != dir {
		a.cfg.NotesFolder = path
		a.saveSettings()
	}
}

// showAbout shows what dict4win is.
func (a *App) showAbout() {
	l := a.language()
	text := fmt.Sprintf("Types what you say in the active window, or takes meeting notes of what you and the others in a call say.\n\nVersion %s, by %s, MIT license.\n%s\n\nSpeech engine: %s\nLanguage: %s",
		a.version, author, repoURL, a.engine.About(), l.Name)
	if a.kbd == nil {
		text += "\n\nTyping is not possible here: " + a.kbdErr.Error() + "."
	} else if !a.hotkey {
		text += "\n\nThe hotkey " + hotkeyText + " is taken by another program."
	}
	if a.ask(appName, text, "Close", "Website") == 1 {
		openURL(repoURL)
	}
}
