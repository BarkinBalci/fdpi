// Package icon draws fdpi's mark, the blind eye, in code: an eye sliced in
// two with the halves pushed apart, so it can't see. While fdpi is paused
// it is a whole grey eye instead.
package icon

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"

	"golang.org/x/image/vector"
)

var (
	Violet = color.NRGBA{0x8B, 0x6C, 0xFF, 0xff} // the eye while active
	Grey   = color.NRGBA{0x8A, 0x8D, 0x96, 0xff} // the eye while paused
	Ink    = color.NRGBA{0x0E, 0x0F, 0x12, 0xff} // app icon tile
)

// pen draws in the mark's 64×64 design space onto a size×size rasterizer.
type pen struct {
	r      *vector.Rasterizer
	scale  float32
	dx, dy float32
}

func (p pen) pt(x, y float32) (float32, float32) { return (x + p.dx) * p.scale, (y + p.dy) * p.scale }
func (p pen) move(x, y float32)                  { p.r.MoveTo(p.pt(x, y)) }
func (p pen) line(x, y float32)                  { p.r.LineTo(p.pt(x, y)) }
func (p pen) quad(cx, cy, x, y float32) {
	ax, ay := p.pt(cx, cy)
	bx, by := p.pt(x, y)
	p.r.QuadTo(ax, ay, bx, by)
}
func (p pen) cube(ax, ay, bx, by, x, y float32) {
	x1, y1 := p.pt(ax, ay)
	x2, y2 := p.pt(bx, by)
	x3, y3 := p.pt(x, y)
	p.r.CubeTo(x1, y1, x2, y2, x3, y3)
}

// k is the cubic Bézier constant for a quarter circle.
const k = 0.5523

// lid is the upper (up=true) or lower half of the eye's outline.
func lid(p pen, up bool) {
	cy := float32(5)
	if !up {
		cy = 59
	}
	p.move(5, 32)
	p.quad(32, cy, 59, 32)
	p.r.ClosePath()
}

// pupilHalf is the upper or lower half of a radius-10 pupil at (32,32).
func pupilHalf(p pen, up bool) {
	s := float32(-1)
	if !up {
		s = 1
	}
	p.move(22, 32)
	p.cube(22, 32+s*10*k, 32-10*k, 32+s*10, 32, 32+s*10)
	p.cube(32+10*k, 32+s*10, 42, 32+s*10*k, 42, 32)
	p.r.ClosePath()
}

func fill(dst *image.NRGBA, c color.Color, shape func(pen), scale, dx, dy float32) {
	b := dst.Bounds()
	r := vector.NewRasterizer(b.Dx(), b.Dy())
	shape(pen{r: r, scale: scale, dx: dx, dy: dy})
	r.Draw(dst, b, image.NewUniform(c), image.Point{})
}

// cut makes dst transparent inside the shape, keeping its edges smooth.
func cut(dst *image.NRGBA, shape func(pen), scale, dx, dy float32) {
	b := dst.Bounds()
	mask := image.NewAlpha(b)
	r := vector.NewRasterizer(b.Dx(), b.Dy())
	shape(pen{r: r, scale: scale, dx: dx, dy: dy})
	r.Draw(mask, b, image.Opaque, image.Point{})
	for i, m := range mask.Pix {
		if m == 0 {
			continue
		}
		// NRGBA is not premultiplied, so only alpha changes.
		a := &dst.Pix[i*4+3]
		*a = uint8(uint32(*a) * uint32(255-m) / 255)
	}
}

// drawEye paints the eye into dst, scaled so 64 design units span span px,
// offset by off px. The pupil is cut out (transparent) unless pupil is set.
func drawEye(dst *image.NRGBA, paused bool, span, off float32, pupil color.Color) {
	s := span / 64
	o := off / s
	pupilAt := func(shape func(pen), dx, dy float32) {
		if pupil == nil {
			cut(dst, shape, s, dx, dy)
		} else {
			fill(dst, pupil, shape, s, dx, dy)
		}
	}
	if paused {
		fill(dst, Grey, func(p pen) { lid(p, true); lid(p, false) }, s, o, o)
		pupilAt(func(p pen) { pupilHalf(p, true); pupilHalf(p, false) }, o, o)
		return
	}
	for _, up := range []bool{true, false} {
		dx, dy := float32(4), float32(-2.5) // the halves are pushed apart
		if !up {
			dx, dy = -4, 2.5
		}
		fill(dst, Violet, func(p pen) { lid(p, up) }, s, o+dx, o+dy)
		pupilAt(func(p pen) { pupilHalf(p, up) }, o+dx, o+dy)
	}
}

// Tray draws the bare eye for the notification area, on a transparent
// background so it suits light and dark taskbars.
func Tray(size int, paused bool) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	drawEye(img, paused, float32(size), 0, nil)
	return img
}

// App draws the app icon: the eye on a rounded ink tile.
func App(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	f := float32(size)
	rad := f * 14 / 64
	r := vector.NewRasterizer(size, size)
	r.MoveTo(rad, 0)
	r.LineTo(f-rad, 0)
	r.QuadTo(f, 0, f, rad)
	r.LineTo(f, f-rad)
	r.QuadTo(f, f, f-rad, f)
	r.LineTo(rad, f)
	r.QuadTo(0, f, 0, f-rad)
	r.LineTo(0, rad)
	r.QuadTo(0, 0, rad, 0)
	r.ClosePath()
	r.Draw(img, img.Bounds(), image.NewUniform(Ink), image.Point{})
	drawEye(img, false, f*0.8, f*0.1, Ink)
	return img
}

// PNG encodes an image as PNG bytes.
func PNG(img image.Image) []byte {
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

// ICO returns a Windows .ico file holding the app icon at several sizes.
func ICO() []byte {
	sizes := []int{16, 24, 32, 48, 64, 256}
	images := make([][]byte, len(sizes))
	for i, s := range sizes {
		images[i] = PNG(App(s))
	}
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, [3]uint16{0, 1, uint16(len(sizes))}) // reserved, type=icon, count
	offset := 6 + 16*len(sizes)
	for i, s := range sizes {
		dim := byte(s)
		if s >= 256 {
			dim = 0 // 0 means 256 in an icon directory
		}
		b.Write([]byte{dim, dim, 0, 0})
		binary.Write(&b, binary.LittleEndian, [2]uint16{1, 32}) // planes, bits per pixel
		binary.Write(&b, binary.LittleEndian, [2]uint32{uint32(len(images[i])), uint32(offset)})
		offset += len(images[i])
	}
	for _, img := range images {
		b.Write(img)
	}
	return b.Bytes()
}
