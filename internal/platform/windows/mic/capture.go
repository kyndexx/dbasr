//go:build windows

package mic

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var (
	winmm                     = syscall.NewLazyDLL("winmm.dll")
	procWaveInOpen            = winmm.NewProc("waveInOpen")
	procWaveInClose           = winmm.NewProc("waveInClose")
	procWaveInPrepareHeader   = winmm.NewProc("waveInPrepareHeader")
	procWaveInUnprepareHeader = winmm.NewProc("waveInUnprepareHeader")
	procWaveInAddBuffer       = winmm.NewProc("waveInAddBuffer")
	procWaveInStart           = winmm.NewProc("waveInStart")
	procWaveInStop            = winmm.NewProc("waveInStop")
	procWaveInReset           = winmm.NewProc("waveInReset")

	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procCreateEvent         = kernel32.NewProc("CreateEventW")
	procResetEvent          = kernel32.NewProc("ResetEvent")
	procSetEvent            = kernel32.NewProc("SetEvent")
	procWaitForSingleObject = kernel32.NewProc("WaitForSingleObject")
	procCloseHandle         = kernel32.NewProc("CloseHandle")
)

const (
	WAVE_FORMAT_PCM  = 1
	CALLBACK_EVENT   = 0x00050000
	MMSYSERR_NOERROR = 0
	WHDR_DONE        = 0x00000001
	WAVE_MAPPER      = ^uintptr(0)
	INFINITE         = 0xFFFFFFFF
	WAIT_OBJECT_0    = 0
	WAIT_TIMEOUT     = 0x00000102

	numBuffers = 8 // 8 × 20ms = 160ms 采集缓冲，抵御调度抖动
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
	lpData          uintptr
	dwBufferLength  uint32
	dwBytesRecorded uint32
	dwUser          uintptr
	dwFlags         uint32
	dwLoops         uint32
	lpNext          uintptr
	reserved        uintptr
}

type Capture struct {
	sampleRate    int
	channels      int
	frameDuration int
	frameBytes    int
	numBufs       int

	deviceID       uint32
	deviceExplicit bool

	event  syscall.Handle
	waveIn uintptr

	headers   []WaveHdr
	bufs      [][]byte
	prepared  []bool
	bufActive []bool

	dataCh    chan []byte
	closeCh   chan struct{}
	closeOnce sync.Once
	closed    atomic.Bool
	wg        sync.WaitGroup
}

func NewCapture(sampleRate, channels, frameDurationMs int) *Capture {
	return newCaptureWithDevice(sampleRate, channels, frameDurationMs, 0, false)
}

func newCaptureWithDevice(sampleRate, channels, frameDurationMs int, deviceID uint32, explicit bool) *Capture {
	frameBytes := sampleRate * frameDurationMs / 1000 * channels * 2
	return &Capture{
		sampleRate:     sampleRate,
		channels:       channels,
		frameDuration:  frameDurationMs,
		frameBytes:     frameBytes,
		numBufs:        numBuffers,
		deviceID:       deviceID,
		deviceExplicit: explicit,
		headers:        make([]WaveHdr, numBuffers),
		bufs:           make([][]byte, numBuffers),
		prepared:       make([]bool, numBuffers),
		bufActive:      make([]bool, numBuffers),
		dataCh:         make(chan []byte, 128),
		closeCh:        make(chan struct{}),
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
		wFormatTag:     WAVE_FORMAT_PCM,
		nChannels:      uint16(c.channels),
		nSamplesPerSec: uint32(c.sampleRate),
		wBitsPerSample: 16,
		nBlockAlign:    uint16(c.channels * 2),
	}
	wf.nAvgBytesPerSec = wf.nSamplesPerSec * uint32(wf.nBlockAlign)

	open := func(deviceID uintptr) uintptr {
		c.waveIn = 0
		r, _, _ := procWaveInOpen.Call(
			uintptr(unsafe.Pointer(&c.waveIn)),
			deviceID,
			uintptr(unsafe.Pointer(&wf)),
			uintptr(c.event),
			0,
			CALLBACK_EVENT,
		)
		return r
	}

	preferred := PreferredDeviceID()
	if c.deviceExplicit {
		preferred = c.deviceID
	}
	var ret uintptr
	if preferred == DefaultDeviceID || preferred == 0 {
		ret = open(WAVE_MAPPER)
	} else {
		ret = open(uintptr(preferred))
		if ret != MMSYSERR_NOERROR {
			log.Printf("[MIC] waveInOpen preferred device %d failed: err=%d, falling back to system default", preferred, ret)
			ret = open(WAVE_MAPPER)
		}
	}
	if ret != MMSYSERR_NOERROR {
		c.waveIn = 0
		procCloseHandle.Call(uintptr(c.event))
		c.event = 0
		return fmt.Errorf("waveInOpen: err=%d", ret)
	}

	for i := 0; i < c.numBufs; i++ {
		buf := make([]byte, c.frameBytes)
		c.bufs[i] = buf

		hdr := &c.headers[i]
		hdr.lpData = uintptr(unsafe.Pointer(&buf[0]))
		hdr.dwBufferLength = uint32(c.frameBytes)
		hdr.dwFlags = 0
		hdr.dwBytesRecorded = 0

		ret, _, _ = procWaveInPrepareHeader.Call(c.waveIn, uintptr(unsafe.Pointer(hdr)), unsafe.Sizeof(WaveHdr{}))
		if ret != MMSYSERR_NOERROR {
			c.cleanupStart()
			return fmt.Errorf("waveInPrepareHeader[%d]: %d", i, ret)
		}
		c.prepared[i] = true

		ret, _, _ = procWaveInAddBuffer.Call(c.waveIn, uintptr(unsafe.Pointer(hdr)), unsafe.Sizeof(WaveHdr{}))
		if ret != MMSYSERR_NOERROR {
			c.cleanupStart()
			return fmt.Errorf("waveInAddBuffer[%d]: %d", i, ret)
		}
		c.bufActive[i] = true
	}

	ret, _, _ = procWaveInStart.Call(c.waveIn)
	if ret != MMSYSERR_NOERROR {
		c.cleanupStart()
		return fmt.Errorf("waveInStart: %d", ret)
	}

	c.wg.Add(1)
	go c.processLoop()
	return nil
}

func (c *Capture) cleanupStart() {
	if c.waveIn != 0 {
		procWaveInReset.Call(c.waveIn)
		procWaveInStop.Call(c.waveIn)
		for i := range c.headers {
			if c.prepared[i] {
				procWaveInUnprepareHeader.Call(c.waveIn, uintptr(unsafe.Pointer(&c.headers[i])), unsafe.Sizeof(WaveHdr{}))
				c.prepared[i] = false
			}
			c.bufActive[i] = false
		}
		procWaveInClose.Call(c.waveIn)
		c.waveIn = 0
	}
	if c.event != 0 {
		procCloseHandle.Call(uintptr(c.event))
		c.event = 0
	}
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
			buf := c.bufs[idx]
			data := make([]byte, n)
			copy(data, buf[:n])

			select {
			case c.dataCh <- data:
			default:
				// 消费端落后太多时丢弃新帧，避免无限堆积延迟
			}

			// 复用同一块 waveIn 缓冲，仅重置 header 后重新入队
			procWaveInUnprepareHeader.Call(c.waveIn, uintptr(unsafe.Pointer(hdr)), unsafe.Sizeof(WaveHdr{}))
			c.bufActive[idx] = false
			hdr.dwFlags = 0
			hdr.dwBytesRecorded = 0
			hdr.dwBufferLength = uint32(c.frameBytes)
			hdr.lpData = uintptr(unsafe.Pointer(&buf[0]))

			if ret, _, _ := procWaveInPrepareHeader.Call(c.waveIn, uintptr(unsafe.Pointer(hdr)), unsafe.Sizeof(WaveHdr{})); ret == MMSYSERR_NOERROR {
				c.bufActive[idx] = true
				if ret, _, _ = procWaveInAddBuffer.Call(c.waveIn, uintptr(unsafe.Pointer(hdr)), unsafe.Sizeof(WaveHdr{})); ret != MMSYSERR_NOERROR {
					c.bufActive[idx] = false
				}
			}
		}

		idx = (idx + 1) % c.numBufs
	}
}

func (c *Capture) Close() {
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		close(c.closeCh)
		if c.event != 0 {
			procSetEvent.Call(uintptr(c.event))
		}
		c.wg.Wait()

		if c.waveIn != 0 {
			procWaveInReset.Call(c.waveIn)
			procWaveInStop.Call(c.waveIn)
			for i := range c.headers {
				if c.prepared[i] {
					procWaveInUnprepareHeader.Call(c.waveIn, uintptr(unsafe.Pointer(&c.headers[i])), unsafe.Sizeof(WaveHdr{}))
					c.prepared[i] = false
				}
				c.bufActive[i] = false
			}
			procWaveInClose.Call(c.waveIn)
			c.waveIn = 0
		}

		if c.event != 0 {
			procCloseHandle.Call(uintptr(c.event))
			c.event = 0
		}

		close(c.dataCh)
	})
}

// CaptureRecord 使用当前首选麦克风持续采集 PCM，直到 ctx 取消或回调返回错误。
func CaptureRecord(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
	c := NewCapture(sampleRate, channels, frameDurationMs)
	return captureRecordLoop(ctx, c, onFrame)
}

// CaptureRecordDevice 使用指定 waveIn 设备持续采集 PCM，直到 ctx 取消或回调返回错误。
// deviceID 为 DefaultDeviceID 或 0 时使用系统默认输入设备（WAVE_MAPPER）；
// 指定设备打开失败时回退到 WAVE_MAPPER。
func CaptureRecordDevice(ctx context.Context, sampleRate, channels, frameDurationMs int, deviceID uint32, onFrame func([]byte) error) error {
	c := newCaptureWithDevice(sampleRate, channels, frameDurationMs, deviceID, true)
	return captureRecordLoop(ctx, c, onFrame)
}

func captureRecordLoop(ctx context.Context, c *Capture, onFrame func([]byte) error) error {
	if err := c.Start(); err != nil {
		return fmt.Errorf("start capture: %w", err)
	}
	defer c.Close()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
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

// SimpleCaptureRecord 保留旧接口：按固定时长采集。
func SimpleCaptureRecord(sampleRate, channels, frameDurationMs, durationSec int, onFrame func([]byte) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(durationSec)*time.Second)
	defer cancel()
	err := CaptureRecord(ctx, sampleRate, channels, frameDurationMs, onFrame)
	if errors.Is(err, context.DeadlineExceeded) {
		return nil
	}
	return err
}
