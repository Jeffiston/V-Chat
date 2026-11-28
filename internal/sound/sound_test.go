package sound

import (
	"encoding/binary"
	"testing"
)

func TestWAVs(t *testing.T) {
	for _, name := range Names {
		b := WAV(name)
		if len(b) < 44 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
			t.Fatalf("%s: not a WAV", name)
		}
		if got := binary.LittleEndian.Uint32(b[4:]); int(got) != len(b)-8 {
			t.Errorf("%s: RIFF size %d, file %d", name, got, len(b))
		}
		secs := float64(binary.LittleEndian.Uint32(b[40:])) / (rate * 2)
		if secs < 0.1 || secs > 0.6 {
			t.Errorf("%s: %.2fs long", name, secs)
		}
		if !Valid(name) {
			t.Errorf("%s not valid", name)
		}
	}
	if WAV("nope") != nil || Valid("nope") || !Valid(Off) {
		t.Error("validation")
	}
}
