//go:build linux || freebsd || openbsd || netbsd

package autostart

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const supported = true

func desktopFile() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "autostart", "v-chat.desktop")
}

// execQuote quotes an argument for the Exec key of a .desktop file.
func execQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\\\`, `"`, `\\"`, "`", "\\\\`", `$`, `\\$`)
	return `"` + r.Replace(s) + `"`
}

func enabled() bool {
	_, err := os.Stat(desktopFile())
	return err == nil
}

func enable(e Entry) error {
	parts := []string{execQuote(e.Exe)}
	for _, a := range e.Args {
		parts = append(parts, execQuote(a))
	}
	content := "[Desktop Entry]\nType=Application\nName=V-Chat\nComment=LAN messenger\n" +
		"Exec=" + strings.Join(parts, " ") + "\nTerminal=false\nX-GNOME-Autostart-enabled=true\n"
	path := desktopFile()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

func disable() error {
	if err := os.Remove(desktopFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
