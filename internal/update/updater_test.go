package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const plat = "testos-testarch"

// memFetcher fetches straight from other in-memory updaters.
type memFetcher struct {
	mu     sync.Mutex
	peers  map[string]*Updater
	tamper bool
}

func (f *memFetcher) peer(id string) *Updater {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.peers[id]
}

func (f *memFetcher) Manifest(_ context.Context, p Peer) ([]byte, error) {
	b := f.peer(p.ID).UpdateManifest()
	if b == nil {
		return nil, errors.New("peer serves no update")
	}
	return b, nil
}

func (f *memFetcher) Binary(_ context.Context, p Peer, w io.Writer, max int64) error {
	file, _, err := f.peer(p.ID).UpdateBinary()
	if err != nil {
		return err
	}
	defer file.Close()
	b, _ := io.ReadAll(io.LimitReader(file, max+1))
	if f.tamper {
		b[len(b)/2] ^= 0xff
	}
	_, err = w.Write(b)
	return err
}

type install struct {
	exe     string
	content []byte
}

// writeRelease creates a fake signed executable in its own folder.
func writeRelease(t *testing.T, priv ed25519.PrivateKey, version string, signed bool) install {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "vchat.exe")
	content := make([]byte, 300_000)
	rand.Read(content)
	if err := os.WriteFile(exe, content, 0o755); err != nil {
		t.Fatal(err)
	}
	if signed {
		hash, size, _ := HashFile(exe)
		m := &Manifest{Version: version, Platform: plat, SHA256: hash, Size: size, Released: 1}
		m.Sign(priv)
		os.WriteFile(SigPath(exe), m.JSON(), 0o644)
	}
	return install{exe, content}
}

type harness struct {
	pub       ed25519.PublicKey
	priv      ed25519.PrivateKey
	fetch     *memFetcher
	installed chan string
}

func newHarness() *harness {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	return &harness{pub: pub, priv: priv, fetch: &memFetcher{peers: map[string]*Updater{}}, installed: make(chan string, 4)}
}

func (h *harness) updater(t *testing.T, id string, in install, opts ...func(*Options)) *Updater {
	o := Options{Exe: in.exe, StageDir: filepath.Join(t.TempDir(), "stage"), PublicKey: h.pub, Platform: plat,
		Fetcher: h.fetch, Install: func(v string) { h.installed <- v }, Logf: t.Logf}
	for _, f := range opts {
		f(&o)
	}
	u := New(o)
	h.fetch.mu.Lock()
	h.fetch.peers[id] = u
	h.fetch.mu.Unlock()
	return u
}

func run(t *testing.T, u *Updater) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go u.Run(ctx)
}

func observe(u, from *Updater, id string) {
	v, p := from.Advertise()
	u.Observe(Peer{ID: id, Addr: "x", Port: 1}, v, p)
}

func TestUpdateFromPeerAndRollback(t *testing.T) {
	h := newHarness()
	newer := writeRelease(t, h.priv, "0.5.0", true)
	older := writeRelease(t, h.priv, "0.4.0", true)
	a := h.updater(t, "A", newer)
	b := h.updater(t, "B", older)
	if !a.Enabled() || !b.Enabled() {
		t.Fatalf("signed releases not enabled: %q %q", a.reason, b.reason)
	}
	run(t, b)
	observe(b, a, "A")
	select {
	case v := <-h.installed:
		if v != "0.5.0" {
			t.Fatalf("installed %s", v)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no install; status %+v", b.Status())
	}
	got, _ := os.ReadFile(older.exe)
	if !bytes.Equal(got, newer.content) {
		t.Fatal("executable not replaced")
	}
	if v, _ := b.Advertise(); v != "0.5.0" {
		t.Fatalf("B advertises %s", v)
	}
	// B now serves the new version itself (it spreads further).
	if m, _ := ParseManifest(b.UpdateManifest()); m.Version != "0.5.0" {
		t.Fatal("B does not serve the new version")
	}
	// A fresh copy of B's install is a valid signed release.
	if reloaded := New(Options{Exe: older.exe, PublicKey: h.pub, Platform: plat}); !reloaded.Enabled() {
		t.Fatalf("installed copy not valid: %s", reloaded.reason)
	}
	// Rollback restores the previous program.
	if err := Rollback(older.exe); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(older.exe); !bytes.Equal(got, older.content) {
		t.Fatal("rollback did not restore the old program")
	}
	if m, _ := ParseManifest(mustRead(t, SigPath(older.exe))); m.Version != "0.4.0" {
		t.Fatal("rollback did not restore the old manifest")
	}
	Cleanup(older.exe)
	if PendingCleanup(older.exe) {
		t.Fatal("cleanup left files")
	}
}

func mustRead(t *testing.T, p string) []byte {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func expectNoInstall(t *testing.T, h *harness, in install) {
	t.Helper()
	select {
	case v := <-h.installed:
		t.Fatalf("installed %s", v)
	case <-time.After(500 * time.Millisecond):
	}
	if got, _ := os.ReadFile(in.exe); !bytes.Equal(got, in.content) {
		t.Fatal("executable changed")
	}
}

func TestTamperedUpdateRejected(t *testing.T) {
	h := newHarness()
	h.fetch.tamper = true
	a := h.updater(t, "A", writeRelease(t, h.priv, "0.5.0", true))
	older := writeRelease(t, h.priv, "0.4.0", true)
	b := h.updater(t, "B", older)
	run(t, b)
	observe(b, a, "A")
	expectNoInstall(t, h, older)
	if s := b.Status(); s.State != "failed" {
		t.Fatalf("status %+v", s)
	}
}

func TestForeignSignatureRejected(t *testing.T) {
	h := newHarness()
	_, mallory, _ := ed25519.GenerateKey(rand.Reader)
	evil := h.updater(t, "E", writeRelease(t, mallory, "9.9.9", true))
	if evil.Enabled() {
		t.Fatal("release signed by another key is enabled")
	}
	older := writeRelease(t, h.priv, "0.4.0", true)
	b := h.updater(t, "B", older)
	run(t, b)
	// Even if a peer claims a newer version, nothing unsigned is installed.
	b.Observe(Peer{ID: "E", Addr: "x", Port: 1}, "9.9.9", plat)
	expectNoInstall(t, h, older)
}

func TestUnsignedAndDowngrade(t *testing.T) {
	h := newHarness()
	dev := h.updater(t, "D", writeRelease(t, h.priv, "", false))
	if dev.Enabled() || dev.UpdateManifest() != nil {
		t.Fatal("development build takes part in updates")
	}
	newer := writeRelease(t, h.priv, "0.5.0", true)
	a := h.updater(t, "A", newer)
	b := h.updater(t, "B", writeRelease(t, h.priv, "0.4.0", true))
	run(t, a)
	observe(a, b, "B") // A is newer: no downgrade
	expectNoInstall(t, h, newer)
}

func TestWaitsUntilIdleAndRespectsAutoOff(t *testing.T) {
	h := newHarness()
	a := h.updater(t, "A", writeRelease(t, h.priv, "0.5.0", true))
	var idle, auto atomic.Bool
	auto.Store(true)
	older := writeRelease(t, h.priv, "0.4.0", true)
	b := h.updater(t, "B", older, func(o *Options) {
		o.Idle = idle.Load
		o.Auto = auto.Load
	})
	run(t, b)
	observe(b, a, "A")
	deadline := time.Now().Add(5 * time.Second)
	for b.Status().State != "ready" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if b.Status().State != "ready" {
		t.Fatalf("status %+v", b.Status())
	}
	expectNoInstall(t, h, older) // the user is busy in V-Chat
	idle.Store(true)
	b.Kick()
	select {
	case <-h.installed:
	case <-time.After(5 * time.Second):
		t.Fatal("not installed when idle")
	}

	// With automatic updates off, a newer version is only reported.
	h2 := newHarness()
	a2 := h2.updater(t, "A", writeRelease(t, h2.priv, "0.5.0", true))
	older2 := writeRelease(t, h2.priv, "0.4.0", true)
	c := h2.updater(t, "C", older2, func(o *Options) { o.Auto = func() bool { return false } })
	run(t, c)
	observe(c, a2, "A")
	time.Sleep(300 * time.Millisecond)
	if s := c.Status(); s.State != "available" || s.Target != "0.5.0" {
		t.Fatalf("status %+v", s)
	}
	expectNoInstall(t, h2, older2)
}

func TestCheckNow(t *testing.T) {
	h := newHarness()
	newer := writeRelease(t, h.priv, "0.5.0", true)
	a := h.updater(t, "A", newer)
	older := writeRelease(t, h.priv, "0.4.0", true)
	b := h.updater(t, "B", older)
	observe(b, a, "A")
	v, err := b.CheckNow(context.Background(), 10*time.Millisecond)
	if err != nil || v != "0.5.0" {
		t.Fatalf("CheckNow = %q, %v", v, err)
	}
	if got, _ := os.ReadFile(older.exe); !bytes.Equal(got, newer.content) {
		t.Fatal("not installed")
	}
}
