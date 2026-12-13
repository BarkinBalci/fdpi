// Package icon draws fdpi's icon in code: a circle holding two offset bars,
// a connection split in two. Blue while active, grey while paused.
package icon

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
)

var (
	activeColor = color.NRGBA{0x25, 0x63, 0xeb, 0xff}
	pausedColor = color.NRGBA{0x6b, 0x72, 0x80, 0xff}
)

// Draw renders the icon at size×size pixels, anti-aliased by sampling each
// pixel on a 4×4 grid.
func Draw(size int, paused bool) *image.NRGBA {
	bg := activeColor
	if paused {
		bg = pausedColor
	}
	const ss = 4
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	n := float64(size * ss)
	for y := range size {
		for x := range size {
			var inBG, inFG int
			for sy := range ss {
				for sx := range ss {
					px := (float64(x*ss+sx) + 0.5) / n
					py := (float64(y*ss+sy) + 0.5) / n
					if math.Hypot(px-0.5, py-0.5) > 0.47 {
						continue
					}
					inBG++
					if capsule(px, py, 0.29, 0.51, 0.37, 0.075) || capsule(px, py, 0.49, 0.71, 0.63, 0.075) {
						inFG++
					}
				}
			}
			if inBG == 0 {
				continue
			}
			f := float64(inFG) / float64(inBG) // share of white inside the circle
			mix := func(c uint8) uint8 { return uint8(float64(c)*(1-f) + 255*f + 0.5) }
			img.SetNRGBA(x, y, color.NRGBA{mix(bg.R), mix(bg.G), mix(bg.B), uint8(inBG * 255 / (ss * ss))})
		}
	}
	return img
}

// capsule reports whether (px,py) lies in a horizontal bar with round ends
// from x0 to x1 at height y and radius r.
func capsule(px, py, x0, x1, y, r float64) bool {
	cx := math.Max(x0, math.Min(x1, px))
	return math.Hypot(px-cx, py-y) <= r
}

// PNG returns the icon at one size as PNG bytes.
func PNG(size int, paused bool) []byte {
	var b bytes.Buffer
	png.Encode(&b, Draw(size, paused))
	return b.Bytes()
}

// ICO returns a Windows .ico file holding the icon at several sizes.
func ICO(paused bool) []byte {
	sizes := []int{16, 24, 32, 48, 64, 256}
	images := make([][]byte, len(sizes))
	for i, s := range sizes {
		images[i] = PNG(s, paused)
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
