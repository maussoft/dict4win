//go:build !linux && !(windows && (amd64 || arm64))

package capture

import (
	"context"
	"errors"
)

// run records from src; not on this system.
func run(ctx context.Context, src Source, rate int, fn func([]float32)) error {
	return errors.New("recording works on Windows and Linux only")
}
