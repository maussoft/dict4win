package listen

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maussoft/dict4win/internal/speech"
)

func TestText(t *testing.T) {
	var x Text
	x.Add("Hello")
	x.Add("world.")
	if got := x.Pending(); got != "Hello world." {
		t.Fatalf("pending %q", got)
	}
	x.Typed()
	x.Add("")
	if x.Pending() != "" {
		t.Fatalf("empty words were queued: %q", x.Pending())
	}
	x.Add("Again")
	if got := x.Pending(); got != " Again" {
		t.Fatalf("after typing %q", got)
	}
	x.End()
	if got := x.Pending(); got != " Again\n" {
		t.Fatalf("End %q", got)
	}
	x.End()
	x.Typed()
	x.Add("Next")
	if got := x.Pending(); got != "Next" {
		t.Fatalf("after End %q", got)
	}
	x.Reset()
	x.End()
	if x.Pending() != "" {
		t.Fatalf("End without words: %q", x.Pending())
	}
	x.Add("New")
	if got := x.Pending(); got != "New" {
		t.Fatalf("after reset %q", got)
	}
}

func TestJoinWords(t *testing.T) {
	got := JoinWords([]speech.Word{{Text: " Wij"}, {Text: ""}, {Text: "zijn "}, {Text: "er."}})
	if got != "Wij zijn er." {
		t.Fatalf("got %q", got)
	}
}

func TestCreateNotes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "notes")
	now := time.Date(2026, 12, 30, 9, 5, 0, 0, time.Local)
	var names []string
	for range 3 {
		f, err := CreateNotes(dir, now)
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, filepath.Base(f.Name()))
		f.Close()
	}
	want := []string{"Meeting notes 2026-12-30 09.05.txt", "Meeting notes 2026-12-30 09.05 (2).txt", "Meeting notes 2026-12-30 09.05 (3).txt"}
	for i := range want {
		if names[i] != want[i] {
			t.Errorf("file %d is %q, want %q", i, names[i], want[i])
		}
	}
	if _, err := os.Stat(filepath.Join(dir, want[0])); err != nil {
		t.Fatal(err)
	}
}
