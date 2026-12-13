package icon

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"testing"
)

func TestTrayEye(t *testing.T) {
	for _, paused := range []bool{false, true} {
		img := Tray(64, paused)
		if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
			t.Error("corner should be transparent")
		}
		if _, _, _, a := img.At(32, 32).RGBA(); a != 0 {
			t.Error("the pupil should be cut out")
		}
		if _, _, _, a := img.At(20, 26).RGBA(); a == 0 {
			t.Error("the upper lid should be filled")
		}
	}
	// Active: the halves are pushed apart, so there's a gap on the
	// midline at the left edge of the upper half.
	if _, _, _, a := Tray(64, false).At(6, 32).RGBA(); a != 0 {
		t.Error("split eye should leave a gap where the halves part")
	}
}

func TestAppIconTile(t *testing.T) {
	img := App(64)
	if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
		t.Error("rounded corner should be transparent")
	}
	if c := img.NRGBAAt(32, 4); c != Ink {
		t.Errorf("tile should be ink, got %v", c)
	}
	if c := img.NRGBAAt(32, 32); c != Ink {
		t.Errorf("pupil should show the ink tile, got %v", c)
	}
}

func TestICOStructure(t *testing.T) {
	b := ICO()
	var hdr [3]uint16
	binary.Read(bytes.NewReader(b), binary.LittleEndian, &hdr)
	if hdr[0] != 0 || hdr[1] != 1 || hdr[2] == 0 {
		t.Fatalf("bad header %v", hdr)
	}
	for i := range int(hdr[2]) {
		e := b[6+16*i:]
		size := binary.LittleEndian.Uint32(e[8:])
		off := binary.LittleEndian.Uint32(e[12:])
		if int(off+size) > len(b) {
			t.Fatalf("entry %d out of range", i)
		}
		if _, err := png.Decode(bytes.NewReader(b[off : off+size])); err != nil {
			t.Fatalf("entry %d: %v", i, err)
		}
	}
}
