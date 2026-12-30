package tinyasr

// The WebAssembly module of tinyasr in wazero. A model is the compiled
// module with the files it loads. A recognizer is one instance of the
// module with the files loaded in it, which takes about 340 MB.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/maussoft/dict4win/internal/speech"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

type model struct {
	rt   wazero.Runtime
	mod  wazero.CompiledModule
	asr  []byte // the .tzf, uncompressed
	vad  []byte // silero_vad.onnx, uncompressed
	lang string
	beam int
}

func newModel(ctx context.Context, wasm, asr, vad []byte, lang string, beam int) (*model, error) {
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().WithCoreFeatures(api.CoreFeaturesV2))
	// The clock of the live sessions: tinyasr times its steps with it, to
	// keep up with real time (see clock.go).
	_, err := rt.NewHostModuleBuilder("env").
		NewFunctionBuilder().
		WithFunc(newClock()).
		Export("now").
		Instantiate(ctx)
	if err != nil {
		rt.Close(ctx)
		return nil, err
	}
	mod, err := rt.CompileModule(ctx, wasm)
	if err != nil {
		rt.Close(ctx)
		return nil, fmt.Errorf("compile tinyasr: %w", err)
	}
	return &model{rt: rt, mod: mod, asr: asr, vad: vad, lang: lang, beam: beam}, nil
}

// Close frees the model and every recognizer made from it.
func (m *model) Close(ctx context.Context) error { return m.rt.Close(ctx) }

type recognizer struct {
	m      api.Module
	models uint32
	lang   string
	beam   int
}

func (m *model) NewRecognizer(ctx context.Context) (speech.Recognizer, error) {
	mod, err := m.rt.InstantiateModule(ctx, m.mod, wazero.NewModuleConfig().WithName(""))
	if err != nil {
		return nil, err
	}
	r := &recognizer{m: mod, lang: m.lang, beam: m.beam}
	fail := func(err error) (speech.Recognizer, error) {
		mod.Close(ctx)
		return nil, err
	}
	asr, err := r.put(ctx, m.asr)
	if err != nil {
		return fail(err)
	}
	vad, err := r.put(ctx, m.vad)
	if err != nil {
		return fail(err)
	}
	const errLen = 512
	errBuf, err := r.alloc(ctx, errLen)
	if err != nil {
		return fail(err)
	}
	models, err := r.call(ctx, "tinyasr_load", uint64(asr), uint64(len(m.asr)), uint64(vad), uint64(len(m.vad)), uint64(errBuf), errLen)
	// tinyasr_load copies the files, so the buffers can go.
	r.free(ctx, asr, len(m.asr))
	r.free(ctx, vad, len(m.vad))
	if err == nil && models == 0 {
		err = fmt.Errorf("load model: %s", r.cstr(errBuf))
	}
	r.free(ctx, errBuf, errLen)
	if err != nil {
		return fail(err)
	}
	r.models = models
	return r, nil
}

func (r *recognizer) Close(ctx context.Context) error { return r.m.Close(ctx) }

func (r *recognizer) Transcribe(ctx context.Context, pcm []float32, progress func(speech.Segment)) ([]speech.Segment, error) {
	l, err := r.put(ctx, append([]byte(r.lang), 0))
	if err != nil {
		return nil, err
	}
	defer r.free(ctx, l, len(r.lang)+1)
	const errLen = 512
	errBuf, err := r.alloc(ctx, errLen)
	if err != nil {
		return nil, err
	}
	defer r.free(ctx, errBuf, errLen)
	f, err := r.call(ctx, "tinyasr_file_new", uint64(r.models), uint64(l), uint64(r.beam), uint64(errBuf), errLen)
	if err != nil {
		return nil, err
	}
	if f == 0 {
		return nil, fmt.Errorf("tinyasr: %s", r.cstr(errBuf))
	}
	defer r.call(ctx, "tinyasr_file_free", uint64(f))

	var segs []speech.Segment
	drain := func() error {
		for {
			p, err := r.call(ctx, "tinyasr_file_next", uint64(f))
			if err != nil || p == 0 {
				return err
			}
			var got []speech.Segment
			if err := json.Unmarshal([]byte(r.cstr(p)), &got); err != nil {
				return fmt.Errorf("tinyasr output: %w", err)
			}
			for _, s := range got {
				if progress != nil {
					progress(s)
				}
			}
			segs = append(segs, got...)
		}
	}

	// Push in chunks of 10 s, so the buffer in the module stays small.
	const chunk = 10 * speech.SampleRate
	buf, err := r.alloc(ctx, chunk*4)
	if err != nil {
		return nil, err
	}
	defer r.free(ctx, buf, chunk*4)
	raw := make([]byte, chunk*4)
	for len(pcm) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := min(len(pcm), chunk)
		for i, s := range pcm[:n] {
			putF32(raw[i*4:], s)
		}
		if !r.m.Memory().Write(buf, raw[:n*4]) {
			return nil, errors.New("write audio: out of range")
		}
		if _, err := r.call(ctx, "tinyasr_file_push", uint64(f), uint64(buf), uint64(n)); err != nil {
			return nil, err
		}
		if err := drain(); err != nil {
			return nil, err
		}
		pcm = pcm[n:]
	}
	if _, err := r.call(ctx, "tinyasr_file_finish", uint64(f)); err != nil {
		return nil, err
	}
	return segs, drain()
}

// languages are the codes of the languages of the loaded pack.
func (r *recognizer) languages(ctx context.Context) []string {
	n, _ := r.call(ctx, "tinyasr_lang_count", uint64(r.models))
	langs := make([]string, 0, n)
	for i := range n {
		p, _ := r.call(ctx, "tinyasr_lang", uint64(r.models), uint64(i))
		langs = append(langs, r.cstr(p))
	}
	return langs
}

func (r *recognizer) call(ctx context.Context, name string, args ...uint64) (uint32, error) {
	fn := r.m.ExportedFunction(name)
	if fn == nil {
		return 0, fmt.Errorf("tinyasr has no %s", name)
	}
	res, err := fn.Call(ctx, args...)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}
	if len(res) == 0 {
		return 0, nil
	}
	return uint32(res[0]), nil
}

func (r *recognizer) alloc(ctx context.Context, n int) (uint32, error) {
	p, err := r.call(ctx, "tinyasr_alloc", uint64(n))
	if err == nil && p == 0 {
		err = fmt.Errorf("tinyasr: out of memory for %d bytes", n)
	}
	return p, err
}

func (r *recognizer) free(ctx context.Context, p uint32, n int) {
	r.call(ctx, "tinyasr_dealloc", uint64(p), uint64(n))
}

// put copies b into the module and returns where.
func (r *recognizer) put(ctx context.Context, b []byte) (uint32, error) {
	p, err := r.alloc(ctx, len(b))
	if err != nil {
		return 0, err
	}
	if !r.m.Memory().Write(p, b) {
		r.free(ctx, p, len(b))
		return 0, errors.New("write to module: out of range")
	}
	return p, nil
}

// cstr reads the NUL terminated string at p.
func (r *recognizer) cstr(p uint32) string {
	if p == 0 {
		return ""
	}
	mem := r.m.Memory()
	var sb strings.Builder
	for {
		b, ok := mem.Read(p, 256)
		if !ok {
			// Near the end of memory: read what is left.
			b, ok = mem.Read(p, mem.Size()-p)
			if !ok || len(b) == 0 {
				return sb.String()
			}
		}
		if i := bytes.IndexByte(b, 0); i >= 0 {
			sb.Write(b[:i])
			return sb.String()
		}
		sb.Write(b)
		p += uint32(len(b))
	}
}

func putF32(b []byte, f float32) {
	u := math.Float32bits(f)
	b[0], b[1], b[2], b[3] = byte(u), byte(u>>8), byte(u>>16), byte(u>>24)
}
