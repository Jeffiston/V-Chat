package core

import (
	"testing"
	"time"

	"github.com/Jeffiston/V-Chat/internal/config"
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
	a, b := newNode(t, "Alice"), newNode(t, "Bob")
	mesh(a, b)
	b.svc.cfg.Update(func(s *config.Settings) { s.Sound = "triple"; s.PersistentNotify = true })
	ch, cancel := b.svc.Bus.Subscribe()
	defer cancel()
	detach := b.svc.AttachUI()
	defer detach()
	b.svc.SetUIState(false, "", true)

	a.svc.SendText(DMConv(b.id.ID), "beep", "")
	n := waitEvent(t, ch, "notify").Data.(Notification)
	if !n.Persistent {
		t.Error("notification not persistent")
	}
	select {
	case s := <-b.sounds:
		if s != "triple" {
			t.Errorf("sound = %s", s)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no sound")
	}
	// Rate limited: a second message right away plays no second sound.
	a.svc.SendText(DMConv(b.id.ID), "beep again", "")
	waitEvent(t, ch, "notify")
	select {
	case s := <-b.sounds:
		t.Fatalf("second sound %s within 2s", s)
	case <-time.After(300 * time.Millisecond):
	}
	// The notification did not mark anything as read.
	if n, _ := b.st.UnreadTotal(); n != 2 {
		t.Fatalf("unread = %d", n)
	}

	b.svc.cfg.Update(func(s *config.Settings) { s.Sound = "off"; s.PersistentNotify = false })
	time.Sleep(2100 * time.Millisecond)
	a.svc.SendText(DMConv(b.id.ID), "quiet", "")
	if n := waitEvent(t, ch, "notify").Data.(Notification); n.Persistent {
		t.Error("persistent after switching it off")
	}
	select {
	case s := <-b.sounds:
		t.Fatalf("sound %s while off", s)
	case <-time.After(300 * time.Millisecond):
	}
	if err := b.svc.PreviewSound("nope"); err == nil {
		t.Error("unknown sound accepted")
	}
}
