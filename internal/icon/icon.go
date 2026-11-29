// Package icon draws the V-Chat icon (a speech bubble with a "V") in code,
// optionally with a red unread badge, and encodes it as PNG or ICO.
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
	bubbleColor = color.NRGBA{0x25, 0x63, 0xEB, 0xFF}
	glyphColor  = color.NRGBA{0xFF, 0xFF, 0xFF, 0xFF}
	badgeColor  = color.NRGBA{0xE5, 0x39, 0x35, 0xFF}
)

const samples = 4 // supersampling per axis for anti-aliasing

// Draw renders the icon at size×size pixels.
func Draw(size int, badge bool) *image.NRGBA { return draw(size, badge, false) }

// DrawInverted renders the icon with inverted colours (an amber bubble with
// a black "V"); the red unread badge keeps its colour. The tray alternates
// it with the normal icon to blink while there are unread messages.
func DrawInverted(size int, badge bool) *image.NRGBA { return draw(size, badge, true) }

func draw(size int, badge, invert bool) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var r, g, b, a float64
			for sy := 0; sy < samples; sy++ {
				for sx := 0; sx < samples; sx++ {
					px := (float64(x) + (float64(sx)+0.5)/samples) / float64(size)
					py := (float64(y) + (float64(sy)+0.5)/samples) / float64(size)
					if c, ok := shade(px, py, badge, invert); ok {
						r += float64(c.R)
						g += float64(c.G)
						b += float64(c.B)
						a++
					}
				}
			}
			if a == 0 {
				continue
			}
			n := float64(samples * samples)
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(r / a), G: uint8(g / a), B: uint8(b / a), A: uint8(math.Round(255 * a / n)),
			})
		}
	}
	return img
}

// shade returns the color at normalized point (x, y), or false if transparent.
func shade(x, y float64, badge, invert bool) (color.NRGBA, bool) {
	if badge {
		if dist(x, y, 0.80, 0.20) < 0.19 {
			return badgeColor, true
		}
		if dist(x, y, 0.80, 0.20) < 0.25 {
			return color.NRGBA{}, false // transparent ring separating badge from bubble
		}
	}
	inBubble := dist(x, y, 0.5, 0.46) < 0.42 || inTriangle(x, y, 0.18, 0.62, 0.40, 0.84, 0.10, 0.95)
	if !inBubble {
		return color.NRGBA{}, false
	}
	// "V" glyph: two thick strokes meeting at the bottom.
	const w = 0.075
	if segDist(x, y, 0.33, 0.28, 0.5, 0.64) < w || segDist(x, y, 0.67, 0.28, 0.5, 0.64) < w {
		return inverted(glyphColor, invert), true
	}
	return inverted(bubbleColor, invert), true
}

func inverted(c color.NRGBA, on bool) color.NRGBA {
	if !on {
		return c
	}
	return color.NRGBA{R: 255 - c.R, G: 255 - c.G, B: 255 - c.B, A: c.A}
}

func dist(x, y, cx, cy float64) float64 { return math.Hypot(x-cx, y-cy) }

func segDist(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	t := ((px-ax)*dx + (py-ay)*dy) / (dx*dx + dy*dy)
	t = math.Max(0, math.Min(1, t))
	return math.Hypot(px-(ax+t*dx), py-(ay+t*dy))
}

func inTriangle(px, py, ax, ay, bx, by, cx, cy float64) bool {
	s := func(x1, y1, x2, y2, x3, y3 float64) float64 { return (x1-x3)*(y2-y3) - (x2-x3)*(y1-y3) }
	d1, d2, d3 := s(px, py, ax, ay, bx, by), s(px, py, bx, by, cx, cy), s(px, py, cx, cy, ax, ay)
	neg := d1 < 0 || d2 < 0 || d3 < 0
	pos := d1 > 0 || d2 > 0 || d3 > 0
	return !(neg && pos)
}

// PNG returns the icon encoded as PNG.
func PNG(size int, badge bool) []byte { return encodePNG(Draw(size, badge)) }

// PNGInverted returns the colour-inverted icon encoded as PNG.
func PNGInverted(size int, badge bool) []byte { return encodePNG(DrawInverted(size, badge)) }

func encodePNG(img image.Image) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// ICO returns a Windows .ico with 16, 24, 32, 48 and 64 px images (32-bit BMP).
func ICO(badge bool) []byte { return encodeICO(func(s int) *image.NRGBA { return Draw(s, badge) }) }

// ICOInverted returns the colour-inverted icon as a Windows .ico.
func ICOInverted(badge bool) []byte {
	return encodeICO(func(s int) *image.NRGBA { return DrawInverted(s, badge) })
}

func encodeICO(render func(size int) *image.NRGBA) []byte {
	sizes := []int{16, 24, 32, 48, 64}
	var images [][]byte
	for _, s := range sizes {
		images = append(images, dib(render(s)))
	}
	var buf bytes.Buffer
	le := binary.LittleEndian
	_ = binary.Write(&buf, le, [3]uint16{0, 1, uint16(len(sizes))})
	offset := 6 + 16*len(sizes)
	for i, s := range sizes {
		_ = binary.Write(&buf, le, struct {
			W, H, Colors, Reserved uint8
			Planes, BitCount       uint16
			Size, Offset           uint32
		}{uint8(s), uint8(s), 0, 0, 1, 32, uint32(len(images[i])), uint32(offset)})
		offset += len(images[i])
	}
	for _, im := range images {
		buf.Write(im)
	}
	return buf.Bytes()
}

// dib encodes img as a BITMAPINFOHEADER + BGRA pixels (bottom-up) + AND mask.
func dib(img *image.NRGBA) []byte {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	var buf bytes.Buffer
	le := binary.LittleEndian
	_ = binary.Write(&buf, le, struct {
		Size                   uint32
		Width, Height          int32
		Planes, BitCount       uint16
		Compression, SizeImage uint32
		XPPM, YPPM             int32
		ClrUsed, ClrImportant  uint32
	}{40, int32(w), int32(2 * h), 1, 32, 0, 0, 0, 0, 0, 0})
	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, y)
			buf.Write([]byte{c.B, c.G, c.R, c.A})
		}
	}
	maskRow := ((w + 31) / 32) * 4
	buf.Write(make([]byte, maskRow*h))
	return buf.Bytes()
}
