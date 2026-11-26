// Package identity manages the Ed25519 key pair that identifies a V-Chat user.
//
// A user's ID is derived from the public key (first 16 bytes of its SHA-256),
// so anyone can check that a public key really belongs to a claimed ID.
package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
)

// Identity is the local user's key pair.
type Identity struct {
	ID   string
	Pub  ed25519.PublicKey
	priv ed25519.PrivateKey
}

// DeriveID returns the user ID for a public key.
func DeriveID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:16])
}

// LoadOrCreate reads the identity seed from path, creating a new one if missing.
func LoadOrCreate(path string) (*Identity, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		seed, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
		if derr != nil || len(seed) != ed25519.SeedSize {
			return nil, fmt.Errorf("identity file %s is corrupt", path)
		}
		return fromSeed(seed), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	id, seed, err := generate()
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(seed)+"\n"), 0o600); err != nil {
		return nil, err
	}
	return id, nil
}

// New returns a fresh random identity that is not persisted (used in tests).
func New() *Identity {
	id, _, err := generate()
	if err != nil {
		panic(err)
	}
	return id
}

func generate() (*Identity, []byte, error) {
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, nil, err
	}
	return fromSeed(seed), seed, nil
}

func fromSeed(seed []byte) *Identity {
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	return &Identity{ID: DeriveID(pub), Pub: pub, priv: priv}
}

// PubString returns the base64-encoded public key.
func (i *Identity) PubString() string { return base64.StdEncoding.EncodeToString(i.Pub) }

// Sign signs msg and returns a base64 signature.
func (i *Identity) Sign(msg []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(i.priv, msg))
}

// ParseKey decodes a base64 public key and checks that it belongs to id.
func ParseKey(id, key string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("invalid public key")
	}
	pub := ed25519.PublicKey(raw)
	if DeriveID(pub) != id {
		return nil, errors.New("public key does not match id")
	}
	return pub, nil
}

// Verify checks a base64 signature of msg made by pub.
func Verify(pub ed25519.PublicKey, msg []byte, sig string) bool {
	raw, err := base64.StdEncoding.DecodeString(sig)
	if err != nil || len(raw) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(pub, msg, raw)
}

// ValidID reports whether s looks like a V-Chat user/group ID (32 lowercase hex chars).
func ValidID(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// RandomID returns a random 128-bit hex ID (for messages and groups).
func RandomID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
