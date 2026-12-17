//go:build windows

package mic

import (
	"sync"
	"testing"
	"unsafe"
)

func TestWaveInCapsWLayout(t *testing.T) {
	if got := unsafe.Sizeof(waveInCapsW{}); got != 80 {
		t.Fatalf("sizeof(waveInCapsW) = %d, want 80", got)
	}
	var caps waveInCapsW
	cases := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"szPname", unsafe.Offsetof(caps.szPname), 8},
		{"dwFormats", unsafe.Offsetof(caps.dwFormats), 72},
		{"wChannels", unsafe.Offsetof(caps.wChannels), 76},
		{"wReserved1", unsafe.Offsetof(caps.wReserved1), 78},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("offset of %s = %d, want %d", c.name, c.got, c.want)
		}
	}
}

func TestPreferredDeviceIDAtomic(t *testing.T) {
	old := PreferredDeviceID()
	defer SetPreferredDeviceID(old)

	for _, id := range []uint32{0, 1, DefaultDeviceID, 42} {
		SetPreferredDeviceID(id)
		if got := PreferredDeviceID(); got != id {
			t.Fatalf("PreferredDeviceID() = %d after Set(%d), want %d", got, id, id)
		}
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(v uint32) {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				SetPreferredDeviceID(v)
				_ = PreferredDeviceID()
			}
		}(uint32(i))
	}
	wg.Wait()
}

func TestListDevicesNoError(t *testing.T) {
	devs, err := ListDevices()
	if err != nil {
		t.Fatalf("ListDevices() error: %v", err)
	}
	if devs == nil {
		t.Fatal("ListDevices() returned nil slice")
	}
	defaults := 0
	for i, d := range devs {
		if d.Name == "" {
			t.Errorf("device %d (%d) has empty name", i, d.ID)
		}
		if d.IsDefault {
			defaults++
		}
	}
	if len(devs) > 0 && defaults != 1 {
		t.Fatalf("ListDevices() marked %d default devices, want exactly 1", defaults)
	}
}
