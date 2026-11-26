package core

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// BlobStore keeps attachments on disk, addressed by their SHA-256.
type BlobStore struct {
	dir string
}

// NewBlobStore creates the blob directory if needed.
func NewBlobStore(dir string) (*BlobStore, error) {
	if err := os.MkdirAll(filepath.Join(dir, "tmp"), 0o700); err != nil {
		return nil, err
	}
	return &BlobStore{dir: dir}, nil
}

// Path returns the file path of a blob (which may not exist).
func (b *BlobStore) Path(hash string) string {
	return filepath.Join(b.dir, hash[:2], hash)
}

// Has reports whether the blob exists.
func (b *BlobStore) Has(hash string) bool {
	_, err := os.Stat(b.Path(hash))
	return err == nil
}

// ErrTooLarge is returned when a blob exceeds the size limit.
var ErrTooLarge = errors.New("file too large")

// Put streams r into the store and returns its hash and size. If want is not
// empty the content must hash to want. At most limit bytes are accepted.
func (b *BlobStore) Put(r io.Reader, want string, limit int64) (string, int64, error) {
	tmp, err := os.CreateTemp(filepath.Join(b.dir, "tmp"), "up-*")
	if err != nil {
		return "", 0, err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(r, limit+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", 0, err
	}
	if n > limit {
		return "", 0, ErrTooLarge
	}
	hash := hex.EncodeToString(h.Sum(nil))
	if want != "" && hash != want {
		return "", 0, fmt.Errorf("content hash mismatch")
	}
	dst := b.Path(hash)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", 0, err
	}
	if _, err := os.Stat(dst); err == nil {
		return hash, n, nil
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return "", 0, err
	}
	return hash, n, nil
}

// Open opens a blob for reading.
func (b *BlobStore) Open(hash string) (*os.File, error) {
	return os.Open(b.Path(hash))
}
