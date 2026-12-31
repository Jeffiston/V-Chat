package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Jeffiston/V-Chat/internal/config"
	"github.com/Jeffiston/V-Chat/internal/core"
	"github.com/Jeffiston/V-Chat/internal/identity"
	"github.com/Jeffiston/V-Chat/internal/p2p"
	"github.com/Jeffiston/V-Chat/internal/store"
)

var shown = make(chan string, 4)

func newServer(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := identity.New()
	st, err := store.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	blobs, _ := core.NewBlobStore(filepath.Join(dir, "blobs"))
	svc := core.New(core.Options{Config: cfg, Identity: id, Store: st, Blobs: blobs, Client: p2p.NewClient(id)})
	s := New(Options{Service: svc, Token: "secret-token", Port: 47800, Show: func(c string) { shown <- c },
		Static: fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}}})
	return s, s.Handler()
}

func do(h http.Handler, method, target string, hdr map[string]string, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Host = "127.0.0.1:47800"
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAuth(t *testing.T) {
	s, h := newServer(t)
	if rec := do(h, "GET", "/api/me", nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no auth: %d", rec.Code)
	}
	if rec := do(h, "GET", "/auth?t=wrong", nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", rec.Code)
	}
	rec := do(h, "GET", "/auth?t=secret-token", nil, "")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("auth: %d", rec.Code)
	}
	cookie := rec.Result().Cookies()[0]
	if cookie.Name != s.cookieName() || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie = %+v", cookie)
	}
	ck := map[string]string{"Cookie": cookie.Name + "=" + cookie.Value}
	if rec := do(h, "GET", "/api/me", ck, ""); rec.Code != http.StatusOK {
		t.Fatalf("with cookie: %d", rec.Code)
	}
	// Mutations need the custom header (CSRF protection).
	if rec := do(h, "PUT", "/api/me", ck, `{"name":"X"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("csrf: %d", rec.Code)
	}
	ck["X-Vchat"] = "1"
	if rec := do(h, "PUT", "/api/me", ck, `{"name":"Xavier"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Xavier") {
		t.Fatalf("put me: %d %s", rec.Code, rec.Body)
	}
}

func TestHostCheck(t *testing.T) {
	_, h := newServer(t)
	for _, host := range []string{"evil.example:47800", "127.0.0.1:1234", "192.168.1.5:47800"} {
		if rec := do(h, "GET", "/api/ping", map[string]string{"Host": host}, ""); rec.Code != http.StatusMisdirectedRequest {
			t.Errorf("host %s: %d", host, rec.Code)
		}
	}
	if rec := do(h, "GET", "/api/ping", map[string]string{"Host": "localhost:47800"}, ""); rec.Code != http.StatusOK {
		t.Errorf("localhost: %d", rec.Code)
	}
}

func TestStaticHeaders(t *testing.T) {
	_, h := newServer(t)
	rec := do(h, "GET", "/", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("index: %d", rec.Code)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") {
		t.Errorf("csp = %q", csp)
	}
}

func TestShow(t *testing.T) {
	_, h := newServer(t)
	auth := map[string]string{"X-Vchat-Token": "secret-token", "X-Vchat": "1"}
	if rec := do(h, "POST", "/api/show", nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated show: %d", rec.Code)
	}
	if rec := do(h, "POST", "/api/show", auth, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("show: %d", rec.Code)
	}
	if c := <-shown; c != "" {
		t.Fatalf("conv = %q", c)
	}
	conv := "dm:0123456789abcdef0123456789abcdef"
	if rec := do(h, "POST", "/api/show", auth, `{"conv":"`+conv+`"}`); rec.Code != http.StatusNoContent || <-shown != conv {
		t.Fatalf("show conv: %d", rec.Code)
	}
	if rec := do(h, "POST", "/api/show", auth, `{"conv":"javascript:alert(1)"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad conv: %d", rec.Code)
	}
}

func TestForwardEndpoint(t *testing.T) {
	_, h := newServer(t)
	auth := map[string]string{"X-Vchat-Token": "secret-token", "X-Vchat": "1", "Content-Type": "application/json"}
	target := "/api/messages/" + identity.RandomID() + "/forward"
	if rec := do(h, "POST", target, auth, `{"to":["dm:x"]}`); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown message: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", "/api/messages/bad/forward", auth, `{"to":["dm:x"]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad id: %d", rec.Code)
	}
	if rec := do(h, "POST", target, auth, `not json`); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad body: %d", rec.Code)
	}
	noCSRF := map[string]string{"X-Vchat-Token": "secret-token", "Content-Type": "application/json"}
	if rec := do(h, "POST", target, noCSRF, `{"to":["dm:x"]}`); rec.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF header: %d", rec.Code)
	}
}
