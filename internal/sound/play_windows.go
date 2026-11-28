//go:build windows

package sound

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var procPlaySound = windows.NewLazySystemDLL("winmm.dll").NewProc("PlaySoundW")

const (
	sndAsync     = 0x0001
	sndNoDefault = 0x0002
	sndMemory    = 0x0004
)

// play uses winmm PlaySound from memory. The WAV slice stays alive in the
// package cache, as an asynchronous PlaySound requires.
func play(_ string, wav []byte) error {
	r, _, err := procPlaySound.Call(uintptr(unsafe.Pointer(&wav[0])), 0, sndMemory|sndAsync|sndNoDefault)
	if r == 0 {
		return err
	}
	return nil
}
