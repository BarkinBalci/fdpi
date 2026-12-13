package icon

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"testing"
)

func TestPNGDecodes(t *testing.T) {
	for _, paused := range []bool{false, true} {
		img, err := png.Decode(bytes.NewReader(PNG(32, paused)))
		if err != nil {
			t.Fatal(err)
		}
		if b := img.Bounds(); b.Dx() != 32 || b.Dy() != 32 {
			t.Fatalf("size %v", b)
		}
		if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
			t.Error("corner should be transparent")
		}
		if _, _, _, a := img.At(16, 4).RGBA(); a == 0 {
			t.Error("inside of the circle should be filled")
		}
	}
}

func TestICOStructure(t *testing.T) {
	b := ICO(false)
	var hdr [3]uint16
	binary.Read(bytes.NewReader(b), binary.LittleEndian, &hdr)
	if hdr[0] != 0 || hdr[1] != 1 || hdr[2] == 0 {
		t.Fatalf("bad header %v", hdr)
	}
	for i := range int(hdr[2]) {
		e := b[6+16*i:]
		size := binary.LittleEndian.Uint32(e[8:])
		off := binary.LittleEndian.Uint32(e[12:])
		if int(off+size) > len(b) || !bytes.HasPrefix(b[off:], []byte("\x89PNG")) {
			t.Fatalf("entry %d does not point at a PNG", i)
		}
	}
}
