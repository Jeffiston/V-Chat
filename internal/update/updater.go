package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Peer is a V-Chat peer that may serve an update.
type Peer struct {
	ID   string
	Addr string
	Port int
}

// Fetcher downloads update data from a peer (the P2P client).
type Fetcher interface {
	Manifest(ctx context.Context, p Peer) ([]byte, error)
	Binary(ctx context.Context, p Peer, w io.Writer, max int64) error
}

// Status is shown in the settings dialog.
type Status struct {
	Enabled bool   `json:"enabled"` // this copy is a signed release taking part in updates
	Reason  string `json:"reason,omitempty"`
	Version string `json:"version,omitempty"` // signed version of this copy
	Auto    bool   `json:"auto"`
	State   string `json:"state,omitempty"` // available | downloading | ready | installing | failed
	Target  string `json:"target,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Options configures an Updater.
type Options struct {
	Exe       string            // the running executable
	StageDir  string            // where downloads are kept until installed
	PublicKey ed25519.PublicKey // publisher key; nil disables updates
	Platform  string            // e.g. windows-amd64
	Fetcher   Fetcher
	Auto      func() bool          // install automatically (setting)
	Idle      func() bool          // nobody is using the chat window right now
	Install   func(version string) // the new executable is in place: restart into it
	OnStatus  func(Status)
	Jitter    time.Duration // max random wait before downloading a new version
	MaxSize   int64
	Logf      func(string, ...any)
}

// Updater finds newer signed versions on the LAN, downloads, verifies and
// installs them, and serves this copy's package to other peers.
type Updater struct {
	o Options

	mu      sync.Mutex
	own     *Manifest // nil: not a signed release, updates disabled
	reason  string
	offers  map[string]offer // by peer ID
	target  string           // version being fetched / staged
	waitTil time.Time        // jitter: do not download before this
	staged  *staged
	failed  map[string]time.Time // version -> when it last failed
	status  Status
	kick    chan struct{}
}

type offer struct {
	peer Peer
	ver  string
}

type staged struct {
	m    *Manifest
	path string
}

// New loads this copy's signed manifest (<exe>.sig). Without a valid one
// (development builds) the updater stays disabled.
func New(o Options) *Updater {
	if o.Jitter < 0 {
		o.Jitter = 0
	}
	if o.MaxSize <= 0 {
		o.MaxSize = 256 << 20
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	if o.Auto == nil {
		o.Auto = func() bool { return true }
	}
	if o.Idle == nil {
		o.Idle = func() bool { return true }
	}
	u := &Updater{o: o, offers: map[string]offer{}, failed: map[string]time.Time{}, kick: make(chan struct{}, 1)}
	u.own, u.reason = loadOwn(o)
	u.status = Status{Enabled: u.own != nil, Reason: u.reason}
	if u.own != nil {
		u.status.Version = u.own.Version
	}
	return u
}

func loadOwn(o Options) (*Manifest, string) {
	if o.PublicKey == nil {
		return nil, "this build has no publisher key"
	}
	b, err := os.ReadFile(SigPath(o.Exe))
	if err != nil {
		return nil, "not a signed release (development build)"
	}
	m, err := ParseManifest(b)
	if err != nil {
		return nil, err.Error()
	}
	if err := m.Verify(o.PublicKey); err != nil {
		return nil, err.Error()
	}
	if m.Platform != o.Platform {
		return nil, "the signature is for " + m.Platform
	}
	hash, size, err := HashFile(o.Exe)
	if err != nil || hash != m.SHA256 || size != m.Size {
		return nil, "the program does not match its signature"
	}
	return m, ""
}

// Enabled reports whether this copy takes part in network updates.
func (u *Updater) Enabled() bool { return u.own != nil }

// Advertise returns the signed version and platform this copy announces and
// serves ("" if it is not a signed release).
func (u *Updater) Advertise() (version, platform string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.own == nil {
		return "", ""
	}
	return u.own.Version, u.own.Platform
}

// Status returns the current status.
func (u *Updater) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	s := u.status
	s.Auto = u.o.Auto()
	return s
}

func (u *Updater) setStatus(state, target, errMsg string) {
	u.mu.Lock()
	u.status.State, u.status.Target, u.status.Error = state, target, errMsg
	if u.own != nil {
		u.status.Version = u.own.Version
	}
	s := u.status
	u.mu.Unlock()
	s.Auto = u.o.Auto()
	if u.o.OnStatus != nil {
		u.o.OnStatus(s)
	}
}

// Observe records a peer's announced signed version and platform.
func (u *Updater) Observe(p Peer, version, platform string) {
	if u.own == nil || platform != u.o.Platform || p.Port == 0 {
		return
	}
	u.mu.Lock()
	newer := Compare(version, u.own.Version) > 0
	if newer {
		u.offers[p.ID] = offer{peer: p, ver: version}
	} else {
		delete(u.offers, p.ID)
	}
	u.mu.Unlock()
	if newer {
		u.Kick()
	}
}

// Kick makes the updater re-evaluate soon (e.g. the user stopped using the
// window, or the auto-update setting changed).
func (u *Updater) Kick() {
	select {
	case u.kick <- struct{}{}:
	default:
	}
}

// Run downloads and installs updates until ctx ends.
func (u *Updater) Run(ctx context.Context) {
	if u.own == nil {
		return
	}
	u.cleanStage()
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-u.kick:
		case <-t.C:
		}
		if u.step(ctx) {
			return // installed; the program restarts
		}
	}
}

// best returns the newest offered version and the peers offering it.
func (u *Updater) best() (string, []Peer) {
	u.mu.Lock()
	defer u.mu.Unlock()
	var ver string
	for _, o := range u.offers {
		if t, ok := u.failed[o.ver]; ok && time.Since(t) < 10*time.Minute {
			continue
		}
		if ver == "" || Compare(o.ver, ver) > 0 {
			ver = o.ver
		}
	}
	var peers []Peer
	for _, o := range u.offers {
		if o.ver == ver {
			peers = append(peers, o.peer)
		}
	}
	rand.Shuffle(len(peers), func(i, j int) { peers[i], peers[j] = peers[j], peers[i] })
	return ver, peers
}

// step does one round of work; it reports true once an update is installed.
func (u *Updater) step(ctx context.Context) bool {
	u.mu.Lock()
	st := u.staged
	u.mu.Unlock()
	if st != nil {
		if !u.o.Auto() || !u.o.Idle() {
			return false // install later, when nobody is using V-Chat
		}
		return u.install(st)
	}
	ver, peers := u.best()
	if ver == "" {
		return false
	}
	if !u.o.Auto() {
		u.setStatus("available", ver, "")
		return false
	}
	u.mu.Lock()
	if u.target != ver {
		// Spread the load: not every PC downloads from the first updated one at once.
		u.target = ver
		u.waitTil = time.Now().Add(time.Duration(rand.Int64N(int64(u.o.Jitter) + 1)))
	}
	wait := time.Until(u.waitTil)
	u.mu.Unlock()
	if wait > 0 {
		time.AfterFunc(wait, u.Kick)
		u.setStatus("available", ver, "")
		return false
	}
	st, err := u.download(ctx, ver, peers)
	if err != nil {
		u.mu.Lock()
		u.failed[ver] = time.Now()
		u.target = ""
		u.mu.Unlock()
		u.o.Logf("update: downloading %s failed: %v", ver, err)
		u.setStatus("failed", ver, err.Error())
		return false
	}
	u.mu.Lock()
	u.staged = st
	u.mu.Unlock()
	u.o.Logf("update: version %s downloaded and verified", st.m.Version)
	u.setStatus("ready", st.m.Version, "")
	return u.step(ctx)
}

// download fetches and verifies version ver from the first peer that works.
func (u *Updater) download(ctx context.Context, ver string, peers []Peer) (*staged, error) {
	u.setStatus("downloading", ver, "")
	var lastErr error
	for _, p := range peers {
		st, err := u.fetchFrom(ctx, p)
		if err == nil {
			return st, nil
		}
		lastErr = err
		u.o.Logf("update: %s from %s: %v", ver, p.Addr, err)
	}
	if lastErr == nil {
		lastErr = errors.New("no peer offers it")
	}
	return nil, lastErr
}

func (u *Updater) fetchFrom(ctx context.Context, p Peer) (*staged, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	b, err := u.o.Fetcher.Manifest(ctx, p)
	if err != nil {
		return nil, err
	}
	m, err := ParseManifest(b)
	if err != nil {
		return nil, err
	}
	if err := m.Verify(u.o.PublicKey); err != nil {
		return nil, err
	}
	if m.Platform != u.o.Platform {
		return nil, fmt.Errorf("package is for %s", m.Platform)
	}
	if Compare(m.Version, u.own.Version) <= 0 {
		return nil, fmt.Errorf("version %s is not newer than %s", m.Version, u.own.Version)
	}
	if m.Size > u.o.MaxSize {
		return nil, errors.New("package too large")
	}
	if err := os.MkdirAll(u.o.StageDir, 0o700); err != nil {
		return nil, err
	}
	final := filepath.Join(u.o.StageDir, "vchat-"+m.Version+"-"+m.SHA256[:12])
	part, err := os.CreateTemp(u.o.StageDir, "download-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(part.Name())
	h := sha256.New()
	cw := &countWriter{w: io.MultiWriter(part, h)}
	err = u.o.Fetcher.Binary(ctx, p, cw, m.Size)
	if cerr := part.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, err
	}
	if cw.n != m.Size || hex.EncodeToString(h.Sum(nil)) != m.SHA256 {
		return nil, errors.New("downloaded program does not match the signed manifest")
	}
	if err := os.Rename(part.Name(), final); err != nil {
		return nil, err
	}
	return &staged{m: m, path: final}, nil
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func (u *Updater) install(st *staged) bool {
	u.setStatus("installing", st.m.Version, "")
	if err := Apply(u.o.Exe, st.m, st.path); err != nil {
		u.mu.Lock()
		u.staged = nil
		u.failed[st.m.Version] = time.Now()
		u.target = ""
		u.mu.Unlock()
		u.o.Logf("update: installing %s failed: %v", st.m.Version, err)
		u.setStatus("failed", st.m.Version, err.Error())
		return false
	}
	u.mu.Lock()
	u.own = st.m // the file at Exe is now the new version: serve that
	u.staged = nil
	u.mu.Unlock()
	u.o.Logf("update: installed version %s", st.m.Version)
	if u.o.Install != nil {
		u.o.Install(st.m.Version)
	}
	return true
}

// CheckNow waits up to listen for peers' offers (they must be passed to
// Observe meanwhile), then downloads and installs the newest one, if any.
// It is used by the installer and returns the installed version ("" if
// none was newer).
func (u *Updater) CheckNow(ctx context.Context, listen time.Duration) (string, error) {
	if u.own == nil {
		return "", errors.New(u.reason)
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(listen):
	}
	ver, peers := u.best()
	if ver == "" {
		return "", nil
	}
	st, err := u.download(ctx, ver, peers)
	if err != nil {
		return "", err
	}
	defer os.Remove(st.path)
	if err := Apply(u.o.Exe, st.m, st.path); err != nil {
		return "", err
	}
	return st.m.Version, nil
}

// cleanStage removes leftover downloads.
func (u *Updater) cleanStage() {
	entries, _ := os.ReadDir(u.o.StageDir)
	for _, e := range entries {
		_ = os.Remove(filepath.Join(u.o.StageDir, e.Name()))
	}
}

// ---- serving this copy to peers ----

// UpdateManifest returns this copy's signed manifest (nil if unsigned).
func (u *Updater) UpdateManifest() []byte {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.own == nil {
		return nil
	}
	return u.own.JSON()
}

// UpdateBinary opens this copy's executable for a peer to download.
func (u *Updater) UpdateBinary() (*os.File, int64, error) {
	u.mu.Lock()
	enabled := u.own != nil
	u.mu.Unlock()
	if !enabled {
		return nil, 0, os.ErrNotExist
	}
	f, err := os.Open(u.o.Exe)
	if err != nil {
		return nil, 0, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, info.Size(), nil
}

// ---- installing on disk ----

// Apply replaces exe with the verified file at staged and writes its
// manifest. The running executable is renamed to <exe>.old (allowed on
// Windows too) so that Rollback can restore it.
func Apply(exe string, m *Manifest, staged string) error {
	hash, size, err := HashFile(staged)
	if err != nil {
		return err
	}
	if hash != m.SHA256 || size != m.Size {
		return errors.New("staged file does not match its manifest")
	}
	old := exe + ".old"
	_ = os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		return fmt.Errorf("cannot replace %s (no write access to its folder?): %w", exe, err)
	}
	if err := copyFile(staged, exe); err != nil {
		_ = os.Remove(exe)
		_ = os.Rename(old, exe)
		return err
	}
	sig := SigPath(exe)
	_ = os.Remove(sig + ".old")
	_ = os.Rename(sig, sig+".old")
	if err := os.WriteFile(sig, m.JSON(), 0o644); err != nil {
		_ = Rollback(exe)
		return err
	}
	return nil
}

// Rollback restores the previous executable after a failed update.
func Rollback(exe string) error {
	old := exe + ".old"
	if _, err := os.Stat(old); err != nil {
		return errors.New("no previous version to restore")
	}
	_ = os.Remove(exe + ".failed")
	if err := os.Rename(exe, exe+".failed"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(old, exe); err != nil {
		return err
	}
	sig := SigPath(exe)
	if _, err := os.Stat(sig + ".old"); err == nil {
		_ = os.Remove(sig)
		_ = os.Rename(sig+".old", sig)
	}
	return nil
}

// Cleanup removes what a successful update left behind (the previous
// executable can only be deleted once it no longer runs).
func Cleanup(exe string) {
	for _, p := range []string{exe + ".old", exe + ".failed", SigPath(exe) + ".old"} {
		_ = os.Remove(p)
	}
}

// PendingCleanup reports whether an update left files to clean up.
func PendingCleanup(exe string) bool {
	_, err := os.Stat(exe + ".old")
	return err == nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
