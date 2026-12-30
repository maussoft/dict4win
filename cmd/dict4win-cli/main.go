// Command dict4win-cli is the command line of dict4win: speech to text on
// your own computer, from sound files, from the default input device or
// from what the speakers play.
//
//	dict4win-cli [flags] file or folder ...
//	dict4win-cli [flags] -mic | -monitor
//	dict4win-cli uninstall
//
// The files of the speech engine are downloaded on first use. "uninstall"
// is what the installer runs when dict4win is removed: it takes away the
// start of dict4win when a user signs in.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/maussoft/dict4win/internal/audio"
	"github.com/maussoft/dict4win/internal/capture"
	"github.com/maussoft/dict4win/internal/speech"
	_ "github.com/maussoft/dict4win/internal/speech/tinyasr"
	"github.com/maussoft/dict4win/internal/store"
)

// version is set at build time by release.sh (-ldflags -X main.version=...).
var version = "dev"

func main() {
	var (
		engine  = flag.String("engine", "tinyasr", "speech engine")
		lang    = flag.String("lang", "en", "language to recognize, a code of -langs")
		beam    = flag.Int("beam", 0, "beam width; 0 is the default of the engine, 1 is greedy and fastest")
		jobs    = flag.Int("j", max(1, runtime.NumCPU()/2), "files to recognize at the same time")
		asJSON  = flag.Bool("json", false, "write one JSON object per file or event")
		mic     = flag.Bool("mic", false, "recognize the default input device until Ctrl+C")
		monitor = flag.Bool("monitor", false, "recognize what the default output device plays until Ctrl+C")
		lowCPU  = flag.Bool("lowcpu", false, "with -mic or -monitor: fewer re-decodes, for slower computers")
		langs   = flag.Bool("langs", false, "list the languages of the engine; * marks the downloaded ones")
	)
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: dict4win-cli [flags] file or folder ...\n       dict4win-cli [flags] -mic | -monitor\n       dict4win-cli uninstall\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	store.UserAgent = "dict4win/" + version
	if flag.NArg() == 1 && flag.Arg(0) == "uninstall" {
		if err := uninstall(); err != nil {
			fail(err)
		}
		return
	}

	live := *mic || *monitor
	if *mic && *monitor {
		fail(errors.New("give -mic or -monitor, not both"))
	}
	if !*langs && (live == (flag.NArg() > 0)) {
		flag.Usage()
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	e, err := speech.Get(*engine)
	if err != nil {
		fail(err)
	}
	if *langs {
		listLanguages(e)
		return
	}
	l, ok := speech.Find(e, *lang)
	if !ok {
		fail(fmt.Errorf("%s has no language %q, see -langs", e.Name(), *lang))
	}
	if err := download(ctx, e, l); err != nil {
		fail(err)
	}
	model, err := store.Load(ctx, e, l.Code, speech.Options{Beam: *beam})
	if err != nil {
		fail(err)
	}
	defer model.Close(context.Background())

	switch {
	case live:
		src := capture.Input
		if *monitor {
			src = capture.Monitor
		}
		err = runLive(ctx, model, src, l, *lowCPU, *asJSON)
	default:
		err = runFiles(ctx, model, flag.Args(), *jobs, *asJSON)
	}
	if err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "dict4win:", err)
	os.Exit(1)
}

func listLanguages(e speech.Engine) {
	dir, _ := store.Dir(e)
	for _, l := range e.Languages() {
		mark := " "
		if files, err := e.Files(l.Code); err == nil && len(store.Missing(dir, files)) == 0 {
			mark = "*"
		}
		fmt.Printf("%s %-18s %s\n", mark, l.Code, l.Name)
	}
}

// download gets the files of the engine for a language that are not there
// yet, with the progress on stderr.
func download(ctx context.Context, e speech.Engine, l speech.Language) error {
	dir, err := store.Dir(e)
	if err != nil {
		return err
	}
	files, err := e.Files(l.Code)
	if err != nil {
		return err
	}
	missing := store.Missing(dir, files)
	if len(missing) == 0 {
		return nil
	}
	fmt.Fprintf(os.Stderr, "downloading %s for %s (%.0f MB) to %s\n", e.Name(), l.Name, float64(store.Size(missing))/(1<<20), dir)
	last := time.Now()
	err = store.Download(ctx, dir, missing, func(done, total int64) {
		if time.Since(last) > 200*time.Millisecond || done == total {
			last = time.Now()
			fmt.Fprintf(os.Stderr, "\r%5.1f of %.1f MB", float64(done)/(1<<20), float64(total)/(1<<20))
		}
	})
	fmt.Fprintln(os.Stderr)
	return err
}

type fileResult struct {
	File     string           `json:"file"`
	Duration float64          `json:"duration"`
	Text     string           `json:"text"`
	Segments []speech.Segment `json:"segments"`
	Seconds  float64          `json:"seconds"` // time it took to recognize
	Error    string           `json:"error,omitempty"`
}

func runFiles(ctx context.Context, model speech.Model, args []string, jobs int, asJSON bool) error {
	files, err := listFiles(args)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return errors.New("no WAV or MP3 files found")
	}
	jobs = max(1, min(jobs, len(files)))

	work := make(chan string)
	results := make(chan fileResult)
	var wg sync.WaitGroup
	errs := make(chan error, jobs)
	for range jobs {
		r, err := model.NewRecognizer(ctx)
		if err != nil {
			return err
		}
		wg.Go(func() {
			defer r.Close(context.Background())
			for f := range work {
				results <- recognize(ctx, r, f)
			}
		})
	}
	go func() {
		defer close(work)
		for _, f := range files {
			select {
			case work <- f:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() { wg.Wait(); close(results); close(errs) }()

	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	var failed, done int
	var audioSec, workSec float64
	start := time.Now()
	for res := range results {
		done++
		audioSec += res.Duration
		workSec += res.Seconds
		if res.Error != "" {
			failed++
		}
		switch {
		case asJSON:
			enc.Encode(res)
		case res.Error != "":
			fmt.Fprintf(os.Stderr, "%s: %s\n", res.File, res.Error)
		default:
			fmt.Printf("%s\t%s\n", res.File, res.Text)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	wall := time.Since(start).Seconds()
	fmt.Fprintf(os.Stderr, "%d files, %.0f s of audio in %.0f s (%.1fx real time, %.3f per thread), %d failed\n",
		done, audioSec, wall, audioSec/max(wall, 1e-9), workSec/max(audioSec, 1e-9), failed)
	if failed > 0 {
		return fmt.Errorf("%d of %d files failed", failed, done)
	}
	return nil
}

func recognize(ctx context.Context, r speech.Recognizer, file string) fileResult {
	res := fileResult{File: file, Segments: []speech.Segment{}}
	start := time.Now()
	pcm, err := audio.DecodeFile(file, speech.SampleRate)
	if err == nil {
		res.Duration = round3(float64(len(pcm)) / speech.SampleRate)
		res.Segments, err = r.Transcribe(ctx, pcm, nil)
	}
	res.Seconds = round3(time.Since(start).Seconds())
	if err != nil {
		res.Error = err.Error()
		return res
	}
	texts := make([]string, 0, len(res.Segments))
	for _, s := range res.Segments {
		if t := strings.TrimSpace(s.Text); t != "" {
			texts = append(texts, t)
		}
	}
	res.Text = strings.Join(texts, " ")
	return res
}

func round3(f float64) float64 { return float64(int64(f*1000+0.5)) / 1000 }

// listFiles returns the sound files given, and those in the folders given.
func listFiles(args []string) ([]string, error) {
	var files []string
	for _, a := range args {
		st, err := os.Stat(a)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			files = append(files, a)
			continue
		}
		err = filepath.WalkDir(a, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && audio.Supported(p) {
				files = append(files, p)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

// runLive recognizes src until ctx is done. Final words go to stdout, the
// words that may still change are shown dimmed after them on stderr.
func runLive(ctx context.Context, model speech.Model, src capture.Source, l speech.Language, lowCPU, asJSON bool) error {
	r, err := model.NewRecognizer(ctx)
	if err != nil {
		return err
	}
	defer r.Close(context.Background())
	s, err := r.NewSession(ctx, lowCPU)
	if err != nil {
		return err
	}
	defer s.Close(context.Background())

	// Recording runs on its own goroutine, so a slow recognition step does
	// not drop audio.
	blocks := make(chan []float32, 8192) // a minute or more of audio
	capErr := make(chan error, 1)
	go func() {
		capErr <- capture.Run(ctx, src, speech.SampleRate, func(pcm []float32) {
			select {
			case blocks <- pcm:
			default: // far behind: drop rather than block the device
			}
		})
		close(blocks)
	}()
	fmt.Fprintf(os.Stderr, "listening to the %s in %s, Ctrl+C to stop\n", src, l.Name)

	out := &liveOut{json: asJSON, enc: json.NewEncoder(os.Stdout)}
	out.enc.SetEscapeHTML(false)
	// The model works in chunks; collect at least one before pushing.
	chunk := speech.SampleRate / 10
	var pending []float32
	for pcm := range blocks {
		pending = append(pending, pcm...)
		if len(pending) < chunk {
			continue
		}
		ev, err := s.Push(context.Background(), pending)
		if err != nil {
			return err
		}
		pending = pending[:0]
		out.show(ev)
	}
	if err := <-capErr; err != nil {
		return err
	}
	ctx = context.Background()
	if len(pending) > 0 {
		ev, err := s.Push(ctx, pending)
		if err != nil {
			return err
		}
		out.show(ev)
	}
	ev, err := s.Finish(ctx)
	if err != nil {
		return err
	}
	out.show(ev)
	out.clearPartial()
	if !asJSON && out.col > 0 {
		fmt.Println()
	}
	return nil
}

type liveOut struct {
	json    bool
	enc     *json.Encoder
	col     int  // characters on the current line of stdout
	partial bool // a partial line is shown on stderr
}

func (o *liveOut) show(evs []speech.Event) {
	for _, e := range evs {
		if o.json {
			o.enc.Encode(e)
			continue
		}
		switch e.Type {
		case "commit", "replace":
			o.clearPartial()
			for _, w := range e.Words {
				t := w.Text
				if o.col > 0 {
					t = " " + t
				}
				fmt.Print(t)
				o.col += len(t)
			}
		case "eou":
			if e.P > 0.5 && o.col > 0 {
				o.clearPartial()
				fmt.Println()
				o.col = 0
			}
		case "partial":
			words := make([]string, 0, len(e.Open)+len(e.Tail))
			for _, w := range append(e.Open, e.Tail...) {
				words = append(words, w.Text)
			}
			o.clearPartial()
			if len(words) > 0 {
				line := strings.Join(words, " ")
				if n := len([]rune(line)); n > 70 {
					line = "…" + string([]rune(line)[n-69:])
				}
				if o.col > 0 {
					line = " " + line
				}
				// Save the cursor, so clearPartial takes back only this.
				fmt.Fprintf(os.Stderr, "\x1b7\x1b[2m%s\x1b[0m", line)
				o.partial = true
			}
		}
	}
}

func (o *liveOut) clearPartial() {
	if o.partial {
		fmt.Fprint(os.Stderr, "\x1b8\x1b[J")
		o.partial = false
	}
}
