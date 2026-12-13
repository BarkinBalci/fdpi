package icon

import (
	"image"
	"image/color"
	"image/draw"
	"os"
	"testing"
)

// TestWritePreview writes a contact sheet when FDPI_ICON_PREVIEW is set,
// for eyeballing the icon at real sizes on light and dark backgrounds.
func TestWritePreview(t *testing.T) {
	out := os.Getenv("FDPI_ICON_PREVIEW")
	if out == "" {
		t.Skip("set FDPI_ICON_PREVIEW=file.png to write a preview")
	}
	sheet := image.NewNRGBA(image.Rect(0, 0, 560, 240))
	draw.Draw(sheet, image.Rect(0, 0, 560, 120), image.NewUniform(color.NRGBA{0x20, 0x20, 0x20, 0xff}), image.Point{}, draw.Src)
	draw.Draw(sheet, image.Rect(0, 120, 560, 240), image.NewUniform(color.NRGBA{0xF3, 0xF3, 0xF3, 0xff}), image.Point{}, draw.Src)
	x := 12
	for _, s := range []int{16, 20, 24, 32, 48} {
		for row, y := range []int{0, 120} {
			_ = row
			draw.Draw(sheet, image.Rect(x, y+20, x+s, y+20+s), Tray(s, false), image.Point{}, draw.Over)
			draw.Draw(sheet, image.Rect(x, y+70, x+s, y+70+s), Tray(s, true), image.Point{}, draw.Over)
		}
		x += s + 16
	}
	draw.Draw(sheet, image.Rect(300, 12, 396, 108), App(96), image.Point{}, draw.Over)
	draw.Draw(sheet, image.Rect(410, 40, 458, 88), App(48), image.Point{}, draw.Over)
	draw.Draw(sheet, image.Rect(470, 56, 486, 72), App(16), image.Point{}, draw.Over)
	draw.Draw(sheet, image.Rect(300, 132, 396, 228), App(96), image.Point{}, draw.Over)
	if err := os.WriteFile(out, PNG(sheet), 0o644); err != nil {
		t.Fatal(err)
	}
}
