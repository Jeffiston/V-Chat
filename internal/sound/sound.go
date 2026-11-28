// Package sound generates V-Chat's notification sounds and plays them.
//
// The sounds are short, high-pitched tones that cut through a noisy office.
// They are synthesized in code (16-bit mono WAV), so there are no binary
// assets, and played by the agent itself so they also work while the chat
// window is closed.
package sound

import (
	"bytes"
	"encoding/binary"
	"math"
	"sync"
)

// Names lists the available sounds, in the order shown in settings.
var Names = []string{"ping", "chirp", "triple", "chime"}

// Off disables sounds.
const Off = "off"

// Valid reports whether name is a sound name or Off.
func Valid(name string) bool {
	if name == Off {
		return true
	}
	for _, n := range Names {
		if n == name {
			return true
		}
	}
	return false
}

const rate = 44100

// note is a tone of freq Hz starting at start seconds, lasting dur seconds.
type note struct {
	freq, start, dur float64
}

var recipes = map[string][]note{
	// A single bright ping.
	"ping": {{2637, 0, 0.30}},
	// Two rising chirps.
	"chirp": {{2093, 0, 0.11}, {2794, 0.13, 0.16}},
	// Three short, sharp beeps.
	"triple": {{3136, 0, 0.07}, {3136, 0.11, 0.07}, {3136, 0.22, 0.09}},
	// A quick rising arpeggio.
	"chime": {{1760, 0, 0.16}, {2349, 0.09, 0.16}, {3136, 0.18, 0.28}},
}

var (
	cacheMu sync.Mutex
	cache   = map[string][]byte{}
)

// WAV returns the sound as a WAV file, or nil for an unknown name. The
// returned slice is shared and must not be modified.
func WAV(name string) []byte {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if b, ok := cache[name]; ok {
		return b
	}
	notes, ok := recipes[name]
	if !ok {
		return nil
	}
	b := synth(notes)
	cache[name] = b
	return b
}

func synth(notes []note) []byte {
	var end float64
	for _, n := range notes {
		end = math.Max(end, n.start+n.dur)
	}
	samples := make([]float64, int((end+0.02)*rate))
	for _, n := range notes {
		first := int(n.start * rate)
		count := int(n.dur * rate)
		for i := 0; i < count && first+i < len(samples); i++ {
			t := float64(i) / rate
			// 4 ms attack, exponential decay; a little 2nd harmonic for brightness.
			env := math.Min(1, t/0.004) * math.Exp(-t*6/n.dur)
			v := math.Sin(2*math.Pi*n.freq*t) + 0.25*math.Sin(4*math.Pi*n.freq*t)
			samples[first+i] += 0.55 * env * v
		}
	}
	var pcm bytes.Buffer
	for _, s := range samples {
		s = math.Max(-1, math.Min(1, s))
		_ = binary.Write(&pcm, binary.LittleEndian, int16(s*32767))
	}
	var w bytes.Buffer
	le := binary.LittleEndian
	w.WriteString("RIFF")
	_ = binary.Write(&w, le, uint32(36+pcm.Len()))
	w.WriteString("WAVEfmt ")
	_ = binary.Write(&w, le, struct {
		Size                      uint32
		Format, Channels          uint16
		SampleRate, ByteRate      uint32
		BlockAlign, BitsPerSample uint16
	}{16, 1, 1, rate, rate * 2, 2, 16})
	w.WriteString("data")
	_ = binary.Write(&w, le, uint32(pcm.Len()))
	w.Write(pcm.Bytes())
	return w.Bytes()
}

// Play plays a sound without blocking. Unknown names and Off are ignored.
func Play(name string) error {
	b := WAV(name)
	if b == nil {
		return nil
	}
	return play(name, b)
}
