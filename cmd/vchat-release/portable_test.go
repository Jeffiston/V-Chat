package main

import (
	"archive/zip"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Jeffiston/V-Chat/internal/config"
	"github.com/Jeffiston/V-Chat/internal/update"
)

func signFake(t *testing.T, exe string) ed25519.PublicKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hash, size, err := update.HashFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	m := &update.Manifest{Version: "1.2.3", Platform: "windows-amd64", SHA256: hash, Size: size, Released: 1}
	m.Sign(priv)
	if err := os.WriteFile(update.SigPath(exe), m.JSON(), 0o644); err != nil {
		t.Fatal(err)
	}
	return pub
}

func readZip(t *testing.T, path string) map[string]string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	files := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = string(b)
	}
	return files
}

func TestPortableZip(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "vchat.exe")
	if err := os.WriteFile(exe, []byte("MZ fake program 1.2.3"), 0o755); err != nil {
		t.Fatal(err)
	}
	pub := signFake(t, exe)
	signed, err := checkSig(exe)
	if err != nil || !signed {
		t.Fatalf("checkSig = %v, %v", signed, err)
	}
	out := filepath.Join(dir, "p.zip")
	if err := writePortableZip(out, "V-Chat", "vchat.exe", exe, signed); err != nil {
		t.Fatal(err)
	}
	files := readZip(t, out)
	for _, name := range []string{"V-Chat/", "V-Chat/vchat.exe", "V-Chat/vchat.exe.sig", "V-Chat/" + config.PortableMarker} {
		if _, ok := files[name]; !ok {
			t.Errorf("zip lacks %s (has %v)", name, keys(files))
		}
	}
	if len(files) != 4 {
		t.Errorf("zip has %d entries, want 4: %v", len(files), keys(files))
	}
	if !strings.Contains(files["V-Chat/"+config.PortableMarker], "\r\n") {
		t.Error("marker for a Windows program should have CRLF line endings")
	}

	// Unpacked, the copy is portable and its signature still verifies.
	unpacked := filepath.Join(dir, "unpacked")
	if err := os.MkdirAll(unpacked, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if strings.HasSuffix(name, "/") {
			continue
		}
		p := filepath.Join(unpacked, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := filepath.Join(unpacked, "V-Chat", "vchat.exe")
	if d, ok := config.PortableDataDir(got); !ok || d != filepath.Join(unpacked, "V-Chat", "data") {
		t.Fatalf("unpacked copy: PortableDataDir = %q, %v", d, ok)
	}
	b, err := os.ReadFile(update.SigPath(got))
	if err != nil {
		t.Fatal(err)
	}
	m, err := update.ParseManifest(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Verify(pub); err != nil {
		t.Fatalf("signature in the zip does not verify: %v", err)
	}
	if hash, _, _ := update.HashFile(got); hash != m.SHA256 {
		t.Fatal("program in the zip does not match its signature")
	}
}

func TestPortableZipUnsignedAndMismatched(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "vchat")
	if err := os.WriteFile(exe, []byte("ELF fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	signed, err := checkSig(exe)
	if err != nil || signed {
		t.Fatalf("unsigned build: checkSig = %v, %v", signed, err)
	}
	out := filepath.Join(dir, "p.zip")
	if err := writePortableZip(out, "V-Chat", "vchat", exe, false); err != nil {
		t.Fatal(err)
	}
	files := readZip(t, out)
	if _, ok := files["V-Chat/vchat.sig"]; ok {
		t.Error("unsigned build got a .sig in the zip")
	}
	if strings.Contains(files["V-Chat/"+config.PortableMarker], "\r\n") {
		t.Error("marker for a non-Windows program should keep LF line endings")
	}

	signFake(t, exe)
	if err := os.WriteFile(exe, []byte("ELF rebuilt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := checkSig(exe); err == nil {
		t.Fatal("a signature of another build was accepted")
	}
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
