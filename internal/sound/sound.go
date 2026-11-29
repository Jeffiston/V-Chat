// Package sound provides V-Chat's notification sounds and plays them.
//
// The sounds are MP3 files embedded in the binary. They are decoded (pure
// Go) into WAV once, on first use, and played by the agent itself, so they
// also work while the chat window is closed.
package sound

import (
	"bytes"
	"embed"
	"encoding/binary"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/hajimehoshi/go-mp3"
)

//go:embed assets/*.mp3
var assets embed.FS

// Names lists the available sounds, in the order shown in settings.
var Names = []string{"long1", "short1", "short2", "short3", "short4"}

// Default is the sound used unless the user picks another one.
const Default = "long1"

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

type decoded struct {
	wav    []byte
	length time.Duration
	err    error
}

var (
	cacheMu sync.Mutex
	cache   = map[string]*decoded{}
)

func load(name string) *decoded {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if d, ok := cache[name]; ok {
		return d
	}
	d := &decoded{}
	if !Valid(name) || name == Off {
		d.err = fmt.Errorf("unknown sound %q", name)
	} else {
		d.wav, d.length, d.err = decodeMP3(name)
	}
	cache[name] = d
	return d
}

// decodeMP3 turns an embedded MP3 into a 16-bit stereo PCM WAV file.
func decodeMP3(name string) ([]byte, time.Duration, error) {
	data, err := assets.ReadFile("assets/" + name + ".mp3")
	if err != nil {
		return nil, 0, err
	}
	dec, err := mp3.NewDecoder(bytes.NewReader(data))
	if err != nil {
		return nil, 0, fmt.Errorf("decode %s: %w", name, err)
	}
	pcm, err := io.ReadAll(dec)
	if err != nil {
		return nil, 0, fmt.Errorf("decode %s: %w", name, err)
	}
	rate := dec.SampleRate()
	const channels, bytesPerSample = 2, 2 // go-mp3 always yields 16-bit stereo
	var w bytes.Buffer
	le := binary.LittleEndian
	w.WriteString("RIFF")
	_ = binary.Write(&w, le, uint32(36+len(pcm)))
	w.WriteString("WAVEfmt ")
	_ = binary.Write(&w, le, struct {
		Size                      uint32
		Format, Channels          uint16
		SampleRate, ByteRate      uint32
		BlockAlign, BitsPerSample uint16
	}{16, 1, channels, uint32(rate), uint32(rate * channels * bytesPerSample), channels * bytesPerSample, 16})
	w.WriteString("data")
	_ = binary.Write(&w, le, uint32(len(pcm)))
	w.Write(pcm)
	length := time.Duration(len(pcm)) * time.Second / time.Duration(rate*channels*bytesPerSample)
	return w.Bytes(), length, nil
}

// WAV returns the sound as a WAV file, or nil for an unknown name. The
// returned slice is shared and must not be modified.
func WAV(name string) []byte {
	return load(name).wav
}

// Length returns how long a sound plays (0 for Off or unknown names).
func Length(name string) time.Duration {
	return load(name).length
}

// Play plays a sound without blocking. Off is ignored.
func Play(name string) error {
	if name == Off {
		return nil
	}
	d := load(name)
	if d.err != nil {
		return d.err
	}
	return play(name, d.wav)
}
