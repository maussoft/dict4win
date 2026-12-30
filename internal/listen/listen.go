// Package listen records the microphone, and for meeting notes also what the
// speakers play, into recognizers. It is the part of the tray apps that does
// not depend on the desktop: dict4win on Windows (package ui) and on Linux
// (package gtkui) both use it, each with its own windows around it.
//
// Typing uses one source, the microphone; meeting notes use two, the
// microphone ("Me") and what the speakers play ("Others", the other people
// in a call), each with its own recognizer.
package listen

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/maussoft/dict4win/internal/capture"
	"github.com/maussoft/dict4win/internal/speech"
	"github.com/maussoft/dict4win/internal/store"
)

// Source is where a recognizer listens, and who speaks there.
type Source struct {
	From    capture.Source
	Speaker string
}

// Sources returns what to listen to: the microphone, and with notes also
// the speakers.
func Sources(notes bool) []Source {
	srcs := []Source{{capture.Input, "Me"}}
	if notes {
		srcs = append(srcs, Source{capture.Monitor, "Others"})
	}
	return srcs
}

// Models keeps the model of the last language: loading takes a few
// seconds, the recognizers are made at each start.
type Models struct {
	mu    sync.Mutex
	model speech.Model
	key   string
}

// Load returns the model for lang, from the files in the store.
func (m *Models) Load(ctx context.Context, e speech.Engine, lang string) (speech.Model, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := e.ID() + "/" + lang
	if m.model != nil && m.key == key {
		return m.model, nil
	}
	m.closeLocked()
	model, err := store.Load(ctx, e, lang, speech.Options{})
	if err != nil {
		return nil, err
	}
	m.model, m.key = model, key
	return model, nil
}

// Close lets go of the model.
func (m *Models) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closeLocked()
}

func (m *Models) closeLocked() {
	if m.model != nil {
		m.model.Close(context.Background())
		m.model, m.key = nil, ""
	}
}

// Run listens to the sources until ctx is done and the last passes are
// over: the recording stops at once, then each recognizer goes over the
// last sentence once more, which can take a few seconds. Load gets the
// model. Started runs when the recognizers are made; heard gets what they
// find. Both run on other goroutines.
//
// The recording starts first: loading the model and making the
// recognizers takes a moment (about 0.3 s, and 0.5 s more for a model that
// is not loaded yet), and what is said meanwhile waits for them. So a
// short "press to type" is heard from the start, also when ctx is done
// before the recognizers are there.
func Run(ctx context.Context, load func() (speech.Model, error), srcs []Source, lowCPU bool,
	started func(), heard func(speaker string, evs []speech.Event)) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	recs := make([]recording, len(srcs))
	for i, src := range srcs {
		recs[i] = record(ctx, src)
	}
	abandon := func(err error) error {
		cancel(err)
		for _, r := range recs {
			for range r.blocks {
			}
		}
		return err
	}

	// Not with ctx: the recognizers are needed for what was recorded,
	// also when ctx is done meanwhile.
	bg := context.Background()
	model, err := load()
	if err != nil {
		return abandon(err)
	}
	var rs []speech.Recognizer
	for range srcs {
		r, err := model.NewRecognizer(bg)
		if err != nil {
			for _, r := range rs {
				r.Close(bg)
			}
			return abandon(err)
		}
		rs = append(rs, r)
	}
	started()

	var wg sync.WaitGroup
	for i, src := range srcs {
		wg.Go(func() {
			if err := stream(rs[i], recs[i], src, lowCPU, heard); err != nil {
				cancel(err)
			}
		})
	}
	wg.Wait()
	if err := context.Cause(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// recording is the sound of one source, which is recorded on its own
// goroutine, so that a slow step of the recognizer does not lose any: a
// minute or more waits in the channel.
type recording struct {
	blocks chan []float32
	err    chan error // the error of the recording, after blocks is closed
}

func record(ctx context.Context, src Source) recording {
	r := recording{make(chan []float32, 8192), make(chan error, 1)}
	go func() {
		r.err <- capture.Run(ctx, src.From, speech.SampleRate, func(pcm []float32) {
			select {
			case r.blocks <- pcm:
			default:
			}
		})
		close(r.blocks)
	}()
	return r
}

// stream recognizes what one source records.
func stream(r speech.Recognizer, rec recording, src Source, lowCPU bool,
	heard func(string, []speech.Event)) error {
	bg := context.Background() // the last pass runs after ctx is done
	defer r.Close(bg)
	s, err := r.NewSession(bg, lowCPU)
	if err != nil {
		for range rec.blocks {
		}
		return err
	}
	defer s.Close(bg)

	send := func(evs []speech.Event) {
		if len(evs) > 0 {
			heard(src.Speaker, evs)
		}
	}
	const chunk = speech.SampleRate / 10
	var pending []float32
	for pcm := range rec.blocks {
		pending = append(pending, pcm...)
		if len(pending) < chunk {
			continue
		}
		evs, err := s.Push(bg, pending)
		if err != nil {
			for range rec.blocks {
			}
			return err
		}
		pending = nil
		send(evs)
	}
	if err := <-rec.err; err != nil {
		return fmt.Errorf("recording the %s: %w", src.From, err)
	}
	if len(pending) > 0 {
		evs, err := s.Push(bg, pending)
		if err != nil {
			return err
		}
		send(evs)
	}
	evs, err := s.Finish(bg)
	if err != nil {
		return err
	}
	send(evs)
	return nil
}

// CreateNotes makes a new file for the notes of a meeting that starts now.
func CreateNotes(dir string, now time.Time) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	base := "Meeting notes " + now.Format("2006-01-02 15.04")
	for i := 1; ; i++ {
		name := base + ".txt"
		if i > 1 {
			name = fmt.Sprintf("%s (%d).txt", base, i)
		}
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) && i < 100 {
			continue
		}
		return f, err
	}
}

// JoinWords makes text of words.
func JoinWords(ws []speech.Word) string {
	texts := make([]string, 0, len(ws))
	for _, w := range ws {
		if t := strings.TrimSpace(w.Text); t != "" {
			texts = append(texts, t)
		}
	}
	return strings.Join(texts, " ")
}

// Text is what waits to be typed. Only final words are typed; words that
// may still change never are, as correcting them with Backspace would go
// wrong as soon as the user clicks somewhere else.
type Text struct {
	pending string
	started bool // something was typed since the start, so the next words need a space
}

// Reset forgets what waits, for a new start.
func (t *Text) Reset() { t.pending, t.started = "", false }

// Add queues words, with a space before them when they follow others.
func (t *Text) Add(text string) {
	if text == "" {
		return
	}
	if t.pending != "" && !strings.HasSuffix(t.pending, "\n") || t.pending == "" && t.started {
		text = " " + text
	}
	t.pending += text
}

// Pending returns what waits.
func (t *Text) Pending() string { return t.pending }

// End ends what was said with Enter, when something was said: for "press
// to type", where letting go of the key ends the sentence.
func (t *Text) End() {
	if (t.started || t.pending != "") && !strings.HasSuffix(t.pending, "\n") {
		t.pending += "\n"
	}
}

// Typed tells that what waited has been typed.
func (t *Text) Typed() {
	t.started = !strings.HasSuffix(t.pending, "\n") // after Enter, no space
	t.pending = ""
}
