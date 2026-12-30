package capture

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"strconv"
)

// run records from src at rate until ctx is done, calling fn with each
// block of samples (about 50 ms). It uses parec, of PulseAudio or of
// PipeWire's pulse server, so no audio library is linked in.
func run(ctx context.Context, src Source, rate int, fn func([]float32)) error {
	if _, err := exec.LookPath("parec"); err != nil {
		return errors.New("recording needs parec (sudo apt install pulseaudio-utils)")
	}
	dev := "@DEFAULT_SOURCE@"
	if src == Monitor {
		dev = "@DEFAULT_MONITOR@"
	}
	cmd := exec.CommandContext(ctx, "parec", "--device="+dev, "--format=float32le",
		"--rate="+strconv.Itoa(rate), "--channels=1", "--latency-msec=50", "--raw")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	r := bufio.NewReaderSize(out, 1<<16)
	block := make([]byte, rate/20*4)
	for {
		n, err := io.ReadFull(r, block)
		if n >= 4 {
			pcm := make([]float32, n/4)
			for i := range pcm {
				pcm[i] = math.Float32frombits(binary.LittleEndian.Uint32(block[i*4:]))
			}
			fn(pcm)
		}
		if err != nil {
			werr := cmd.Wait()
			if ctx.Err() != nil {
				return nil
			}
			if werr != nil {
				return fmt.Errorf("parec: %w", werr)
			}
			return nil
		}
	}
}
