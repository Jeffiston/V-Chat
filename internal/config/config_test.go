package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPortableDataDir(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "vchat.exe")
	if err := os.WriteFile(exe, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if d, ok := PortableDataDir(exe); ok {
		t.Fatalf("no marker: got portable %q", d)
	}

	// A folder with the marker's name does not count.
	marker := filepath.Join(dir, PortableMarker)
	if err := os.Mkdir(marker, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, ok := PortableDataDir(exe); ok {
		t.Fatal("a folder named like the marker made the copy portable")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	// An empty marker file is enough.
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	d, ok := PortableDataDir(exe)
	if !ok || d != filepath.Join(dir, PortableDataFolder) {
		t.Fatalf("got %q, %v; want %q", d, ok, filepath.Join(dir, PortableDataFolder))
	}

	if _, ok := PortableDataDir(""); ok {
		t.Fatal("empty program path counted as portable")
	}
}

func TestWritable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")
	if err := Writable(dir); err != nil {
		t.Fatalf("Writable: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("Writable left files behind: %v", entries)
	}
}
