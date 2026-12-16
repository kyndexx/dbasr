package mic

import (
	"fmt"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var (
	winmm = syscall.NewLazyDLL("winmm.dll")
	procWaveInOpen            = winmm.NewProc("waveInOpen")
	procWaveInClose           = winmm.NewProc("waveInClose")
	procWaveInPrepareHeader   = winmm.NewProc("waveInPrepareHeader")
	procWaveInUnprepareHeader = winmm.NewProc("waveInUnprepareHeader")
	procWaveInAddBuffer       = winmm.NewProc("waveInAddBuffer")
	procWaveInStart           = winmm.NewProc("waveInStart")
	procWaveInStop            = winmm.NewProc("waveInStop")
	procWaveInReset            = winmm.NewProc("waveInReset")

	kernel32          = syscall.NewLazyDLL("kernel32.dll")
	procCreateEvent   = kernel32.NewProc("CreateEventW")
	procResetEvent    = kernel32.NewProc("ResetEvent")
	procSetEvent      = kernel32.NewProc("SetEvent")
	procWaitForSingleObject = kernel32.NewProc("WaitForSingleObject")
	procCloseHandle   = kernel32.NewProc("CloseHandle")
)

const (
	WAVE_FORMAT_PCM = 1
	CALLBACK_EVENT  = 0x00050000
	MMSYSERR_NOERROR = 0
	WHDR_DONE       = 0x00000001
	WAVE_MAPPER     = ^uintptr(0)
	INFINITE        = 0xFFFFFFFF
	WAIT_OBJECT_0   = 0
	WAIT_TIMEOUT    = 0x00000102
)

type WaveFormatEx struct {
	wFormatTag      uint16
	nChannels       uint16
	nSamplesPerSec  uint32
	nAvgBytesPerSec uint32
	nBlockAlign     uint16
	wBitsPerSample  uint16
	cbSize          uint16
}

type WaveHdr struct {
	lpData         uintptr
	dwBufferLength uint32
	dwBytesRecorded uint32
	dwUser         uintptr
	dwFlags        uint32
	dwLoops        uint32
	lpNext         uintptr
	reserved       uintptr
}

type Capture struct {
	sampleRate    int
	channels      int
	frameDuration int
	frameBytes    int
	numBufs       int

	event   syscall.Handle
	waveIn  uintptr
	headers []WaveHdr
	bufs    [][]byte // Keep GC from collecting buffer memory

	dataCh  chan []byte
	closeCh chan struct{}
	closed  atomic.Bool
	wg      sync.WaitGroup
}

func NewCapture(sampleRate, channels, frameDurationMs int) *Capture {
	frameBytes := sampleRate * frameDurationMs / 1000 * channels * 2
	return &Capture{
		sampleRate:    sampleRate,
		channels:      channels,
		frameDuration: frameDurationMs,
		frameBytes:    frameBytes,
		numBufs:       4,
		headers:       make([]WaveHdr, 4),
		dataCh:        make(chan []byte, 100),
		closeCh:       make(chan struct{}),
	}
}

func (c *Capture) DataCh() <-chan []byte { return c.dataCh }

func (c *Capture) Start() error {
	ev, _, _ := procCreateEvent.Call(0, 1, 0, 0)
	if ev == 0 {
		return fmt.Errorf("CreateEvent failed")
	}
	c.event = syscall.Handle(ev)

	wf := WaveFormatEx{
		wFormatTag:      WAVE_FORMAT_PCM,
		nChannels:       uint16(c.channels),
		nSamplesPerSec:  uint32(c.sampleRate),
		wBitsPerSample:  16,
		nBlockAlign:     uint16(c.channels * 2),
	}
	wf.nAvgBytesPerSec = wf.nSamplesPerSec * uint32(wf.nBlockAlign)

	ret, _, _ := procWaveInOpen.Call(
		uintptr(unsafe.Pointer(&c.waveIn)),
		WAVE_MAPPER,
		uintptr(unsafe.Pointer(&wf)),
		uintptr(c.event),
		0,
		CALLBACK_EVENT,
	)
	if ret != MMSYSERR_NOERROR {
		return fmt.Errorf("waveInOpen: err=%d", ret)
	}

	for i := 0; i < c.numBufs; i++ {
		buf := make([]byte, c.frameBytes)
		c.bufs = append(c.bufs, buf)

		hdr := &c.headers[i]
		hdr.lpData = uintptr(unsafe.Pointer(&buf[0]))
		hdr.dwBufferLength = uint32(c.frameBytes)
		hdr.dwFlags = 0

		ret, _, _ = procWaveInPrepareHeader.Call(c.waveIn, uintptr(unsafe.Pointer(hdr)), unsafe.Sizeof(WaveHdr{}))
		if ret != MMSYSERR_NOERROR {
			return fmt.Errorf("waveInPrepareHeader[%d]: %d", i, ret)
		}

		ret, _, _ = procWaveInAddBuffer.Call(c.waveIn, uintptr(unsafe.Pointer(hdr)), unsafe.Sizeof(WaveHdr{}))
		if ret != MMSYSERR_NOERROR {
			return fmt.Errorf("waveInAddBuffer[%d]: %d", i, ret)
		}
	}

	ret, _, _ = procWaveInStart.Call(c.waveIn)
	if ret != MMSYSERR_NOERROR {
		return fmt.Errorf("waveInStart: %d", ret)
	}

	c.wg.Add(1)
	go c.processLoop()
	return nil
}

func (c *Capture) processLoop() {
	defer c.wg.Done()

	idx := 0
	for {
		ret, _, _ := procWaitForSingleObject.Call(uintptr(c.event), 200)

		select {
		case <-c.closeCh:
			return
		default:
		}

		if ret != WAIT_OBJECT_0 {
			continue
		}

		procResetEvent.Call(uintptr(c.event))

		hdr := &c.headers[idx]
		if hdr.dwFlags&WHDR_DONE != 0 && hdr.dwBytesRecorded > 0 {
			n := int(hdr.dwBytesRecorded)
			if n > c.frameBytes {
				n = c.frameBytes
			}
			data := make([]byte, n)
			src := (*[1 << 20]byte)(unsafe.Pointer(hdr.lpData))[:n:n]
			copy(data, src)

			select {
			case c.dataCh <- data:
			default:
			}

			// Re-queue: unprepare, reallocate, reprepare, requeue
			procWaveInUnprepareHeader.Call(c.waveIn, uintptr(unsafe.Pointer(hdr)), unsafe.Sizeof(WaveHdr{}))

			// Allocate new buffer (old one is kept alive by c.bufs)
			buf := make([]byte, c.frameBytes)
			c.bufs[idx] = buf
			hdr.lpData = uintptr(unsafe.Pointer(&buf[0]))
			hdr.dwBufferLength = uint32(c.frameBytes)
			hdr.dwFlags = 0
			hdr.dwBytesRecorded = 0

			procWaveInPrepareHeader.Call(c.waveIn, uintptr(unsafe.Pointer(hdr)), unsafe.Sizeof(WaveHdr{}))
			procWaveInAddBuffer.Call(c.waveIn, uintptr(unsafe.Pointer(hdr)), unsafe.Sizeof(WaveHdr{}))
		}

		idx = (idx + 1) % c.numBufs
	}
}

func (c *Capture) Close() {
	select {
	case <-c.closeCh:
		return
	default:
		close(c.closeCh)
	}

	procSetEvent.Call(uintptr(c.event))
	c.wg.Wait()

	procWaveInReset.Call(c.waveIn)
	procWaveInStop.Call(c.waveIn)
	procWaveInClose.Call(c.waveIn)

	if c.event != 0 {
		procCloseHandle.Call(uintptr(c.event))
	}

	close(c.dataCh)
}

func SimpleCaptureRecord(sampleRate, channels, frameDurationMs, durationSec int, onFrame func([]byte) error) error {
	c := NewCapture(sampleRate, channels, frameDurationMs)
	if err := c.Start(); err != nil {
		return fmt.Errorf("start capture: %w", err)
	}
	defer c.Close()

	timer := time.NewTimer(time.Duration(durationSec) * time.Second)
	defer timer.Stop()

	for {
		select {
		case <-timer.C:
			return nil
		case data, ok := <-c.DataCh():
			if !ok {
				return nil
			}
			if err := onFrame(data); err != nil {
				return err
			}
		}
	}
}
