// Package p2p implements the signed HTTP transport between V-Chat agents.
//
// Every request carries the sender's ID and public key, the intended
// recipient's ID and an Ed25519 signature over
// "method, path, recipient, sha256(body)". The receiver rejects requests that
// are not addressed to it or whose signature does not verify.
package p2p

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/Jeffiston/V-Chat/internal/identity"
)

// Request headers.
const (
	HeaderID  = "X-Vchat-Id"
	HeaderKey = "X-Vchat-Key"
	HeaderTo  = "X-Vchat-To"
	HeaderSig = "X-Vchat-Sig"
)

// MaxEnvelope is the maximum size of a JSON envelope.
const MaxEnvelope = 1 << 20

// Paths.
const (
	PathHello = "/p2p/v1/hello"
	PathInbox = "/p2p/v1/inbox"
	PathBlobs = "/p2p/v1/blobs/"

	PathUpdateManifest = "/p2p/v1/update/manifest"
	PathUpdateBinary   = "/p2p/v1/update/binary"
)

// ErrMisdirected means the peer at that address is not the intended recipient
// (its IP changed); the caller should retry after rediscovery.
var ErrMisdirected = errors.New("misdirected: peer address belongs to someone else")

// ErrRejected means the receiver permanently refused the request (4xx); the
// item must not be retried.
var ErrRejected = errors.New("rejected by peer")

// ErrRetryLater is returned when the receiver asks for a later retry
// (e.g. it does not have an attachment yet).
var ErrRetryLater = errors.New("receiver asked to retry later")

func signingBytes(method, path, to, bodyHash string) []byte {
	return []byte("vchat-p2p\n" + method + "\n" + path + "\n" + to + "\n" + bodyHash)
}

// HashHex returns the hex SHA-256 of b.
func HashHex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// ValidHash reports whether s is a hex SHA-256.
func ValidHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// Sender is the authenticated origin of a request.
type Sender struct {
	ID   string
	Key  string
	Addr string
}

// Handler is implemented by the core service.
type Handler interface {
	// HandleEnvelope processes a delivered envelope. Returning ErrRetryLater
	// makes the sender retry; other errors are reported as 400.
	HandleEnvelope(from Sender, body []byte) error
	HasBlob(hash string) bool
	// StoreBlob stores the stream as the blob with the given hash; it must
	// verify the content hash.
	StoreBlob(from Sender, hash string, r io.Reader) error
}

// UpdateSource serves this copy's signed release to peers (network updates).
type UpdateSource interface {
	UpdateManifest() []byte // nil: nothing to serve
	UpdateBinary() (*os.File, int64, error)
}

// Server serves the peer-to-peer API.
type Server struct {
	// Updates, if set, serves this copy's signed release to peers.
	Updates UpdateSource

	id      *identity.Identity
	h       Handler
	allowed func(net.IP) bool
	maxBlob int64
	logf    func(string, ...any)
}

// NewServer creates the P2P HTTP handler.
func NewServer(id *identity.Identity, h Handler, allowed func(net.IP) bool, maxBlob int64, logf func(string, ...any)) *Server {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Server{id: id, h: h, allowed: allowed, maxBlob: maxBlob, logf: logf}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	if s.allowed != nil && !s.allowed(ip) {
		// Normally unreachable: LANListener already dropped the connection.
		// Answer nothing, not even an error page.
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				conn.Close()
				return
			}
		}
		panic(http.ErrAbortHandler)
	}
	switch {
	case r.URL.Path == PathHello && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"app": "vchat", "id": s.id.ID, "key": s.id.PubString()})
	case r.URL.Path == PathInbox && r.Method == http.MethodPost:
		s.inbox(w, r, host)
	case len(r.URL.Path) > len(PathBlobs) && r.URL.Path[:len(PathBlobs)] == PathBlobs:
		s.blob(w, r, host, r.URL.Path[len(PathBlobs):])
	case (r.URL.Path == PathUpdateManifest || r.URL.Path == PathUpdateBinary) && r.Method == http.MethodGet:
		s.update(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) verify(r *http.Request, bodyHash string) (Sender, int, error) {
	id, key, to, sig := r.Header.Get(HeaderID), r.Header.Get(HeaderKey), r.Header.Get(HeaderTo), r.Header.Get(HeaderSig)
	if to != s.id.ID {
		return Sender{}, http.StatusMisdirectedRequest, ErrMisdirected
	}
	pub, err := identity.ParseKey(id, key)
	if err != nil {
		return Sender{}, http.StatusUnauthorized, err
	}
	if !identity.Verify(pub, signingBytes(r.Method, r.URL.Path, to, bodyHash), sig) {
		return Sender{}, http.StatusUnauthorized, errors.New("bad signature")
	}
	return Sender{ID: id, Key: key}, 0, nil
}

func (s *Server) inbox(w http.ResponseWriter, r *http.Request, host string) {
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxEnvelope+1))
	if err != nil || len(body) > MaxEnvelope {
		http.Error(w, "envelope too large", http.StatusRequestEntityTooLarge)
		return
	}
	from, code, err := s.verify(r, HashHex(body))
	if err != nil {
		http.Error(w, err.Error(), code)
		return
	}
	from.Addr = host
	if err := s.h.HandleEnvelope(from, body); err != nil {
		if errors.Is(err, ErrRetryLater) {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		s.logf("p2p: envelope from %s rejected: %v", from.ID, err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) blob(w http.ResponseWriter, r *http.Request, host, hash string) {
	if !ValidHash(hash) {
		http.Error(w, "bad hash", http.StatusBadRequest)
		return
	}
	// For blobs the signed body hash is the content hash in the URL; the
	// content itself is re-hashed while streaming.
	signedHash := hash
	if r.Method == http.MethodHead {
		signedHash = ""
	}
	from, code, err := s.verify(r, signedHash)
	if err != nil {
		http.Error(w, err.Error(), code)
		return
	}
	from.Addr = host
	switch r.Method {
	case http.MethodHead:
		if s.h.HasBlob(hash) {
			w.WriteHeader(http.StatusOK)
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	case http.MethodPut:
		if r.ContentLength > s.maxBlob {
			http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
			return
		}
		if s.h.HasBlob(hash) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if err := s.h.StoreBlob(from, hash, io.LimitReader(r.Body, s.maxBlob+1)); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// update serves the signed release manifest or the program itself. The
// receiver verifies both against the publisher key, so serving needs no trust.
func (s *Server) update(w http.ResponseWriter, r *http.Request) {
	if _, code, err := s.verify(r, ""); err != nil {
		http.Error(w, err.Error(), code)
		return
	}
	var manifest []byte
	if s.Updates != nil {
		manifest = s.Updates.UpdateManifest()
	}
	if manifest == nil {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == PathUpdateManifest {
		w.Header().Set("Content-Type", "application/json")
		w.Write(manifest)
		return
	}
	f, size, err := s.Updates.UpdateBinary()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	_, _ = io.Copy(w, f)
}

// LANListener wraps ln so that connections from addresses that allowed
// rejects are closed as soon as they are accepted, before a single byte is
// read or written: hosts outside the LAN get no answer at all.
func LANListener(ln net.Listener, allowed func(net.IP) bool, logf func(string, ...any)) net.Listener {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &lanListener{Listener: ln, allowed: allowed, logf: logf, denied: map[string]bool{}}
}

type lanListener struct {
	net.Listener
	allowed func(net.IP) bool
	logf    func(string, ...any)
	mu      sync.Mutex
	denied  map[string]bool // logged once per address
}

func (l *lanListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		var ip net.IP
		if a, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
			ip = a.IP
		}
		if ip != nil && l.allowed(ip) {
			return conn, nil
		}
		conn.Close()
		l.mu.Lock()
		first := !l.denied[ip.String()] && len(l.denied) < 1000
		if first {
			l.denied[ip.String()] = true
		}
		l.mu.Unlock()
		if first {
			l.logf("p2p: dropped a connection from %s: not a LAN address", ip)
		}
	}
}

// ErrNotLAN is returned when the client is asked to connect to an address
// outside the LAN policy.
var ErrNotLAN = errors.New("not a LAN address")

// Client sends signed requests to peers.
type Client struct {
	id      *identity.Identity
	hc      *http.Client
	allowed func(net.IP) bool // nil: any IP address
}

// NewClient creates a client. LAN traffic never goes through an HTTP proxy,
// and the client only connects to IP addresses, never to host names, so it
// makes no DNS queries.
func NewClient(id *identity.Identity) *Client {
	c := &Client{id: id}
	dialer := &net.Dialer{Timeout: 4 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ip := net.ParseIP(host)
			if ip == nil {
				return nil, fmt.Errorf("p2p: %s: %w (host names are not used)", host, ErrNotLAN)
			}
			if c.allowed != nil && !c.allowed(ip) {
				return nil, fmt.Errorf("p2p: %s: %w", host, ErrNotLAN)
			}
			return dialer.DialContext(ctx, network, addr)
		},
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       60 * time.Second,
		MaxIdleConnsPerHost:   2,
	}
	c.hc = &http.Client{Transport: tr}
	return c
}

// Restrict makes the client refuse to connect to any address that allowed
// rejects (the LAN policy). Call it before the client is used. It returns c.
func (c *Client) Restrict(allowed func(net.IP) bool) *Client {
	c.allowed = allowed
	return c
}

func (c *Client) do(ctx context.Context, method, addr string, port int, to, path string, body io.Reader, size int64, bodyHash string) (*http.Response, error) {
	u := "http://" + net.JoinHostPort(addr, strconv.Itoa(port)) + path
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	if size >= 0 && body != nil {
		req.ContentLength = size
	}
	req.Header.Set(HeaderID, c.id.ID)
	req.Header.Set(HeaderKey, c.id.PubString())
	req.Header.Set(HeaderTo, to)
	req.Header.Set(HeaderSig, c.id.Sign(signingBytes(method, path, to, bodyHash)))
	return c.hc.Do(req)
}

func statusErr(resp *http.Response) error {
	switch resp.StatusCode {
	case http.StatusMisdirectedRequest:
		return ErrMisdirected
	case http.StatusServiceUnavailable:
		return ErrRetryLater
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	if resp.StatusCode >= 400 && resp.StatusCode < 500 {
		return fmt.Errorf("%w: %s: %s", ErrRejected, resp.Status, bytes.TrimSpace(msg))
	}
	return fmt.Errorf("peer returned %s: %s", resp.Status, bytes.TrimSpace(msg))
}

// PostEnvelope delivers a JSON envelope to the peer's inbox.
func (c *Client) PostEnvelope(ctx context.Context, addr string, port int, to string, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := c.do(ctx, http.MethodPost, addr, port, to, PathInbox, bytes.NewReader(body), int64(len(body)), HashHex(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return statusErr(resp)
	}
	return nil
}

// HasBlob asks the peer whether it already has the blob.
func (c *Client) HasBlob(ctx context.Context, addr string, port int, to, hash string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := c.do(ctx, http.MethodHead, addr, port, to, PathBlobs+hash, nil, 0, "")
	if err != nil {
		return false, err
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	}
	return false, statusErr(resp)
}

// PutBlob uploads a blob to the peer.
func (c *Client) PutBlob(ctx context.Context, addr string, port int, to, hash string, r io.Reader, size int64) error {
	resp, err := c.do(ctx, http.MethodPut, addr, port, to, PathBlobs+hash, r, size, hash)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return statusErr(resp)
	}
	return nil
}

// UpdateManifest fetches a peer's signed release manifest.
func (c *Client) UpdateManifest(ctx context.Context, addr string, port int, to string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := c.do(ctx, http.MethodGet, addr, port, to, PathUpdateManifest, nil, 0, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, statusErr(resp)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 64<<10))
}

// UpdateBinary downloads a peer's program into w (at most max bytes).
func (c *Client) UpdateBinary(ctx context.Context, addr string, port int, to string, w io.Writer, max int64) error {
	resp, err := c.do(ctx, http.MethodGet, addr, port, to, PathUpdateBinary, nil, 0, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return statusErr(resp)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, max+1))
	if err != nil {
		return err
	}
	if n > max {
		return errors.New("download larger than announced")
	}
	return nil
}
