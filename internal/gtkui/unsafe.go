//go:build linux

package gtkui

import "unsafe"

// unsafeSlice makes a slice of n values at p, memory of C.
func unsafeSlice(p *uintptr, n int) []uintptr { return unsafe.Slice(p, n) }
