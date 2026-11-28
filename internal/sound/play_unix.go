//go:build !windows

package sound

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// play writes the WAV to a temporary file (once) and plays it with the
// first available command-line player.
func play(name string, wav []byte) error {
	path := filepath.Join(os.TempDir(), "vchat-sound-"+name+".wav")
	if info, err := os.Stat(path); err != nil || info.Size() != int64(len(wav)) {
		if err := os.WriteFile(path, wav, 0o644); err != nil {
			return err
		}
	}
	players := [][]string{{"paplay"}, {"pw-play"}, {"aplay", "-q"}}
	if runtime.GOOS == "darwin" {
		players = [][]string{{"afplay"}}
	}
	for _, p := range players {
		if bin, err := exec.LookPath(p[0]); err == nil {
			cmd := exec.Command(bin, append(p[1:], path)...)
			if err := cmd.Start(); err != nil {
				return err
			}
			go cmd.Wait()
			return nil
		}
	}
	return errors.New("no audio player found (install pulseaudio-utils or alsa-utils)")
}
