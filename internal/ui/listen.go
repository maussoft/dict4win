//go:build windows

package ui

// Listening. Recording and recognition run on goroutines, in package
// listen; what they hear reaches the window through post.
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
	"github.com/rodrigocfd/windigo/co"
)

var errCancelled = context.Canceled

// listening is the state of what listens. Only the window's thread changes
// it, except for the models, which the goroutines load.
type listening struct {
	mode      mode // what runs, also while it starts and finishes
	starting  bool // the model loads
	stopping  bool // the recording stopped, the last pass runs
	next      mode // to start when the one that runs has stopped
	press     bool // typing that press to type started, and ends with Enter
	nextPress bool // next is press to type
	since     time.Time
	cancel    context.CancelFunc

	typer typer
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

func (a *App) start(m mode, press bool) {
	s := &a.listen
	l := a.language()
	if !a.ensureFiles(l) {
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
	if s.typer.Pending() == "" { // what waits from the last time is still typed
		s.typer.reset()
	}
	if m == modeTyping {
		theOverlay.show("Starting...", true)
	} else {
		a.wnd.Hwnd().SetTimer(timerClock, 20000)
	}
	a.refresh()
	go func() {
		err := a.listenTo(ctx, m, a.engine, l.Code, a.cfg.LowCPU)
		a.post(func() { a.stopped(err) })
	}()
}

// started runs when the recognizers listen.
func (a *App) started() {
	s := &a.listen
	s.starting = false
	if s.mode == modeTyping && !s.stopping {
		theOverlay.show("", false)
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
		theOverlay.show("Finishing...", true)
	}
	a.refresh()
}

// stopped runs when the goroutines have ended, with the error that ended
// them.
func (a *App) stopped(err error) {
	s := &a.listen
	m, press := s.mode, s.press
	s.mode, s.starting, s.stopping, s.cancel, s.press = modeOff, false, false, nil, false
	a.wnd.Hwnd().KillTimer(timerClock)
	theOverlay.hide()
	if errors.Is(err, context.Canceled) {
		err = nil // stopped while it started
	}
	if press && err == nil {
		s.typer.End() // the sentence is done: Enter
		if s.typer.flush() {
			a.wnd.Hwnd().SetTimer(timerType, 100)
		}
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
		a.tray.balloon("No meeting notes", "Nobody was heard, so there are no notes.")
	default:
		openUnelevated(path)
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
				s.typer.add(listen.JoinWords(e.Words))
				if s.typer.flush() {
					a.wnd.Hwnd().SetTimer(timerType, 100)
				}
				if !s.stopping {
					theOverlay.show("", false)
				}
			case "partial":
				if !s.stopping {
					theOverlay.show(listen.JoinWords(append(e.Open, e.Tail...)), false)
				}
			}
		}
	case modeNotes:
		if s.notes != nil {
			s.notes.Add(speaker, evs)
		}
	}
}

// listenTo runs on a goroutine until ctx is done and the last passes are
// over. It must not touch the window, only post to it.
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
	text := fmt.Sprintf("To recognize %s, %s needs the speech engine %s and its model for %s: %s, downloaded once from GitHub.\n\n%s\n\nDownload it now?",
		l.Name, appName, e.Name(), l.Name, mb, e.About())
	if a.msgBox(text, co.MB_YESNO|co.MB_ICONQUESTION) != co.ID_YES {
		return false
	}
	err = updateProgress(a.hooks(), "Downloading "+e.Name(), e.Name()+" for "+l.Name+", "+mb,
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
