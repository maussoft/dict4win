// Package notes writes meeting notes: what each speaker said, a paragraph
// per sentence or turn, with the time from the start of the meeting.
//
//	Meeting notes, Wednesday 30 December 2026, 14:05
//
//	[00:00:03] Me: Good morning, everybody.
//	[00:00:07] Others: Good morning. Shall we start?
//
// Each paragraph is written as soon as it is complete, so that the notes
// are there also when the program or the computer stops.
package notes

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/maussoft/dict4win/internal/speech"
)

// Gap is the pause after which the words of a speaker start a new
// paragraph, also when the engine did not end the sentence.
const Gap = 2.0 // seconds

// Notes collects the words of the speakers and writes their paragraphs.
type Notes struct {
	w     io.Writer
	open  map[string]*paragraph
	order []string // the speakers, in the order they first spoke
	n     int      // paragraphs written
	err   error
}

type paragraph struct {
	words      []string
	start, end float64
}

// New writes the heading of the notes of a meeting that started at start.
func New(w io.Writer, start time.Time) *Notes {
	n := &Notes{w: w, open: map[string]*paragraph{}}
	n.write("Meeting notes, " + start.Format("Monday 2 January 2006, 15:04") + "\n\n")
	return n
}

// Add takes the events of the live session of a speaker. The times of the
// words count from the start of the meeting.
func (n *Notes) Add(speaker string, evs []speech.Event) {
	for _, e := range evs {
		switch e.Type {
		case "commit":
			for _, w := range e.Words {
				p := n.open[speaker]
				if p != nil && w.Start-p.end > Gap {
					n.flush(speaker)
					p = nil
				}
				if p == nil {
					if _, ok := n.open[speaker]; !ok {
						n.order = append(n.order, speaker)
					}
					p = &paragraph{start: w.Start}
					n.open[speaker] = p
				}
				if t := strings.TrimSpace(w.Text); t != "" {
					p.words = append(p.words, t)
				}
				p.end = w.End
			}
		case "eou":
			if e.P > 0.5 {
				n.flush(speaker)
			}
		}
	}
}

// Close writes the paragraphs that are still open, the one that started
// first first, and returns the first error of writing.
func (n *Notes) Close() error {
	speakers := slices.Clone(n.order)
	slices.SortStableFunc(speakers, func(a, b string) int {
		pa, pb := n.open[a], n.open[b]
		switch {
		case pa == nil || pb == nil:
			return 0
		case pa.start < pb.start:
			return -1
		case pa.start > pb.start:
			return 1
		}
		return 0
	})
	for _, s := range speakers {
		n.flush(s)
	}
	return n.err
}

func (n *Notes) flush(speaker string) {
	p := n.open[speaker]
	if p == nil {
		return
	}
	n.open[speaker] = nil
	if len(p.words) == 0 {
		return
	}
	n.write(fmt.Sprintf("[%s] %s: %s\n", clock(p.start), speaker, strings.Join(p.words, " ")))
	n.n++
}

// Paragraphs returns the number of paragraphs written.
func (n *Notes) Paragraphs() int { return n.n }

func (n *Notes) write(s string) {
	if n.err == nil {
		_, n.err = io.WriteString(n.w, s)
	}
}

func clock(sec float64) string {
	t := int(sec)
	return fmt.Sprintf("%02d:%02d:%02d", t/3600, t/60%60, t%60)
}
