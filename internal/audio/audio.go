// Package audio reads sound files as mono float samples at the rate the
// recognizer wants: WAV (PCM, float, µ-law and A-law) and MP3.
package audio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hajimehoshi/go-mp3"
)

// Extensions are the file extensions Decode reads.
var Extensions = []string{".wav", ".mp3"}

// Supported reports whether Decode reads the file, by its extension.
func Supported(path string) bool {
	return slices.Contains(Extensions, strings.ToLower(filepath.Ext(path)))
}

// DecodeFile reads a sound file as mono samples in [-1, 1] at rate.
func DecodeFile(path string, rate int) ([]float32, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	pcm, err := Decode(b, rate)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return pcm, nil
}

// Decode reads WAV or MP3 bytes as mono samples in [-1, 1] at rate.
func Decode(b []byte, rate int) ([]float32, error) {
	var (
		pcm  []float32
		from int
		err  error
	)
	switch {
	case len(b) >= 12 && string(b[0:4]) == "RIFF" && string(b[8:12]) == "WAVE":
		pcm, from, err = decodeWAV(b)
	case isMP3(b):
		pcm, from, err = decodeMP3(b)
	default:
		return nil, errors.New("not a WAV or MP3 file")
	}
	if err != nil {
		return nil, err
	}
	return Resample(pcm, from, rate), nil
}

func isMP3(b []byte) bool {
	if len(b) >= 3 && string(b[:3]) == "ID3" {
		return true
	}
	// An MPEG audio frame sync.
	return len(b) >= 2 && b[0] == 0xff && b[1]&0xe0 == 0xe0
}

func decodeMP3(b []byte) ([]float32, int, error) {
	d, err := mp3.NewDecoder(bytes.NewReader(b))
	if err != nil {
		return nil, 0, err
	}
	// go-mp3 gives 16-bit little-endian stereo, also for mono files.
	raw, err := io.ReadAll(d)
	if err != nil && len(raw) == 0 {
		return nil, 0, err
	}
	n := len(raw) / 4
	pcm := make([]float32, n)
	for i := range n {
		l := int16(binary.LittleEndian.Uint16(raw[i*4:]))
		r := int16(binary.LittleEndian.Uint16(raw[i*4+2:]))
		pcm[i] = (float32(l) + float32(r)) / 65536
	}
	return pcm, d.SampleRate(), nil
}

const (
	wavPCM        = 1
	wavFloat      = 3
	wavALaw       = 6
	wavMuLaw      = 7
	wavExtensible = 0xfffe
)

func decodeWAV(b []byte) ([]float32, int, error) {
	var (
		format, channels, bits int
		rate                   int
		data                   []byte
		haveFmt                bool
	)
	for p := 12; p+8 <= len(b); {
		id := string(b[p : p+4])
		size := int(binary.LittleEndian.Uint32(b[p+4:]))
		body := b[p+8 : min(len(b), p+8+size)]
		switch id {
		case "fmt ":
			if len(body) < 16 {
				return nil, 0, errors.New("wav: short fmt chunk")
			}
			format = int(binary.LittleEndian.Uint16(body[0:]))
			channels = int(binary.LittleEndian.Uint16(body[2:]))
			rate = int(binary.LittleEndian.Uint32(body[4:]))
			bits = int(binary.LittleEndian.Uint16(body[14:]))
			if format == wavExtensible && len(body) >= 26 {
				format = int(binary.LittleEndian.Uint16(body[24:]))
			}
			haveFmt = true
		case "data":
			data = body
		}
		p += 8 + size + size&1
	}
	if !haveFmt || data == nil {
		return nil, 0, errors.New("wav: no fmt or data chunk")
	}
	if channels < 1 || rate < 1 {
		return nil, 0, errors.New("wav: bad fmt chunk")
	}
	var sample func([]byte) float32
	switch {
	case format == wavPCM && bits == 8:
		sample = func(s []byte) float32 { return (float32(s[0]) - 128) / 128 }
	case format == wavPCM && bits == 16:
		sample = func(s []byte) float32 { return float32(int16(binary.LittleEndian.Uint16(s))) / 32768 }
	case format == wavPCM && bits == 24:
		sample = func(s []byte) float32 {
			return float32(int32(uint32(s[0])<<8|uint32(s[1])<<16|uint32(s[2])<<24)>>8) / 8388608
		}
	case format == wavPCM && bits == 32:
		sample = func(s []byte) float32 { return float32(int32(binary.LittleEndian.Uint32(s))) / 2147483648 }
	case format == wavFloat && bits == 32:
		sample = func(s []byte) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(s)) }
	case format == wavFloat && bits == 64:
		sample = func(s []byte) float32 { return float32(math.Float64frombits(binary.LittleEndian.Uint64(s))) }
	case format == wavMuLaw && bits == 8:
		sample = func(s []byte) float32 { return muLaw[s[0]] }
	case format == wavALaw && bits == 8:
		sample = func(s []byte) float32 { return aLaw[s[0]] }
	default:
		return nil, 0, fmt.Errorf("wav: format %d with %d bits is not supported", format, bits)
	}
	width := bits / 8
	frame := width * channels
	n := len(data) / frame
	pcm := make([]float32, n)
	for i := range n {
		var sum float32
		for c := range channels {
			sum += sample(data[i*frame+c*width:])
		}
		pcm[i] = sum / float32(channels)
	}
	return pcm, rate, nil
}

var muLaw, aLaw [256]float32

func init() {
	for i := range 256 {
		// G.711 µ-law.
		u := ^byte(i)
		t := (int(u&0x0f)<<3 + 0x84) << (u & 0x70 >> 4)
		if u&0x80 != 0 {
			muLaw[i] = float32(0x84-t) / 32768
		} else {
			muLaw[i] = float32(t-0x84) / 32768
		}
		// G.711 A-law.
		a := byte(i) ^ 0x55
		v := int(a&0x0f) << 4
		switch seg := a & 0x70 >> 4; seg {
		case 0:
			v += 8
		case 1:
			v += 0x108
		default:
			v = (v + 0x108) << (seg - 1)
		}
		if a&0x80 != 0 {
			aLaw[i] = float32(v) / 32768
		} else {
			aLaw[i] = float32(-v) / 32768
		}
	}
}

// Resample changes the rate of pcm with a windowed sinc filter that also
// takes out what is above the lower of the two Nyquist frequencies.
func Resample(pcm []float32, from, to int) []float32 {
	if from == to || len(pcm) == 0 {
		return pcm
	}
	const taps = 16 // on each side, at the lower rate
	ratio := float64(to) / float64(from)
	cutoff := min(1, ratio) * 0.95
	half := float64(taps) / cutoff
	n := int(float64(len(pcm)) * ratio)
	out := make([]float32, n)
	for i := range n {
		center := float64(i) / ratio
		lo := max(0, int(math.Ceil(center-half)))
		hi := min(len(pcm)-1, int(math.Floor(center+half)))
		var sum, wsum float64
		for j := lo; j <= hi; j++ {
			x := float64(j) - center
			w := cutoff * sinc(cutoff*x) * blackman(x/half)
			sum += w * float64(pcm[j])
			wsum += w
		}
		if wsum != 0 {
			out[i] = float32(sum / wsum)
		}
	}
	return out
}

func sinc(x float64) float64 {
	if x == 0 {
		return 1
	}
	return math.Sin(math.Pi*x) / (math.Pi * x)
}

// blackman is the Blackman window on [-1, 1].
func blackman(x float64) float64 {
	if x <= -1 || x >= 1 {
		return 0
	}
	t := math.Pi * (x + 1)
	return 0.42 - 0.5*math.Cos(t) + 0.08*math.Cos(2*t)
}
