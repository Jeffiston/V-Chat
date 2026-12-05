package p2p

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/Jeffiston/V-Chat/internal/identity"
)

func denyAll(net.IP) bool  { return false }
func allowAll(net.IP) bool { return true }

// serve starts the P2P server behind a LANListener with the given policy.
func serve(t *testing.T, policy func(net.IP) bool) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: NewServer(identity.New(), nil, policy, 1<<20, nil)}
	go srv.Serve(LANListener(ln, policy, nil))
	t.Cleanup(func() { srv.Close() })
	return ln.Addr().String()
}

// rawGet sends a plain HTTP request and returns every byte that comes back.
func rawGet(t *testing.T, addr string) []byte {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	_, _ = io.WriteString(conn, "GET "+PathHello+" HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
	b, _ := io.ReadAll(conn)
	return b
}

func TestLANListenerAnswersNothingOutsideTheLAN(t *testing.T) {
	if got := rawGet(t, serve(t, denyAll)); len(got) != 0 {
		t.Fatalf("a host outside the LAN got %d bytes back: %q", len(got), got)
	}
	if got := rawGet(t, serve(t, allowAll)); len(got) == 0 {
		t.Fatal("a LAN host got no answer")
	}
}

// Even without the listener, the handler itself sends nothing back to a
// host outside the LAN (not even an error page).
func TestServerAnswersNothingOutsideTheLAN(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: NewServer(identity.New(), nil, denyAll, 1<<20, nil)}
	go srv.Serve(ln)
	defer srv.Close()
	if got := rawGet(t, ln.Addr().String()); len(got) != 0 {
		t.Fatalf("the handler answered a host outside the LAN: %q", got)
	}
}

func TestClientOnlyDialsLANAddresses(t *testing.T) {
	addr := serve(t, allowAll)
	host, portStr, _ := net.SplitHostPort(addr)
	port := 0
	for _, c := range portStr {
		port = port*10 + int(c-'0')
	}
	ctx := context.Background()
	id := identity.New()

	// Refused by the policy: no connection is attempted.
	_, err := NewClient(id).Restrict(denyAll).UpdateManifest(ctx, host, port, "x")
	if !errors.Is(err, ErrNotLAN) {
		t.Fatalf("restricted client: got %v, want ErrNotLAN", err)
	}
	// Host names are never looked up, even without a policy.
	_, err = NewClient(id).UpdateManifest(ctx, "localhost", port, "x")
	if !errors.Is(err, ErrNotLAN) {
		t.Fatalf("host name: got %v, want ErrNotLAN", err)
	}
	// An allowed IP address is reached (the server answers 404: no update).
	_, err = NewClient(id).Restrict(allowAll).UpdateManifest(ctx, host, port, "x")
	if errors.Is(err, ErrNotLAN) {
		t.Fatalf("allowed address refused: %v", err)
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		t.Fatalf("allowed address not reached: %v", err)
	}
}
