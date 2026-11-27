//go:build linux

package autostart

import (
	"os"
	"strings"
	"testing"
)

func TestLinuxAutostart(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := &Manager{entry: Entry{Exe: "/opt/V Chat/vchat", Args: []string{"--background", "--data", `/home/a "b"/$x`}}}
	if m.Enabled() {
		t.Fatal("enabled before enabling")
	}
	if err := m.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(desktopFile())
	want := `Exec="/opt/V Chat/vchat" "--background" "--data" "/home/a \\"b\\"/\\$x"`
	if !m.Enabled() || !strings.Contains(string(b), want) {
		t.Fatalf("desktop file:\n%s\nwant line %s", b, want)
	}
	if err := m.SetEnabled(false); err != nil || m.Enabled() {
		t.Fatalf("disable: %v", err)
	}
	if err := m.SetEnabled(false); err != nil {
		t.Fatalf("disable twice: %v", err)
	}
}
