package tinyasr

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/maussoft/dict4win/internal/audio"
	"github.com/maussoft/dict4win/internal/speech"
	"github.com/maussoft/dict4win/internal/store"
)

func TestTables(t *testing.T) {
	seen := map[string]bool{}
	for _, l := range languages {
		if seen[strings.ToLower(l.code)] {
			t.Errorf("%s twice", l.code)
		}
		seen[strings.ToLower(l.code)] = true
		if _, err := packOf(l.code); err != nil {
			t.Error(err)
		}
		files, err := Engine{}.Files(l.code)
		if err != nil || len(files) != 3 {
			t.Errorf("%s: %v %v", l.code, files, err)
		}
	}
	used := map[string]bool{}
	for _, l := range languages {
		used[l.pack] = true
	}
	for _, p := range packs {
		if !used[p.name] {
			t.Errorf("pack %s has no language", p.name)
		}
		if len(p.sha256) != 64 || p.size < 1<<20 {
			t.Errorf("pack %s: %d %q", p.name, p.size, p.sha256)
		}
	}
}

func TestMatch(t *testing.T) {
	for tag, want := range map[string]string{
		"nl-NL": "nl", "nl-BE": "nl", "en-US": "en", "nb-NO": "no-Bokmål", "zh-CN": "zh-Hans",
		"zh-TW": "zh-Hant", "zh-Hant-HK": "zh-Hant", "sr-Latn-RS": "sr_latn", "sr-Cyrl-RS": "sr", "de": "de",
		"uz-Latn-UZ": "uz-Latn", "pt-BR": "pt", "ar-EG": "ar-EG", "ar-SA": "ar",
	} {
		l, ok := speech.Match(Engine{}, tag)
		if !ok || l.Code != want {
			t.Errorf("%s: got %q, want %q", tag, l.Code, want)
		}
	}
	if l, ok := speech.Match(Engine{}, "xx-YY"); ok {
		t.Errorf("xx-YY: got %q", l.Code)
	}
}

// The test of the recognizer needs the files of a language, downloaded by
// dict4win or dict4win-cli, and a recording of speech:
//
//	DICT4WIN_AUDIO=speech.mp3 DICT4WIN_LANG=nl go test ./internal/speech/tinyasr
func TestRecognize(t *testing.T) {
	file, lang := os.Getenv("DICT4WIN_AUDIO"), os.Getenv("DICT4WIN_LANG")
	if file == "" {
		t.Skip("set DICT4WIN_AUDIO (and DICT4WIN_LANG, default nl)")
	}
	if lang == "" {
		lang = "nl"
	}
	e := Engine{}
	dir, err := store.Dir(e)
	if err != nil {
		t.Fatal(err)
	}
	files, _ := e.Files(lang)
	if missing := store.Missing(dir, files); len(missing) > 0 {
		t.Skipf("not downloaded: %s", missing[0].Name)
	}
	ctx := context.Background()
	m, err := store.Load(ctx, e, lang, speech.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(ctx)
	r, err := m.NewRecognizer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The pack has the language.
	if langs := r.(*recognizer).languages(ctx); !containsFold(langs, lang) {
		t.Fatalf("pack has %v, not %s", langs, lang)
	}
	pcm, err := audio.DecodeFile(file, speech.SampleRate)
	if err != nil {
		t.Fatal(err)
	}

	segs, err := r.Transcribe(ctx, pcm, nil)
	if err != nil {
		t.Fatal(err)
	}
	var text []string
	for _, s := range segs {
		text = append(text, strings.TrimSpace(s.Text))
	}
	t.Logf("file: %s", strings.Join(text, " "))
	if len(text) == 0 {
		t.Fatal("no text from the file")
	}

	// The same audio as live audio, in blocks of 100 ms, then 2 s of silence.
	s, err := r.NewSession(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(ctx)
	pcm = append(pcm, make([]float32, 2*speech.SampleRate)...)
	var live []string
	var partials int
	collect := func(evs []speech.Event) {
		for _, e := range evs {
			switch e.Type {
			case "commit":
				for _, w := range e.Words {
					live = append(live, w.Text)
				}
			case "partial":
				partials++
			}
		}
	}
	for len(pcm) > 0 {
		n := min(len(pcm), speech.SampleRate/10)
		ev, err := s.Push(ctx, pcm[:n])
		if err != nil {
			t.Fatal(err)
		}
		collect(ev)
		pcm = pcm[n:]
	}
	ev, err := s.Finish(ctx)
	if err != nil {
		t.Fatal(err)
	}
	collect(ev)
	t.Logf("live: %s (%d partials)", strings.Join(live, " "), partials)
	if len(live) == 0 || partials == 0 {
		t.Fatal("no words or no partials from the session")
	}
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}
