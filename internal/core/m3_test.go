package core

import (
	"strings"
	"testing"
	"time"

	"github.com/Jeffiston/V-Chat/internal/config"
	"github.com/Jeffiston/V-Chat/internal/p2p"
)

// Only messages the reader has actually seen (scrolled to) count as read.
func TestReadUpToSeenMessage(t *testing.T) {
	a, b := newNode(t, "Alice"), newNode(t, "Bob")
	mesh(a, b)
	var ids []string
	for _, txt := range []string{"one", "two", "three"} {
		m, _ := a.svc.SendText(DMConv(b.id.ID), txt, "")
		ids = append(ids, m.ID)
	}
	eventually(t, "bob receives all", func() bool { return len(b.texts(DMConv(a.id.ID))) == 3 })
	seen := b.msg(DMConv(a.id.ID), ids[1]) // Bob scrolled down to "two"
	if err := b.svc.MarkRead(DMConv(a.id.ID), seen.TS); err != nil {
		t.Fatal(err)
	}
	eventually(t, "first two read", func() bool {
		return a.msg(DMConv(b.id.ID), ids[0]).Status == "read" && a.msg(DMConv(b.id.ID), ids[1]).Status == "read"
	})
	if st := a.msg(DMConv(b.id.ID), ids[2]).Status; st != "delivered" {
		t.Fatalf("unseen message status = %s", st)
	}
	if n, _ := b.st.UnreadTotal(); n != 1 {
		t.Fatalf("bob unread = %d", n)
	}
}

func TestPinnedFirst(t *testing.T) {
	a, b, c := newNode(t, "Alice"), newNode(t, "Bob"), newNode(t, "Carol")
	mesh(a, b, c)
	a.svc.SendText(DMConv(b.id.ID), "recent chat with Bob", "")
	if err := a.svc.SetPinned(DMConv(c.id.ID), true); err != nil {
		t.Fatal(err)
	}
	cs, _ := a.svc.Conversations()
	if cs[0].ID != DMConv(c.id.ID) || !cs[0].Pinned || cs[1].ID != DMConv(b.id.ID) {
		t.Fatalf("order = %s, %s", cs[0].Title, cs[1].Title)
	}
	a.svc.SetPinned(DMConv(c.id.ID), false)
	if cs, _ = a.svc.Conversations(); cs[0].ID != DMConv(b.id.ID) || cs[1].Pinned {
		t.Fatalf("after unpin: %s first", cs[0].Title)
	}
	if err := a.svc.SetPinned("dm:00000000000000000000000000000000", true); err == nil {
		t.Error("pinned an unknown chat")
	}
}

func TestSoundAndPersistentNotification(t *testing.T) {
	a := newNode(t, "Alice")
	b := newNodeOpts(t, "Bob", Options{NotifyCooldown: 50 * time.Millisecond})
	mesh(a, b)
	b.svc.cfg.Update(func(s *config.Settings) { s.Sound = "short3"; s.PersistentNotify = true })
	ch, cancel := b.svc.Bus.Subscribe()
	defer cancel()
	detach := b.svc.AttachUI()
	defer detach()
	b.svc.SetUIState(false, "", true) // window open but in the background

	a.svc.SendText(DMConv(b.id.ID), "beep", "")
	n := waitEvent(t, ch, "notify").Data.(Notification)
	if !n.Persistent || n.Body != "beep" {
		t.Errorf("notification = %+v", n)
	}
	expectSound(t, b, "short3")
	// The notification did not mark anything as read.
	if n, _ := b.st.UnreadTotal(); n != 1 {
		t.Fatalf("unread = %d", n)
	}

	b.svc.cfg.Update(func(s *config.Settings) { s.Sound = "off"; s.PersistentNotify = false })
	time.Sleep(2100 * time.Millisecond) // past the sound gap
	a.svc.SendText(DMConv(b.id.ID), "quiet", "")
	if n := waitEvent(t, ch, "notify").Data.(Notification); n.Persistent {
		t.Error("persistent after switching it off")
	}
	expectNoSound(t, b)
	if err := b.svc.PreviewSound("nope"); err == nil {
		t.Error("unknown sound accepted")
	}
}

func expectSound(t *testing.T, n *node, name string) {
	t.Helper()
	select {
	case s := <-n.sounds:
		if s != name {
			t.Errorf("sound = %s, want %s", s, name)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no sound")
	}
}

func expectNoSound(t *testing.T, n *node) {
	t.Helper()
	select {
	case s := <-n.sounds:
		t.Fatalf("unexpected sound %s", s)
	case <-time.After(300 * time.Millisecond):
	}
}

func expectNoNotify(t *testing.T, ch <-chan Event, d time.Duration) {
	t.Helper()
	timeout := time.After(d)
	for {
		select {
		case e := <-ch:
			if e.Type == "notify" {
				t.Fatalf("unexpected notification %+v", e.Data)
			}
		case <-timeout:
			return
		}
	}
}

// A burst of quick messages notifies (and sounds) once, then once more
// with a summary when the cooldown ends, unless they were read meanwhile.
func TestNotificationBurst(t *testing.T) {
	a := newNode(t, "Alice")
	b := newNodeOpts(t, "Bob", Options{NotifyCooldown: 2100 * time.Millisecond}) // longer than the 2 s sound gap
	mesh(a, b)
	b.svc.cfg.Update(func(s *config.Settings) { s.Sound = "short3" })
	ch, cancel := b.svc.Bus.Subscribe()
	defer cancel()
	detach := b.svc.AttachUI()
	defer detach()
	b.svc.SetUIState(false, "", true)
	conv := DMConv(b.id.ID)

	a.svc.SendText(conv, "one", "")
	if n := waitEvent(t, ch, "notify").Data.(Notification); n.Body != "one" {
		t.Fatalf("first = %+v", n)
	}
	expectSound(t, b, "short3")
	a.svc.SendText(conv, "two", "")
	a.svc.SendText(conv, "three", "")
	expectNoNotify(t, ch, time.Second) // held back during the cooldown
	n := waitEvent(t, ch, "notify").Data.(Notification)
	if n.Body != "2 new messages · three" {
		t.Fatalf("summary = %q", n.Body)
	}
	expectSound(t, b, "short3")

	// Messages read during the cooldown produce no reminder.
	a.svc.SendText(conv, "four", "")
	eventually(t, "four arrives", func() bool { return len(b.texts(DMConv(a.id.ID))) == 4 })
	b.svc.MarkRead(DMConv(a.id.ID), 0)
	expectNoNotify(t, ch, 2500*time.Millisecond)
	// Reading reset the cooldown: the next message alerts at once.
	a.svc.SendText(conv, "five", "")
	if n := waitEvent(t, ch, "notify").Data.(Notification); n.Body != "five" {
		t.Fatalf("after reading = %+v", n)
	}
}

// While the user is in the chat window (visible and focused), pop-ups for
// other chats still appear but no sound plays.
func TestNoSoundWhileInWindow(t *testing.T) {
	a, b, c := newNode(t, "Alice"), newNode(t, "Bob"), newNode(t, "Carol")
	mesh(a, b, c)
	ch, cancel := b.svc.Bus.Subscribe()
	defer cancel()
	detach := b.svc.AttachUI()
	defer detach()
	b.svc.SetUIState(true, DMConv(c.id.ID), true) // Bob is reading his chat with Carol

	a.svc.SendText(DMConv(b.id.ID), "hello from Alice", "")
	waitEvent(t, ch, "notify")
	expectNoSound(t, b)
}

func TestDeleteInactiveConversation(t *testing.T) {
	a, b, c := newNode(t, "Alice"), newNode(t, "Bob"), newNode(t, "Carol")
	mesh(a, b, c)
	g, _ := a.svc.CreateGroup("Team", []string{b.id.ID, c.id.ID})
	a.svc.SendText(DMConv(b.id.ID), "old chat", "")
	eventually(t, "bob receives", func() bool { return len(b.texts(DMConv(a.id.ID))) == 1 })

	// Bob is online: his chat cannot be deleted.
	if err := a.svc.DeleteConversation(DMConv(b.id.ID)); err == nil {
		t.Fatal("deleted the chat of an online user")
	}
	// Offline, but only for a moment: still not deletable.
	a.svc.OnBye(b.id.ID)
	if err := a.svc.DeleteConversation(DMConv(b.id.ID)); err == nil {
		t.Fatal("deleted the chat of a recently seen user")
	}
	// A group message waits for Bob while he is away.
	gm, _ := a.svc.SendText(GroupConv(g.ID), "for the team", "")
	eventually(t, "carol gets it", func() bool {
		return len(c.texts(GroupConv(g.ID))) > 0 && a.msg(GroupConv(g.ID), gm.ID).Status == "sent"
	})

	// Last seen 8 days ago: deletable.
	p, _ := a.st.Peer(b.id.ID)
	p.LastSeen = time.Now().Add(-8 * 24 * time.Hour).UnixMilli()
	a.st.UpsertPeer(*p)
	cv, _ := a.svc.Conversation(DMConv(b.id.ID))
	if !cv.CanDelete {
		t.Fatal("canDelete false after 8 days")
	}
	if err := a.svc.DeleteConversation(DMConv(b.id.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.svc.Conversation(DMConv(b.id.ID)); err == nil {
		t.Fatal("deleted chat still listed")
	}
	if peers, _ := a.svc.Peers(); len(peers) != 1 || peers[0].ID != c.id.ID {
		t.Fatalf("peers = %+v", peers)
	}
	if n, _ := a.st.OutboxPeers(); len(n) != 0 {
		t.Fatalf("pending deliveries kept: %v", n)
	}
	if st := a.msg(GroupConv(g.ID), gm.ID).Status; st != "delivered" {
		t.Fatalf("group message still waiting for Bob: %s", st)
	}
	if gv, _ := a.svc.Conversation(GroupConv(g.ID)); gv.Group.Members[1].Name != "Bob" {
		t.Fatalf("Bob's name lost in group: %+v", gv.Group.Members)
	}

	// Bob comes back: his chat reappears, empty.
	a.see(b)
	cv, err := a.svc.Conversation(DMConv(b.id.ID))
	if err != nil || cv.Last != nil {
		t.Fatalf("after return: %+v, %v", cv, err)
	}
}

func TestDeleteLeftGroup(t *testing.T) {
	a, b := newNode(t, "Alice"), newNode(t, "Bob")
	mesh(a, b)
	g, _ := a.svc.CreateGroup("Old project", []string{b.id.ID})
	if err := a.svc.DeleteConversation(GroupConv(g.ID)); err == nil {
		t.Fatal("deleted a group while still a member")
	}
	a.svc.LeaveGroup(g.ID)
	if err := a.svc.DeleteConversation(GroupConv(g.ID)); err != nil {
		t.Fatal(err)
	}
	if gg, _ := a.st.Group(g.ID); gg != nil {
		t.Fatal("group state kept")
	}
	if ms, _ := a.st.Messages(GroupConv(g.ID), 0, 10); len(ms) != 0 {
		t.Fatalf("messages kept: %d", len(ms))
	}
}

// Messages can be edited only while nobody has seen them, and only within
// the edit window.
func TestEditOnlyUnseenAndRecent(t *testing.T) {
	a, b := newNode(t, "Alice"), newNode(t, "Bob")
	mesh(a, b)
	m, _ := a.svc.SendText(DMConv(b.id.ID), "draft", "")
	eventually(t, "bob receives", func() bool { return b.msg(DMConv(a.id.ID), m.ID) != nil })
	if !a.msg(DMConv(b.id.ID), m.ID).CanEdit {
		t.Fatal("unseen message not editable")
	}
	if _, err := a.svc.EditMessage(m.ID, "draft v2"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "bob sees v2", func() bool { return b.msg(DMConv(a.id.ID), m.ID).Text == "draft v2" })

	// Bob has seen it now.
	b.svc.MarkRead(DMConv(a.id.ID), 0)
	eventually(t, "receipt arrives", func() bool { return !a.msg(DMConv(b.id.ID), m.ID).CanEdit })
	if _, err := a.svc.EditMessage(m.ID, "draft v3"); err == nil || !strings.Contains(err.Error(), "seen") {
		t.Fatalf("edited a seen message: %v", err)
	}
	// Bob ignores an edit of a message he has seen, even if the sender
	// did not know yet (or Bob sends no read receipts).
	b.svc.receiveOp(p2p.Sender{ID: a.id.ID}, "edit", &wireOp{ID: m.ID, Text: "sneaky", At: time.Now().UnixMilli()})
	if got := b.msg(DMConv(a.id.ID), m.ID).Text; got != "draft v2" {
		t.Fatalf("seen message changed to %q", got)
	}

	// An unseen message past the edit window cannot be edited either.
	m2, _ := a.svc.SendText(DMConv(b.id.ID), "late", "")
	eventually(t, "bob receives late", func() bool { return b.msg(DMConv(a.id.ID), m2.ID) != nil })
	b.svc.receiveOp(p2p.Sender{ID: a.id.ID}, "edit", &wireOp{ID: m2.ID, Text: "too late",
		At: m2.SentAt + int64((DefaultEditWindow+editGrace)/time.Millisecond) + 1000})
	if got := b.msg(DMConv(a.id.ID), m2.ID).Text; got != "late" {
		t.Fatalf("edit after the window applied: %q", got)
	}
}

func TestEditWindowExpires(t *testing.T) {
	a := newNodeOpts(t, "Alice", Options{EditWindow: 150 * time.Millisecond})
	b := newNode(t, "Bob")
	mesh(a, b)
	m, _ := a.svc.SendText(DMConv(b.id.ID), "quick", "")
	time.Sleep(250 * time.Millisecond)
	if _, err := a.svc.EditMessage(m.ID, "quick fix"); err == nil || !strings.Contains(err.Error(), "after sending") {
		t.Fatalf("edit after the window: %v", err)
	}
	if a.msg(DMConv(b.id.ID), m.ID).CanEdit {
		t.Fatal("CanEdit after the window")
	}
}
