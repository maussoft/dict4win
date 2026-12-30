//go:build linux

package gtkui

// Listening. Recording and recognition run on goroutines, in package
// listen; what they hear reaches GTK through post.
//
// Stopping has two steps: the recording stops at once, then the recognizer
// goes over the last sentence once more, which can take a few seconds
// ("finishing"). Only then is the next start possible.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/maussoft/dict4win/internal/listen"
	"github.com/maussoft/dict4win/internal/notes"
	"github.com/maussoft/dict4win/internal/speech"
	"github.com/maussoft/dict4win/internal/store"
)

// listening is the state of what listens. Only the thread of GTK changes
// it, except for the models, which the goroutines load.
type listening struct {
	mode      mode // what runs, also while it starts and finishes
	starting  bool // the model loads
	stopping  bool // the recording stopped, the last pass runs
	next      mode // to start when the one that runs has stopped
	press     bool // typing runs while the key of press to type is held
	nextPress bool // next is press to type
	since     time.Time
	cancel    context.CancelFunc

	text  listen.Text
	notes *notes.Notes
	file  *os.File

	models listen.Models
}

func (s *listening) busy() bool { return s.mode != modeOff }

// toggle starts a mode, or stops it when it runs. Choosing the other mode
// stops the one that runs and starts it after.
func (a *App) toggle(m mode) {
	s := &a.listen
	switch {
	case s.stopping:
		if m != s.mode || s.press {
			s.next, s.nextPress = m, false
		}
	case s.mode == m:
		a.stop()
	case s.mode != modeOff:
		s.next = m
		a.stop()
	default:
		a.start(m, false)
	}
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

func (a *App) start(m mode, press bool) {
	s := &a.listen
	if m == modeTyping && a.kbd == nil {
		a.failed(appName+" cannot type here.", a.kbdErr)
		return
	}
	l := a.language()
	if !a.ensureFiles(l) {
		a.refresh()
		return
	}
	now := time.Now()
	if m == modeNotes {
		f, err := listen.CreateNotes(a.notesFolder(), now)
		if err != nil {
			a.failed("Could not make a file for the meeting notes.", err)
			return
		}
		s.file, s.notes = f, notes.New(f, now)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.mode, s.starting, s.stopping, s.since, s.cancel = m, true, false, now, cancel
	s.press = press
	if s.text.Pending() == "" { // what waits from the last time is still typed
		s.text.Reset()
	}
	if m == modeTyping {
		a.showOverlay("Starting...", true)
	}
	a.refresh()
	engine, lowCPU := a.engine, a.cfg.LowCPU
	go func() {
		err := a.listenTo(ctx, m, engine, l.Code, lowCPU)
		a.post(func() { a.stopped(err) })
	}()
}

// started runs when the recognizers listen.
func (a *App) started() {
	s := &a.listen
	s.starting = false
	if s.mode == modeTyping && !s.stopping {
		a.showOverlay("", false)
	}
	a.refresh()
}

func (a *App) stop() {
	s := &a.listen
	if !s.busy() || s.stopping {
		return
	}
	s.stopping = true
	s.cancel()
	if s.mode == modeTyping {
		a.showOverlay("Finishing...", true)
	}
	a.refresh()
}

// stopped runs when the goroutines have ended, with the error that ended
// them.
func (a *App) stopped(err error) {
	s := &a.listen
	m, press := s.mode, s.press
	s.mode, s.starting, s.stopping, s.cancel, s.press = modeOff, false, false, nil, false
	a.hideOverlay()
	if errors.Is(err, context.Canceled) {
		err = nil // stopped while it started
	}
	if press && err == nil {
		s.text.End() // the sentence is done: Enter
		a.flushTyping()
	}
	if m == modeNotes {
		a.closeNotes(true)
	}
	a.refresh()
	if err != nil {
		s.next, s.nextPress = modeOff, false
		a.failed(appName+" stopped listening.", err)
		return
	}
	if next := s.next; next != modeOff {
		nextPress := s.nextPress
		s.next, s.nextPress = modeOff, false
		a.start(next, nextPress)
	}
}

// closeNotes writes the last paragraphs and closes the file. With show it
// opens the notes, or removes the file when nothing was heard.
func (a *App) closeNotes(show bool) {
	s := &a.listen
	if s.notes == nil {
		return
	}
	err := s.notes.Close()
	n := s.notes.Paragraphs()
	if cerr := s.file.Close(); err == nil {
		err = cerr
	}
	path := s.file.Name()
	s.notes, s.file = nil, nil
	switch {
	case !show:
	case err != nil:
		a.failed("Could not write the meeting notes to "+path+".", err)
	case n == 0:
		os.Remove(path)
		notify("No meeting notes", "Nobody was heard, so there are no notes.")
	default:
		openURL(path)
	}
}

// abandonListening stops at once, without the last pass: for when dict4win
// quits. The notes get what was heard so far.
func (a *App) abandonListening() {
	s := &a.listen
	if s.cancel != nil {
		s.cancel()
	}
	a.closeNotes(false)
}

// heard takes what a recognizer found.
func (a *App) heard(speaker string, evs []speech.Event) {
	s := &a.listen
	switch s.mode {
	case modeTyping:
		for _, e := range evs {
			switch e.Type {
			case "commit":
				s.text.Add(listen.JoinWords(e.Words))
				a.flushTyping()
				if !s.stopping {
					a.showOverlay("", false)
				}
			case "partial":
				if !s.stopping {
					a.showOverlay(listen.JoinWords(append(e.Open, e.Tail...)), false)
				}
			}
		}
	case modeNotes:
		if s.notes != nil {
			s.notes.Add(speaker, evs)
		}
	}
}

// togglePressToType switches press to type on or off.
func (a *App) togglePressToType() {
	a.cfg.PressToType = !a.cfg.PressToType
	if err := a.grabPressKey(); err != nil {
		a.cfg.PressToType = false
		a.grabPressKey()
		a.failed("Press to type cannot use "+a.pressKeyName()+".", err)
	}
	a.saveSettings()
	a.refresh()
}

// setPressKey chooses the key of press to type, and switches it on.
func (a *App) setPressKey(name string) {
	old, wasOn := a.cfg.PressKey, a.cfg.PressToType
	a.cfg.PressKey, a.cfg.PressToType = name, true
	if err := a.grabPressKey(); err != nil {
		a.cfg.PressKey, a.cfg.PressToType = old, wasOn
		a.grabPressKey()
		a.failed("Press to type cannot use "+name+".", err)
	}
	a.saveSettings()
	a.refresh()
}

// grabPressKey takes the key of press to type when it is on, and lets go
// of it when it is off.
func (a *App) grabPressKey() error {
	if a.kbd == nil {
		return a.kbdErr
	}
	a.pressDown = false
	if !a.cfg.PressToType {
		return a.kbd.grabPressKey(0, "")
	}
	name, keysym := pressKeyOf(a.cfg.PressKey)
	return a.kbd.grabPressKey(keysym, name)
}

// pressKeyName is the name of the key of press to type.
func (a *App) pressKeyName() string {
	name, _ := pressKeyOf(a.cfg.PressKey)
	return name
}

// flushTyping types what waits, unless a modifier key is down (the hotkey
// that was just pressed, or a shortcut being typed), the key of press to
// type is held, or a dialog of dict4win is in front. The timer tries
// again.
func (a *App) flushTyping() {
	t := &a.listen.text
	// While the key of press to type is held, the X server sends all keys
	// to dict4win, which grabbed it: they would not reach the window.
	if t.Pending() == "" || a.kbd == nil || a.pressDown || a.kbd.modifiersDown() || dialogActive() {
		return
	}
	a.kbd.typeText(t.Pending())
	t.Typed()
}

// listenTo runs on a goroutine until ctx is done and the last passes are
// over. It must not touch GTK, only post to it.
func (a *App) listenTo(ctx context.Context, m mode, e speech.Engine, lang string, lowCPU bool) error {
	load := func() (speech.Model, error) { return a.listen.models.Load(context.Background(), e, lang) }
	return listen.Run(ctx, load, listen.Sources(m == modeNotes), lowCPU,
		func() { a.post(a.started) },
		func(speaker string, evs []speech.Event) { a.post(func() { a.heard(speaker, evs) }) })
}

// ensureFiles downloads what the engine needs for a language, after asking.
// It reports whether the files are there.
func (a *App) ensureFiles(l speech.Language) bool {
	e := a.engine
	dir, err := store.Dir(e)
	if err != nil {
		a.failed("Cannot find the folder for the speech engine.", err)
		return false
	}
	files, err := e.Files(l.Code)
	if err != nil {
		a.failed("Cannot recognize "+l.Name+".", err)
		return false
	}
	missing := store.Missing(dir, files)
	if len(missing) == 0 {
		return true
	}
	mb := fmt.Sprintf("%.0f MB", float64(store.Size(missing))/(1<<20))
	text := fmt.Sprintf("To recognize %s, %s needs the speech engine %s and its model for %s: %s, downloaded once from GitHub.\n\n%s",
		l.Name, appName, e.Name(), l.Name, mb, e.About())
	if a.ask("Download "+e.Name()+"?", text, "Download", "Cancel") != 0 {
		return false
	}
	err = a.progress("Downloading "+e.Name(), e.Name()+" for "+l.Name+", "+mb,
		func(ctx context.Context, progress func(done, total int64)) error {
			return store.Download(ctx, dir, missing, progress)
		})
	switch {
	case errors.Is(err, context.Canceled):
		return false
	case err != nil:
		a.failed("Could not download "+e.Name()+" for "+l.Name+".", err)
		return false
	}
	return true
}
