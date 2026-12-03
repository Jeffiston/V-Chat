package update

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
)

func TestCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.4.0", "0.3.9", 1}, {"0.4.0", "0.4.0", 0}, {"0.10.0", "0.9.9", 1}, {"1.0", "1.0.0", 0},
		{"0.4.0", "0.4.0-rc1", 1}, {"0.4.0-rc2", "0.4.0-rc1", 1}, {"v0.4.1", "0.4.0", 1},
		{"0.3.5-dev", "0.4.0", -1}, {"garbage", "0.0.1", -1},
	}
	for _, c := range cases {
		if got := Compare(c.a, c.b); got != c.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestManifestSignVerify(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	m := &Manifest{Version: "0.4.0", Platform: "windows-amd64", SHA256: strings.Repeat("ab", 32), Size: 100, Released: 1}
	m.Sign(priv)
	if err := m.Verify(pub); err != nil {
		t.Fatal(err)
	}
	for name, tamper := range map[string]func(*Manifest){
		"version":  func(m *Manifest) { m.Version = "9.9.9" },
		"hash":     func(m *Manifest) { m.SHA256 = "ff" + m.SHA256[2:] },
		"size":     func(m *Manifest) { m.Size++ },
		"platform": func(m *Manifest) { m.Platform = "linux-amd64" },
	} {
		c := *m
		tamper(&c)
		if c.Verify(pub) == nil {
			t.Errorf("tampered %s accepted", name)
		}
	}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	if m.Verify(other) == nil {
		t.Error("accepted with another publisher key")
	}
	if m.Verify(nil) == nil {
		t.Error("accepted without a publisher key")
	}
	back, err := ParseManifest(m.JSON())
	if err != nil || back.Verify(pub) != nil {
		t.Fatalf("round trip: %v", err)
	}
}
