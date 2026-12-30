//go:build windows && (amd64 || arm64)

package capture

import (
	"context"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

// WASAPI through its COM interfaces, called by their vtables with the
// syscall package: no CGo and no extra module. Shared mode, with Windows
// converting the device format to 16 kHz mono float. The monitor is
// loopback capture of the default render device.

var (
	ole32                = syscall.NewLazyDLL("ole32.dll")
	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
)

type guid struct {
	d1     uint32
	d2, d3 uint16
	d4     [8]byte
}

var (
	clsidMMDeviceEnumerator = guid{0xBCDE0395, 0xE52F, 0x467C, [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	iidIMMDeviceEnumerator  = guid{0xA95664D2, 0x9614, 0x4F35, [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	iidIAudioClient         = guid{0x1CB9AD4C, 0xDBFA, 0x4C32, [8]byte{0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2}}
	iidIAudioCaptureClient  = guid{0xC8ADBD64, 0xE71E, 0x48A0, [8]byte{0xA4, 0xDE, 0x18, 0x5C, 0x39, 0x5C, 0xD3, 0x17}}
)

const (
	coinitMultithreaded = 0x0
	clsctxAll           = 0x17
	eRender             = 0
	eCapture            = 1
	eConsole            = 0

	streamflagsLoopback          = 0x00020000
	streamflagsSrcDefaultQuality = 0x08000000
	streamflagsAutoconvertPCM    = 0x80000000
	bufferflagsSilent            = 0x2

	waveFormatIEEEFloat = 3
)

// Vtable slots: IUnknown has 0 QueryInterface, 1 AddRef, 2 Release.
const (
	slotRelease                 = 2
	slotGetDefaultAudioEndpoint = 4  // IMMDeviceEnumerator
	slotActivate                = 3  // IMMDevice
	slotInitialize              = 3  // IAudioClient
	slotStart                   = 10 // IAudioClient
	slotStop                    = 11 // IAudioClient
	slotGetService              = 14 // IAudioClient
	slotGetBuffer               = 3  // IAudioCaptureClient
	slotReleaseBuffer           = 4  // IAudioCaptureClient
	slotGetNextPacketSize       = 5  // IAudioCaptureClient
)

type waveFormatEx struct {
	formatTag      uint16
	channels       uint16
	samplesPerSec  uint32
	avgBytesPerSec uint32
	blockAlign     uint16
	bitsPerSample  uint16
	size           uint16
}

// call calls slot of the COM object obj and returns its HRESULT as an error.
func call(obj unsafe.Pointer, slot int, name string, args ...uintptr) error {
	vtbl := *(**[16]uintptr)(obj)
	hr, _, _ := syscall.SyscallN(vtbl[slot], append([]uintptr{uintptr(obj)}, args...)...)
	if int32(hr) < 0 {
		return fmt.Errorf("%s: HRESULT 0x%08X", name, uint32(hr))
	}
	return nil
}

func release(obj unsafe.Pointer) {
	if obj != nil {
		call(obj, slotRelease, "Release")
	}
}

// run records from src at rate until ctx is done, calling fn with each
// block of samples (about 10 ms).
func run(ctx context.Context, src Source, rate int, fn func([]float32)) error {
	// COM objects belong to the thread that made them.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if hr, _, _ := procCoInitializeEx.Call(0, coinitMultithreaded); int32(hr) < 0 {
		return fmt.Errorf("CoInitializeEx: HRESULT 0x%08X", uint32(hr))
	}
	defer procCoUninitialize.Call()

	var enum, dev, client, capt unsafe.Pointer
	defer func() { release(capt); release(client); release(dev); release(enum) }()
	if hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)), 0, clsctxAll,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)), uintptr(unsafe.Pointer(&enum))); int32(hr) < 0 {
		return fmt.Errorf("CoCreateInstance(MMDeviceEnumerator): HRESULT 0x%08X", uint32(hr))
	}
	flow, flags := uintptr(eCapture), uintptr(streamflagsAutoconvertPCM|streamflagsSrcDefaultQuality)
	if src == Monitor {
		flow, flags = eRender, flags|streamflagsLoopback
	}
	if err := call(enum, slotGetDefaultAudioEndpoint, "GetDefaultAudioEndpoint", flow, eConsole, uintptr(unsafe.Pointer(&dev))); err != nil {
		return fmt.Errorf("no %s: %w", src, err)
	}
	if err := call(dev, slotActivate, "Activate", uintptr(unsafe.Pointer(&iidIAudioClient)), clsctxAll, 0, uintptr(unsafe.Pointer(&client))); err != nil {
		return err
	}
	wf := waveFormatEx{
		formatTag:      waveFormatIEEEFloat,
		channels:       1,
		samplesPerSec:  uint32(rate),
		avgBytesPerSec: uint32(rate * 4),
		blockAlign:     4,
		bitsPerSample:  32,
	}
	const bufferDuration = 10_000_000 // 1 s, in units of 100 ns
	if err := call(client, slotInitialize, "IAudioClient.Initialize", 0, flags, bufferDuration, 0, uintptr(unsafe.Pointer(&wf)), 0); err != nil {
		return err
	}
	if err := call(client, slotGetService, "GetService", uintptr(unsafe.Pointer(&iidIAudioCaptureClient)), uintptr(unsafe.Pointer(&capt))); err != nil {
		return err
	}
	if err := call(client, slotStart, "IAudioClient.Start"); err != nil {
		return err
	}
	defer call(client, slotStop, "IAudioClient.Stop")

	// Loopback gives no packets while nothing plays. Silence is filled in
	// then, so the recognizer still sees the pause and ends the sentence.
	start := time.Now()
	var delivered int
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		got := false
		for {
			var packet uint32
			if err := call(capt, slotGetNextPacketSize, "GetNextPacketSize", uintptr(unsafe.Pointer(&packet))); err != nil {
				return err
			}
			if packet == 0 {
				break
			}
			var data *float32
			var frames, bflags uint32
			if err := call(capt, slotGetBuffer, "GetBuffer", uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&frames)),
				uintptr(unsafe.Pointer(&bflags)), 0, 0); err != nil {
				return err
			}
			pcm := make([]float32, frames)
			if bflags&bufferflagsSilent == 0 && frames > 0 {
				copy(pcm, unsafe.Slice(data, frames))
			}
			if err := call(capt, slotReleaseBuffer, "ReleaseBuffer", uintptr(frames)); err != nil {
				return err
			}
			delivered += len(pcm)
			got = true
			fn(pcm)
		}
		if !got && src == Monitor {
			if behind := int(time.Since(start).Seconds()*float64(rate)) - delivered; behind > rate/5 {
				delivered += behind
				fn(make([]float32, behind))
			}
		}
	}
}
