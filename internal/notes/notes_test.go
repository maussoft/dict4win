package notes

import (
	"strings"
	"testing"
	"time"

	"github.com/maussoft/dict4win/internal/speech"
)

func words(start float64, text string) speech.Event {
	var ws []speech.Word
	for i, t := range strings.Fields(text) {
		s := start + 0.4*float64(i)
		ws = append(ws, speech.Word{Text: t, Start: s, End: s + 0.3})
	}
	return speech.Event{Type: "commit", Words: ws}
}

func TestNotes(t *testing.T) {
	var b strings.Builder
	n := New(&b, time.Date(2026, 12, 30, 14, 5, 0, 0, time.UTC))
	n.Add("Me", []speech.Event{words(3, "Good morning,"), words(4, "everybody."), {Type: "partial"}})
	n.Add("Others", []speech.Event{words(7, "Good morning.")})
	n.Add("Me", []speech.Event{{Type: "eou", At: 5, P: 0.9}})
	n.Add("Others", []speech.Event{words(8.5, "Shall we start?"), {Type: "eou", P: 0.3}})
	// A long pause starts a new paragraph without an end of turn.
	n.Add("Me", []speech.Event{words(65, "Yes."), words(3700, "One hour later.")})
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	want := `Meeting notes, Wednesday 30 December 2026, 14:05

[00:00:03] Me: Good morning, everybody.
[00:01:05] Me: Yes.
[00:00:07] Others: Good morning. Shall we start?
[01:01:40] Me: One hour later.
`
	if n.Paragraphs() != 4 {
		t.Errorf("%d paragraphs", n.Paragraphs())
	}
	if got := b.String(); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}
