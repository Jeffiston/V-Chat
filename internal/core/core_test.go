package core

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Jeffiston/V-Chat/internal/config"
	"github.com/Jeffiston/V-Chat/internal/discovery"
	"github.com/Jeffiston/V-Chat/internal/identity"
	"github.com/Jeffiston/V-Chat/internal/p2p"
	"github.com/Jeffiston/V-Chat/internal/store"
)

type node struct {
	name   string
	id     *identity.Identity
	svc    *Service
	st     *store.Store
	srv    *httptest.Server
	port   int
	ntf    *recNotifier
	sounds chan string
}

type recNotifier struct{ ch chan string }

func (r *recNotifier) Notify(n Notification) { r.ch <- n.Title + ": " + n.Body }
func (r *recNotifier) SetUnread(int)         {}

func newNode(t *testing.T, name string) *node {
	t.Helper()
	return newNodeOpts(t, name, Options{})
}

// newNodeOpts creates a node; o may set optional Options (e.g. EditWindow).
func newNodeOpts(t *testing.T, name string, o Options) *node {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Update(func(s *config.Settings) { s.Name = name }); err != nil {
		t.Fatal(err)
	}
	id := identity.New()
	st, err := store.Open(filepath.Join(dir, "vchat.db"))
	if err != nil {
		t.Fatal(err)
	}
	blobs, err := NewBlobStore(filepath.Join(dir, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	// Background deliveries may still log after the test ends; drop those lines.
	var done atomic.Bool
	logf := func(format string, args ...any) {
		if !done.Load() {
			t.Logf(format, args...)
		}
	}
	sounds := make(chan string, 100)
	svc := New(Options{Config: cfg, Identity: id, Store: st, Blobs: blobs, Client: p2p.NewClient(id), Logf: logf,
		PlaySound: func(name string) { sounds <- name }, EditWindow: o.EditWindow, NotifyCooldown: o.NotifyCooldown})
	srv := httptest.NewServer(p2p.NewServer(id, svc, discovery.LANPolicy(nil), 1<<30, logf))
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	svc.p2pPort = port
	ntf := &recNotifier{ch: make(chan string, 100)}
	svc.SetNotifier(ntf)
	ctx, cancel := context.WithCancel(context.Background())
	go svc.Run(ctx)
	t.Cleanup(func() { done.Store(true); cancel(); srv.Close(); st.Close() })
	return &node{name: name, id: id, svc: svc, st: st, srv: srv, port: port, ntf: ntf, sounds: sounds}
}

// see simulates a discovery announcement of b received by a.
func (a *node) see(b *node) {
	a.svc.OnHello(discovery.Seen{Announcement: discovery.Announcement{
		ID: b.id.ID, Name: b.name, Key: b.id.PubString(), Port: b.port, Host: "host-" + b.name, OS: "test",
	}, Addr: "127.0.0.1"})
}

func mesh(nodes ...*node) {
	for _, a := range nodes {
		for _, b := range nodes {
			if a != b {
				a.see(b)
			}
		}
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

func (n *node) texts(conv string) []string {
	ms, _ := n.svc.Messages(conv, 0, 500)
	var out []string
	for _, m := range ms {
		out = append(out, m.Text)
	}
	return out
}

func has(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestDirectMessageDelivery(t *testing.T) {
	a, b := newNode(t, "Alice"), newNode(t, "Bob")
	mesh(a, b)
	m, err := a.svc.SendText(DMConv(b.id.ID), "hello bob", "")
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "bob receives", func() bool { return has(b.texts(DMConv(a.id.ID)), "hello bob") })
	eventually(t, "delivered tick", func() bool {
		ms, _ := a.svc.Messages(DMConv(b.id.ID), 0, 10)
		return len(ms) == 1 && ms[0].ID == m.ID && ms[0].Status == "delivered"
	})
	select {
	case n := <-b.ntf.ch:
		if n != "Alice: hello bob" {
			t.Fatalf("notification = %q", n)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no notification")
	}
	conv, err := b.svc.Conversation(DMConv(a.id.ID))
	if err != nil || conv.Unread != 1 || conv.Title != "Alice" {
		t.Fatalf("conv = %+v, %v", conv, err)
	}
	if err := b.svc.MarkRead(DMConv(a.id.ID), 0); err != nil {
		t.Fatal(err)
	}
	if n, _ := b.st.UnreadTotal(); n != 0 {
		t.Fatalf("unread = %d", n)
	}
}

func TestNotificationSuppressedWhileWatching(t *testing.T) {
	a, b := newNode(t, "Alice"), newNode(t, "Bob")
	mesh(a, b)
	b.svc.SetUIState(true, DMConv(a.id.ID), false)
	if _, err := a.svc.SendText(DMConv(b.id.ID), "quiet", ""); err != nil {
		t.Fatal(err)
	}
	eventually(t, "bob receives", func() bool { return has(b.texts(DMConv(a.id.ID)), "quiet") })
	select {
	case n := <-b.ntf.ch:
		t.Fatalf("unexpected notification %q", n)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestOfflineQueueDeliveredWhenPeerReturns(t *testing.T) {
	a, b := newNode(t, "Alice"), newNode(t, "Bob")
	mesh(a, b)
	a.svc.OnBye(b.id.ID) // Bob goes offline
	for i := 0; i < 3; i++ {
		if _, err := a.svc.SendText(DMConv(b.id.ID), "queued "+strconv.Itoa(i), ""); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(200 * time.Millisecond)
	if got := b.texts(DMConv(a.id.ID)); len(got) != 0 {
		t.Fatalf("delivered while offline: %v", got)
	}
	ms, _ := a.svc.Messages(DMConv(b.id.ID), 0, 10)
	if ms[0].Status != "sent" {
		t.Fatalf("status = %s", ms[0].Status)
	}
	a.see(b) // Bob is back
	eventually(t, "queued messages delivered in order", func() bool {
		got := b.texts(DMConv(a.id.ID))
		return strings.Join(got, ",") == "queued 0,queued 1,queued 2"
	})
}

func TestGroupLifecycle(t *testing.T) {
	a, b, c := newNode(t, "Alice"), newNode(t, "Bob"), newNode(t, "Carol")
	mesh(a, b, c)
	g, err := a.svc.CreateGroup("Team", []string{b.id.ID, c.id.ID})
	if err != nil {
		t.Fatal(err)
	}
	conv := GroupConv(g.ID)
	for _, n := range []*node{b, c} {
		n := n
		eventually(t, n.name+" gets group", func() bool {
			cv, err := n.svc.Conversation(conv)
			return err == nil && cv.Group.IsMember && len(cv.Group.Members) == 3
		})
	}
	if _, err := b.svc.SendText(conv, "hi team", ""); err != nil {
		t.Fatal(err)
	}
	for _, n := range []*node{a, c} {
		n := n
		eventually(t, n.name+" gets group msg", func() bool { return has(n.texts(conv), "hi team") })
	}

	// Non-admins cannot rename.
	name := "Hacked"
	if _, err := b.svc.UpdateGroup(g.ID, GroupUpdate{Name: &name}); err != ErrNotAdmin {
		t.Fatalf("err = %v", err)
	}

	// Admin removes Carol.
	if _, err := a.svc.UpdateGroup(g.ID, GroupUpdate{Remove: []string{c.id.ID}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "carol removed", func() bool {
		cv, _ := c.svc.Conversation(conv)
		return cv != nil && !cv.Group.IsMember && has(c.texts(conv), "Alice removed you")
	})
	eventually(t, "bob sees removal", func() bool {
		cv, _ := b.svc.Conversation(conv)
		return cv != nil && len(cv.Group.Members) == 2
	})
	if _, err := c.svc.SendText(conv, "still here?", ""); err != ErrNotMember {
		t.Fatalf("removed member could send: %v", err)
	}

	// Admin leaves: Bob (first remaining member) becomes admin.
	if err := a.svc.LeaveGroup(g.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "bob becomes admin", func() bool {
		cv, _ := b.svc.Conversation(conv)
		return cv != nil && cv.Group.IsAdmin && has(b.texts(conv), "Alice left")
	})
	renamed := "Team 2"
	if _, err := b.svc.UpdateGroup(g.ID, GroupUpdate{Name: &renamed, Add: []string{c.id.ID}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "carol re-added with new name", func() bool {
		cv, _ := c.svc.Conversation(conv)
		return cv != nil && cv.Group.IsMember && cv.Title == "Team 2"
	})
}

func TestUnauthorizedGroupChangeIgnored(t *testing.T) {
	a, b := newNode(t, "Alice"), newNode(t, "Bob")
	mesh(a, b)
	g, err := a.svc.CreateGroup("Ops", []string{b.id.ID})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "bob gets group", func() bool { gg, _ := b.st.Group(g.ID); return gg != nil })
	// Bob (not admin) forges a rename + makes himself admin.
	forged, _ := b.st.Group(g.ID)
	forged.Name = "Pwned"
	forged.Admins = []string{b.id.ID}
	forged.Version += 5
	if err := a.svc.receiveGroup(p2p.Sender{ID: b.id.ID}, *forged); err != nil {
		t.Fatal(err)
	}
	cur, _ := a.st.Group(g.ID)
	if cur.Name != "Ops" || !cur.IsAdmin(a.id.ID) {
		t.Fatalf("forged change applied: %+v", cur)
	}
}

func TestFileTransfer(t *testing.T) {
	a, b := newNode(t, "Alice"), newNode(t, "Bob")
	mesh(a, b)
	content := bytes.Repeat([]byte("photo-bytes-"), 50_000)
	m, err := a.svc.SendFile(DMConv(b.id.ID), "look", "", "holiday.jpg", "", bytes.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	if m.File.Mime != "image/jpeg" || m.File.Size != int64(len(content)) {
		t.Fatalf("meta = %+v", m.File)
	}
	eventually(t, "bob receives file", func() bool { return has(b.texts(DMConv(a.id.ID)), "look") })
	path, meta, err := b.svc.BlobPath(m.File.Hash)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if !bytes.Equal(got, content) || meta.Name != "holiday.jpg" {
		t.Fatalf("file mismatch (%d bytes, %+v)", len(got), meta)
	}
}

func TestForgedRequestsRejected(t *testing.T) {
	a, b := newNode(t, "Alice"), newNode(t, "Bob")
	mesh(a, b)
	body, _ := json.Marshal(envelope{Type: "msg", Name: "Alice", Msg: &wireMsg{ID: identity.RandomID(), Kind: KindText, Text: "fake"}})

	// Mallory signs with her own key but claims to be Alice.
	mallory := identity.New()
	req, _ := http.NewRequest(http.MethodPost, b.srv.URL+p2p.PathInbox, bytes.NewReader(body))
	req.Header.Set(p2p.HeaderID, a.id.ID)
	req.Header.Set(p2p.HeaderKey, mallory.PubString())
	req.Header.Set(p2p.HeaderTo, b.id.ID)
	req.Header.Set(p2p.HeaderSig, mallory.Sign([]byte("anything")))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("forged sender: status %d", resp.StatusCode)
	}

	// A correctly signed request addressed to someone else is misdirected.
	err = p2p.NewClient(a.id).PostEnvelope(context.Background(), "127.0.0.1", b.port, mallory.ID, body)
	if err != p2p.ErrMisdirected {
		t.Fatalf("misdirected: %v", err)
	}
	if got := b.texts(DMConv(a.id.ID)); len(got) != 0 {
		t.Fatalf("forged message stored: %v", got)
	}
}

func TestDuplicateDeliveryIgnored(t *testing.T) {
	a, b := newNode(t, "Alice"), newNode(t, "Bob")
	mesh(a, b)
	body, _ := json.Marshal(envelope{Type: "msg", Name: "Alice", Msg: &wireMsg{ID: identity.RandomID(), Kind: KindText, Text: "once"}})
	cl := p2p.NewClient(a.id)
	for i := 0; i < 3; i++ {
		if err := cl.PostEnvelope(context.Background(), "127.0.0.1", b.port, b.id.ID, body); err != nil {
			t.Fatal(err)
		}
	}
	if got := b.texts(DMConv(a.id.ID)); len(got) != 1 {
		t.Fatalf("got %v", got)
	}
}

func TestCleanFileName(t *testing.T) {
	cases := map[string]string{
		"../../etc/passwd":   "passwd",
		`C:\Users\x\a?.txt`:  "a_.txt",
		"":                   "file",
		"..":                 "file",
		"normal photo.jpeg":  "normal photo.jpeg",
		"bad\x00name<>.html": "bad_name__.html",
	}
	for in, want := range cases {
		if got := cleanFileName(in); got != want {
			t.Errorf("cleanFileName(%q) = %q, want %q", in, got, want)
		}
	}
}
