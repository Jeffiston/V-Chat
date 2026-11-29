package sound

import (
	"encoding/binary"
	"testing"
	"time"
)

func TestSoundsDecode(t *testing.T) {
	for _, name := range Names {
		b := WAV(name)
		if len(b) < 44 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
			t.Fatalf("%s: not a WAV", name)
		}
		if got := binary.LittleEndian.Uint32(b[4:]); int(got) != len(b)-8 {
			t.Errorf("%s: RIFF size %d, file %d", name, got, len(b))
		}
		if ch := binary.LittleEndian.Uint16(b[22:]); ch != 2 {
			t.Errorf("%s: %d channels", name, ch)
		}
		if rate := binary.LittleEndian.Uint32(b[24:]); rate != 44100 && rate != 48000 {
			t.Errorf("%s: sample rate %d", name, rate)
		}
		if l := Length(name); l < 500*time.Millisecond || l > 4*time.Second {
			t.Errorf("%s: %s long", name, l)
		}
		if !Valid(name) {
			t.Errorf("%s not valid", name)
		}
	}
	if !Valid(Default) || Default != "long1" {
		t.Errorf("default %q", Default)
	}
	if WAV("chirp") != nil || Valid("chirp") || !Valid(Off) || Length(Off) != 0 {
		t.Error("validation")
	}
	if err := Play(Off); err != nil {
		t.Error(err)
	}
}
