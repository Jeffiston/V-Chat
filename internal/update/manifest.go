// Package update spreads new V-Chat versions over the LAN, peer to peer.
//
// A release is an executable plus a manifest (<exe>.sig) signed with the
// publisher's Ed25519 key. Every build embeds the publisher's public key
// (publisher.pub) and only installs packages whose manifest carries a valid
// signature and whose bytes match the signed SHA-256, so no one on the
// network can push a modified program. Builds without a valid manifest
// (development builds) never install or serve updates.
package update

import (
	"crypto/ed25519"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// Manifest describes one signed release package.
type Manifest struct {
	Version  string `json:"version"`  // e.g. 0.4.0
	Platform string `json:"platform"` // GOOS-GOARCH, e.g. windows-amd64
	SHA256   string `json:"sha256"`   // of the executable
	Size     int64  `json:"size"`
	Released int64  `json:"released"` // unix ms, informational
	Sig      string `json:"sig"`      // base64 Ed25519 signature
}

func (m *Manifest) signingBytes() []byte {
	return []byte(fmt.Sprintf("vchat-release\n%s\n%s\n%s\n%d\n%d", m.Version, m.Platform, m.SHA256, m.Size, m.Released))
}

// Sign signs the manifest with the publisher's private key.
func (m *Manifest) Sign(priv ed25519.PrivateKey) {
	m.Sig = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, m.signingBytes()))
}

// Verify checks the signature and the fields' format.
func (m *Manifest) Verify(pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize {
		return errors.New("no publisher key in this build")
	}
	if _, err := parseVersion(m.Version); err != nil {
		return err
	}
	if len(m.SHA256) != 64 || m.Size <= 0 || !strings.Contains(m.Platform, "-") {
		return errors.New("malformed manifest")
	}
	if _, err := hex.DecodeString(m.SHA256); err != nil {
		return errors.New("malformed manifest")
	}
	sig, err := base64.StdEncoding.DecodeString(m.Sig)
	if err != nil || !ed25519.Verify(pub, m.signingBytes(), sig) {
		return errors.New("invalid publisher signature")
	}
	return nil
}

// ParseManifest decodes a manifest (without verifying it).
func ParseManifest(b []byte) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("bad manifest: %w", err)
	}
	return &m, nil
}

// JSON encodes the manifest.
func (m *Manifest) JSON() []byte {
	b, _ := json.MarshalIndent(m, "", "  ")
	return b
}

// Platform is this build's platform, e.g. windows-amd64.
func Platform() string { return runtime.GOOS + "-" + runtime.GOARCH }

// HashFile returns the hex SHA-256 and size of a file.
func HashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// SigPath is where the manifest of an executable is kept.
func SigPath(exe string) string { return exe + ".sig" }

// ---- publisher key ----

//go:embed publisher.pub
var publisherFile string

// publisherKeyLD can be set with -ldflags "-X .../internal/update.publisherKeyLD=<base64>"
// (used by tests); it overrides publisher.pub.
var publisherKeyLD string

// PublisherKey returns the public key releases must be signed with, or nil
// if this build has none (updates disabled).
func PublisherKey() ed25519.PublicKey {
	s := strings.TrimSpace(publisherKeyLD)
	if s == "" {
		for _, line := range strings.Split(publisherFile, "\n") {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
				s = line
				break
			}
		}
	}
	k, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(k) != ed25519.PublicKeySize {
		return nil
	}
	return ed25519.PublicKey(k)
}

// ---- versions ----

type version struct {
	nums []int
	pre  string // pre-release suffix ("" for a release)
}

func parseVersion(v string) (version, error) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	core, pre, _ := strings.Cut(v, "-")
	parts := strings.Split(core, ".")
	if core == "" || len(parts) > 4 {
		return version{}, fmt.Errorf("bad version %q", v)
	}
	out := version{pre: pre}
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return version{}, fmt.Errorf("bad version %q", v)
		}
		out.nums = append(out.nums, n)
	}
	return out, nil
}

// Compare compares two versions like semantic versions: -1, 0 or +1.
// A release is newer than a pre-release of the same numbers (0.4.0 > 0.4.0-rc1).
// Unparsable versions sort lowest.
func Compare(a, b string) int {
	va, ea := parseVersion(a)
	vb, eb := parseVersion(b)
	switch {
	case ea != nil && eb != nil:
		return 0
	case ea != nil:
		return -1
	case eb != nil:
		return 1
	}
	for i := 0; i < max(len(va.nums), len(vb.nums)); i++ {
		x, y := 0, 0
		if i < len(va.nums) {
			x = va.nums[i]
		}
		if i < len(vb.nums) {
			y = vb.nums[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	switch {
	case va.pre == vb.pre:
		return 0
	case va.pre == "":
		return 1
	case vb.pre == "":
		return -1
	case va.pre < vb.pre:
		return -1
	}
	return 1
}
