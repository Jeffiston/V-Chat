//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestRestartArgs(t *testing.T) {
	got := restartArgs([]string{"--data", "D", "--autostart", "on", "--name=Bob", "--update-check", "8s", "--no-tray"})
	want := []string{"--data", "D", "--no-tray", "--background"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := restartArgs([]string{"-background"}); !slices.Equal(got, []string{"-background"}) {
		t.Fatalf("got %q", got)
	}
}

// If the updated program does not come up, the previous version is
// restored and started again.
func TestRestartRollsBackBrokenUpdate(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "vchat")
	marker := filepath.Join(dir, "old-started")
	broken := "#!/bin/sh\nexit 3\n"
	previous := "#!/bin/sh\ntouch " + marker + "\n"
	os.WriteFile(exe, []byte(broken), 0o755)
	os.WriteFile(exe+".old", []byte(previous), 0o755)
	os.WriteFile(exe+".sig", []byte("new"), 0o644)
	os.WriteFile(exe+".sig.old", []byte("old"), 0o644)

	restartInto(dir, exe, nil, "9.9.9")

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("previous version was not started")
	}
	if b, _ := os.ReadFile(exe); string(b) != previous {
		t.Fatal("previous program not restored")
	}
	if b, _ := os.ReadFile(exe + ".sig"); string(b) != "old" {
		t.Fatal("previous manifest not restored")
	}
}
