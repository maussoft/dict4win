// Package capture records live audio as 16 kHz mono float samples: from the
// default input device (the microphone) or from the monitor of the default
// output device (what the speakers play).
//
// For tests and screenshots, DICT4WIN_INPUT and DICT4WIN_MONITOR can name a
// WAV or MP3 file that plays as that source instead, in real time and then
// as silence, so that nothing is recorded.
package capture

import (
	"context"
	"os"
	"time"

	"github.com/maussoft/dict4win/internal/audio"
)

// Source is where to record from.
type Source int

const (
	// Input is the default input device.
	Input Source = iota
	// Monitor is what the default output device plays.
	Monitor
)

func (s Source) String() string {
	if s == Monitor {
		return "monitor of the default output device"
	}
	return "default input device"
}

// Run records from src at rate until ctx is done, calling fn with each
// block of samples.
func Run(ctx context.Context, src Source, rate int, fn func([]float32)) error {
	name := "DICT4WIN_INPUT"
	if src == Monitor {
		name = "DICT4WIN_MONITOR"
	}
	if path := os.Getenv(name); path != "" {
		return play(ctx, path, rate, fn)
	}
	return run(ctx, src, rate, fn)
}

// play gives the samples of a file in blocks of 50 ms, at the pace of a
// device, and then silence.
func play(ctx context.Context, path string, rate int, fn func([]float32)) error {
	var pcm []float32
	if path != "silence" {
		var err error
		if pcm, err = audio.DecodeFile(path, rate); err != nil {
			return err
		}
	}
	block := rate / 20
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		b := make([]float32, block)
		n := copy(b, pcm)
		pcm = pcm[n:]
		fn(b)
	}
}
