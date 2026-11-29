package icon

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"testing"
)

func TestPNGDecodes(t *testing.T) {
	for _, badge := range []bool{false, true} {
		img, err := png.Decode(bytes.NewReader(PNG(64, badge)))
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds().Dx() != 64 {
			t.Fatalf("size %v", img.Bounds())
		}
		// Center is the bubble (opaque), corner is transparent.
		if _, _, _, a := img.At(32, 32).RGBA(); a == 0 {
			t.Error("center should be opaque")
		}
		if _, _, _, a := img.At(0, 63).RGBA(); a != 0 && !badge {
			t.Error("corner should be transparent")
		}
	}
	// The badge is red in the top-right corner.
	img, _ := png.Decode(bytes.NewReader(PNG(64, true)))
	r, g, _, _ := img.At(51, 13).RGBA()
	if r>>8 < 200 || g>>8 > 100 {
		t.Errorf("badge not red: r=%d g=%d", r>>8, g>>8)
	}
}

func TestICOHeader(t *testing.T) {
	ico := ICO(false)
	var hdr [3]uint16
	if err := binary.Read(bytes.NewReader(ico), binary.LittleEndian, &hdr); err != nil {
		t.Fatal(err)
	}
	if hdr[0] != 0 || hdr[1] != 1 || hdr[2] != 5 {
		t.Fatalf("header = %v", hdr)
	}
	// First entry: 16x16, data offset within file.
	if ico[6] != 16 || ico[7] != 16 {
		t.Fatalf("first entry size %dx%d", ico[6], ico[7])
	}
	size := binary.LittleEndian.Uint32(ico[6+8:])
	off := binary.LittleEndian.Uint32(ico[6+12:])
	if int(off+size) > len(ico) || size != 40+16*16*4+4*16 {
		t.Fatalf("bad entry: size=%d off=%d len=%d", size, off, len(ico))
	}
}

func TestInverted(t *testing.T) {
	norm, _ := png.Decode(bytes.NewReader(PNG(64, true)))
	inv, _ := png.Decode(bytes.NewReader(PNGInverted(64, true)))
	// A bubble pixel below the "V": blue normally, amber when inverted.
	r, g, b, _ := norm.At(32, 51).RGBA()
	ri, gi, bi, _ := inv.At(32, 51).RGBA()
	if !(b>>8 > 200 && r>>8 < 80) || !(ri>>8 > 200 && bi>>8 < 40) || gi>>8+g>>8 < 200 {
		t.Errorf("bubble: normal=(%d,%d,%d) inverted=(%d,%d,%d)", r>>8, g>>8, b>>8, ri>>8, gi>>8, bi>>8)
	}
	// The red badge is the same in both.
	if norm.At(51, 13) != inv.At(51, 13) {
		t.Error("badge changed colour")
	}
	if len(ICOInverted(true)) != len(ICO(true)) {
		t.Error("ICO sizes differ")
	}
}
