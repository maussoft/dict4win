package tinyasr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/maussoft/dict4win/internal/speech"
)

type session struct {
	r   *recognizer
	s   uint32
	buf uint32
	cap int // samples that fit in buf
}

func (r *recognizer) NewSession(ctx context.Context, lowCPU bool) (speech.Session, error) {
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
	// The clock of the module (its table index), which asks env.now.
	clock, err := r.call(ctx, "tinyasr_clock")
	if err != nil {
		return nil, err
	}
	low := uint64(0)
	if lowCPU {
		low = 1
	}
	s, err := r.call(ctx, "tinyasr_session_new", uint64(r.models), uint64(l), uint64(clock), uint64(r.beam), low, uint64(errBuf), errLen)
	if err != nil {
		return nil, err
	}
	if s == 0 {
		return nil, fmt.Errorf("tinyasr: %s", r.cstr(errBuf))
	}
	return &session{r: r, s: s}, nil
}

func (s *session) Push(ctx context.Context, pcm []float32) ([]speech.Event, error) {
	if len(pcm) > s.cap {
		if s.buf != 0 {
			s.r.free(ctx, s.buf, s.cap*4)
			s.buf, s.cap = 0, 0
		}
		n := max(len(pcm), speech.SampleRate) // at least 1 s, so it rarely grows
		p, err := s.r.alloc(ctx, n*4)
		if err != nil {
			return nil, err
		}
		s.buf, s.cap = p, n
	}
	raw := make([]byte, len(pcm)*4)
	for i, v := range pcm {
		putF32(raw[i*4:], v)
	}
	if !s.r.m.Memory().Write(s.buf, raw) {
		return nil, errors.New("write audio: out of range")
	}
	p, err := s.r.call(ctx, "tinyasr_session_push", uint64(s.s), uint64(s.buf), uint64(len(pcm)))
	if err != nil {
		return nil, err
	}
	return s.events(p)
}

func (s *session) Finish(ctx context.Context) ([]speech.Event, error) {
	p, err := s.r.call(ctx, "tinyasr_session_finish", uint64(s.s))
	if err != nil {
		return nil, err
	}
	return s.events(p)
}

func (s *session) Close(ctx context.Context) {
	if s.buf != 0 {
		s.r.free(ctx, s.buf, s.cap*4)
		s.buf, s.cap = 0, 0
	}
	if s.s != 0 {
		s.r.call(ctx, "tinyasr_session_free", uint64(s.s))
		s.s = 0
	}
}

func (s *session) events(p uint32) ([]speech.Event, error) {
	if p == 0 {
		return nil, nil
	}
	var ev []speech.Event
	if err := json.Unmarshal([]byte(s.r.cstr(p)), &ev); err != nil {
		return nil, fmt.Errorf("tinyasr output: %w", err)
	}
	return ev, nil
}
