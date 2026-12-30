// Package speech is what dict4win needs of a speech recognizer, so that
// recognizers can be plugged in. An Engine knows its languages and the files
// it needs for one; those are downloaded on first use (see package store)
// and never shipped with dict4win. Load turns the files into a Model, which
// makes Recognizers: one per goroutine, as a recognizer is not safe for
// concurrent use.
package speech

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"
)

// SampleRate is the rate of the audio that recognizers take: mono float
// samples in [-1, 1].
const SampleRate = 16000

// Language is a language an engine recognizes.
type Language struct {
	Code string // as the engine names it, such as "nl" or "zh-Hans"
	Name string // in English, such as "Dutch"
}

// File is a file that an engine needs, downloaded on first use. Its SHA-256
// is checked after the download and each time it is read, so a file that
// was changed is never loaded.
type File struct {
	Name   string // the file name in the folder of the engine
	URL    string
	Size   int64
	SHA256 string // in hex
}

// Options change how a model recognizes.
type Options struct {
	// Beam is the beam width of the decoder: 0 for the default of the
	// engine, 1 for greedy decoding, which is fastest.
	Beam int
}

// Engine is a speech recognizer that can be plugged in.
type Engine interface {
	ID() string    // short and stable, the name of its folder: "tinyasr"
	Name() string  // for people: "TinyASR"
	About() string // one line: what it is, who made it, its license
	Languages() []Language
	// Files lists what the engine needs to recognize lang.
	Files(lang string) ([]File, error)
	// Load makes a model for lang from the files that Files listed, read
	// and checked, by file name.
	Load(ctx context.Context, lang string, files map[string][]byte, opts Options) (Model, error)
}

// Model is an engine loaded for one language.
type Model interface {
	NewRecognizer(ctx context.Context) (Recognizer, error)
	Close(ctx context.Context) error
}

// Recognizer recognizes speech. It is not safe for concurrent use.
type Recognizer interface {
	// Transcribe recognizes recorded audio. progress, if not nil, gets the
	// segments as they are ready.
	Transcribe(ctx context.Context, pcm []float32, progress func(Segment)) ([]Segment, error)
	// NewSession starts recognizing live audio. lowCPU asks for less work
	// per second of audio, for slower computers.
	NewSession(ctx context.Context, lowCPU bool) (Session, error)
	Close(ctx context.Context) error
}

// Session recognizes live audio, as it comes in.
type Session interface {
	Push(ctx context.Context, pcm []float32) ([]Event, error)
	// Finish ends the audio and returns the last events.
	Finish(ctx context.Context) ([]Event, error)
	Close(ctx context.Context)
}

// Segment is a piece of recognized text with its time in the audio, in
// seconds.
type Segment struct {
	Text  string  `json:"text"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

// Word is a recognized word with its time in the audio, in seconds.
type Word struct {
	Text  string  `json:"text"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

// Event is what a live session reports after audio:
//
//   - "commit": Words are final and come after the words committed before.
//   - "partial": Open and Tail are words that are not final yet; they
//     replace the previous partial.
//   - "eou": the end of a turn at a pause, at At seconds, with P the chance
//     that the sentence ends there.
type Event struct {
	Type  string  `json:"type"`
	Words []Word  `json:"words,omitempty"`
	Open  []Word  `json:"open,omitempty"`
	Tail  []Word  `json:"tail,omitempty"`
	At    float64 `json:"at,omitempty"`
	P     float64 `json:"p,omitempty"`
}

var (
	mu      sync.Mutex
	engines = map[string]Engine{}
)

// Register makes an engine available, normally from the init function of
// its package.
func Register(e Engine) {
	mu.Lock()
	defer mu.Unlock()
	engines[e.ID()] = e
}

// Engines returns the registered engines, by ID.
func Engines() []Engine {
	mu.Lock()
	defer mu.Unlock()
	list := make([]Engine, 0, len(engines))
	for _, e := range engines {
		list = append(list, e)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID() < list[j].ID() })
	return list
}

// Get returns the engine with this ID.
func Get(id string) (Engine, error) {
	mu.Lock()
	defer mu.Unlock()
	if e, ok := engines[id]; ok {
		return e, nil
	}
	return nil, errors.New("no speech engine " + id)
}

// Find returns the language of the engine with this code, ignoring case
// and taking "_" and "-" as the same.
func Find(e Engine, code string) (Language, bool) {
	code = norm(code)
	for _, l := range e.Languages() {
		if norm(l.Code) == code {
			return l, true
		}
	}
	return Language{}, false
}

func norm(code string) string { return strings.ToLower(strings.ReplaceAll(code, "_", "-")) }

// Match finds the language of the engine for a language tag such as
// "nl-NL", "uz-Latn-UZ" or "zh-TW", as Windows gives them: the tag itself,
// or without its last parts ("uz-Latn"), else the first language whose code
// has the same first part ("nl" for "nl-BE").
func Match(e Engine, tag string) (Language, bool) {
	parts := strings.Split(norm(tag), "-")
	for n := len(parts); n > 0; n-- {
		if l, ok := Find(e, strings.Join(parts[:n], "-")); ok {
			return l, true
		}
	}
	base := parts[0]
	switch base { // Norwegian and Chinese are named by their written form
	case "nb", "no":
		base = "no-bokmål"
	case "nn":
		base = "no-nynorsk"
	case "zh":
		base = "zh-hans"
		if slices.ContainsFunc(parts[1:], func(p string) bool { return p == "tw" || p == "hk" || p == "mo" || p == "hant" }) {
			base = "zh-hant"
		}
	}
	if l, ok := Find(e, base); ok {
		return l, true
	}
	for _, l := range e.Languages() {
		if first, _, _ := strings.Cut(norm(l.Code), "-"); first == base {
			return l, true
		}
	}
	return Language{}, false
}
