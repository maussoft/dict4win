package audio

import (
	"encoding/binary"
	"math"
	"testing"
)

func wav(format, channels, rate, bits int, data []byte) []byte {
	b := []byte("RIFF\x00\x00\x00\x00WAVEfmt ")
	b = binary.LittleEndian.AppendUint32(b, 16)
	b = binary.LittleEndian.AppendUint16(b, uint16(format))
	b = binary.LittleEndian.AppendUint16(b, uint16(channels))
	b = binary.LittleEndian.AppendUint32(b, uint32(rate))
	b = binary.LittleEndian.AppendUint32(b, uint32(rate*channels*bits/8))
	b = binary.LittleEndian.AppendUint16(b, uint16(channels*bits/8))
	b = binary.LittleEndian.AppendUint16(b, uint16(bits))
	b = append(b, "data"...)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(data)))
	return append(b, data...)
}

func TestWAV16Stereo(t *testing.T) {
	var data []byte
	for _, s := range []int16{16384, 0, -32768, -32768} {
		data = binary.LittleEndian.AppendUint16(data, uint16(s))
	}
	pcm, err := Decode(wav(1, 2, 16000, 16, data), 16000)
	if err != nil {
		t.Fatal(err)
	}
	if len(pcm) != 2 || pcm[0] != 0.25 || pcm[1] != -1 {
		t.Fatalf("got %v, want [0.25 -1]", pcm)
	}
}

func TestG711(t *testing.T) {
	// 0xff is µ-law zero, 0x00 and 0x80 its extremes; 0xd5 is A-law zero.
	if muLaw[0xff] != 0 || muLaw[0x00] > -0.97 || muLaw[0x80] < 0.97 {
		t.Fatalf("µ-law: %v %v %v", muLaw[0xff], muLaw[0x00], muLaw[0x80])
	}
	if math.Abs(float64(aLaw[0xd5])) > 0.001 || aLaw[0xaa] < 0.97 || aLaw[0x2a] > -0.97 {
		t.Fatalf("A-law: %v %v %v", aLaw[0xd5], aLaw[0xaa], aLaw[0x2a])
	}
	for i := range 256 {
		if math.Abs(float64(muLaw[i])) > 1 || math.Abs(float64(aLaw[i])) > 1 {
			t.Fatalf("out of range at %d", i)
		}
	}
}

func TestResample(t *testing.T) {
	// A 440 Hz tone at 24 kHz stays a 440 Hz tone at 16 kHz.
	in := make([]float32, 24000)
	for i := range in {
		in[i] = float32(math.Sin(2 * math.Pi * 440 * float64(i) / 24000))
	}
	out := Resample(in, 24000, 16000)
	if len(out) != 16000 {
		t.Fatalf("len %d, want 16000", len(out))
	}
	var maxErr float64
	for i := 100; i < len(out)-100; i++ {
		want := math.Sin(2 * math.Pi * 440 * float64(i) / 16000)
		maxErr = max(maxErr, math.Abs(float64(out[i])-want))
	}
	if maxErr > 0.01 {
		t.Fatalf("max error %v", maxErr)
	}
	// A 10 kHz tone does not fit in 16 kHz: taken out, not folded to 6 kHz.
	for i := range in {
		in[i] = float32(math.Sin(2 * math.Pi * 10000 * float64(i) / 24000))
	}
	out = Resample(in, 24000, 16000)
	var peak float64
	for i := 100; i < len(out)-100; i++ {
		peak = max(peak, math.Abs(float64(out[i])))
	}
	if peak > 0.1 {
		t.Fatalf("10 kHz tone left at %v", peak)
	}
}
