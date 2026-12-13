//go:build windows

package tray

import (
	"testing"
	"unsafe"
)

// The structs passed to Windows must match the C layout exactly, or
// Windows reads garbage. These sizes are from the Windows SDK (64-bit).
func TestStructSizes(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("sizes below are for 64-bit Windows")
	}
	for name, got := range map[string]uintptr{
		"NOTIFYICONDATAW": unsafe.Sizeof(notifyIconData{}),
		"WNDCLASSEXW":     unsafe.Sizeof(wndClassEx{}),
		"MSG":             unsafe.Sizeof(msg{}),
	} {
		want := map[string]uintptr{"NOTIFYICONDATAW": 976, "WNDCLASSEXW": 80, "MSG": 48}[name]
		if got != want {
			t.Errorf("%s is %d bytes, Windows expects %d", name, got, want)
		}
	}
}

func TestMakeIcon(t *testing.T) {
	h := makeIcon(32, false)
	if h == 0 {
		t.Fatal("Windows rejected the icon image")
	}
	procDestroyIcon.Call(h)
}
