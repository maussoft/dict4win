// Package tinyasr is the speech engine of tinyasr
// (github.com/dkaraush/tinyasr, Apache-2.0): quantized INT4 Zipformer
// models for 75 languages, 30 to 40 MB each. Its WebAssembly build runs in
// wazero, a WebAssembly runtime written in Go, so there is no CGo.
//
// Nothing of tinyasr is in dict4win. The module, the voice activity
// detector (Silero VAD, MIT) and the model of a language are downloaded on
// first use, from the tinyasr repository at one commit: the files of the
// tables below, with their sizes and SHA-256 sums. A newer commit of tinyasr
// means new tables, made from its files (see tables.go).
package tinyasr

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/maussoft/dict4win/internal/speech"
)

// commit is the commit of github.com/dkaraush/tinyasr that the files come
// from.
const commit = "c2e03f26442ab2e4b9e14c3919a85eede2f86d84"

const base = "https://raw.githubusercontent.com/dkaraush/tinyasr/" + commit + "/"

// The module (wasm32 with SIMD128, one thread) and the voice activity
// detector, which every language needs.
var (
	wasmFile = speech.File{Name: "tinyasr.wasm", URL: base + "web/tinyasr.wasm", Size: 885977,
		SHA256: "feaf674f85b66ff80243397f3c10f103d5eef92ffae277490601ea45af2eb0e7"}
	vadFile = speech.File{Name: "silero_vad.onnx.gz", URL: base + "models/silero_vad.onnx.gz", Size: 1936861,
		SHA256: "4f4fd094f7d05a852d037c5c190c91fd2c0b87047f4f788da63ad7322e7fbc13"}
)

func init() { speech.Register(Engine{}) }

// Engine is tinyasr.
type Engine struct{}

func (Engine) ID() string   { return "tinyasr" }
func (Engine) Name() string { return "TinyASR" }
func (Engine) About() string {
	return "TinyASR by Telegram, Apache-2.0, github.com/dkaraush/tinyasr"
}

func (Engine) Languages() []speech.Language {
	list := make([]speech.Language, len(languages))
	for i, l := range languages {
		list[i] = speech.Language{Code: l.code, Name: l.name}
	}
	return list
}

func packOf(lang string) (pack, error) {
	for _, l := range languages {
		if strings.EqualFold(l.code, lang) {
			i := slices.IndexFunc(packs, func(p pack) bool { return p.name == l.pack })
			return packs[i], nil
		}
	}
	return pack{}, fmt.Errorf("tinyasr has no language %q", lang)
}

// code returns the code of lang as the pack names it.
func code(lang string) string {
	for _, l := range languages {
		if strings.EqualFold(l.code, lang) {
			return l.code
		}
	}
	return lang
}

func (Engine) Files(lang string) ([]speech.File, error) {
	p, err := packOf(lang)
	if err != nil {
		return nil, err
	}
	return []speech.File{wasmFile, vadFile, {
		Name:   p.name + ".tzf.gz",
		URL:    base + "models/" + p.name + ".tzf.gz",
		Size:   p.size,
		SHA256: p.sha256,
	}}, nil
}

func (e Engine) Load(ctx context.Context, lang string, files map[string][]byte, opts speech.Options) (speech.Model, error) {
	p, err := packOf(lang)
	if err != nil {
		return nil, err
	}
	wasm := files[wasmFile.Name]
	asr, err := gunzip(files[p.name+".tzf.gz"])
	if err != nil {
		return nil, fmt.Errorf("model: %w", err)
	}
	vad, err := gunzip(files[vadFile.Name])
	if err != nil {
		return nil, fmt.Errorf("vad: %w", err)
	}
	if len(wasm) == 0 {
		return nil, fmt.Errorf("no %s", wasmFile.Name)
	}
	return newModel(ctx, wasm, asr, vad, code(lang), opts.Beam)
}

func gunzip(b []byte) ([]byte, error) {
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(z)
}
