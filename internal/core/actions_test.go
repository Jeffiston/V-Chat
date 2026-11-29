package core

import (
	"bytes"
	"testing"
	"time"

	"github.com/Jeffiston/V-Chat/internal/config"
	"github.com/Jeffiston/V-Chat/internal/p2p"
)

func (n *node) msg(conv, id string) *MessageView {
	ms, _ := n.svc.Messages(conv, 0, 500)
	for i := range ms {
		if ms[i].ID == id {
			return &ms[i]
		}
	}
	return nil
}

func waitEvent(t *testing.T, ch <-chan Event, typ string) Event {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case e := <-ch:
			if e.Type == typ {
				return e
			}
		case <-timeout:
			t.Fatalf("no %q event", typ)
		}
	}
}

func TestReadReceipts(t *testing.T) {
	a, b, c := newNode(t, "Alice"), newNode(t, "Bob"), newNode(t, "Carol")
	mesh(a, b, c)

	// Direct chat: blue ticks once Bob opens the chat.
	m, _ := a.svc.SendText(DMConv(b.id.ID), "read me", "")
	eventually(t, "delivered", func() bool { return a.msg(DMConv(b.id.ID), m.ID).Status == "delivered" })
	if err := b.svc.MarkRead(DMConv(a.id.ID), 0); err != nil {
		t.Fatal(err)
	}
	eventually(t, "read", func() bool { return a.msg(DMConv(b.id.ID), m.ID).Status == "read" })
	info, err := a.svc.MessageInfo(m.ID)
	if err != nil || len(info) != 1 || info[0].Name != "Bob" {
		t.Fatalf("info = %+v, %v", info, err)
	}

	// Group: read only when every recipient has read it.
	g, _ := a.svc.CreateGroup("G", []string{b.id.ID, c.id.ID})
	conv := GroupConv(g.ID)
	eventually(t, "group arrives", func() bool { gb, _ := b.st.Group(g.ID); gc, _ := c.st.Group(g.ID); return gb != nil && gc != nil })
	gm, _ := a.svc.SendText(conv, "team, read this", "")
	eventually(t, "group delivered", func() bool { return a.msg(conv, gm.ID).Status == "delivered" })
	b.svc.MarkRead(conv, 0)
	time.Sleep(300 * time.Millisecond)
	if st := a.msg(conv, gm.ID).Status; st != "delivered" {
		t.Fatalf("status after one reader = %s", st)
	}
	c.svc.MarkRead(conv, 0)
	eventually(t, "group read", func() bool { return a.msg(conv, gm.ID).Status == "read" })
}

func TestReadReceiptsDisabled(t *testing.T) {
	a, b := newNode(t, "Alice"), newNode(t, "Bob")
	mesh(a, b)
	b.svc.cfg.Update(func(s *config.Settings) { s.ReadReceipts = false })
	m, _ := a.svc.SendText(DMConv(b.id.ID), "private", "")
	eventually(t, "delivered", func() bool { return a.msg(DMConv(b.id.ID), m.ID).Status == "delivered" })
	b.svc.MarkRead(DMConv(a.id.ID), 0)
	time.Sleep(300 * time.Millisecond)
	if st := a.msg(DMConv(b.id.ID), m.ID).Status; st != "delivered" {
		t.Fatalf("status = %s", st)
	}
}

func TestReplyEditDelete(t *testing.T) {
	a, b := newNode(t, "Alice"), newNode(t, "Bob")
	mesh(a, b)
	orig, _ := a.svc.SendText(DMConv(b.id.ID), "Lunch at 12?", "")
	eventually(t, "bob receives", func() bool { return b.msg(DMConv(a.id.ID), orig.ID) != nil })

	reply, err := b.svc.SendText(DMConv(a.id.ID), "Yes!", orig.ID)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "alice sees reply", func() bool {
		r := a.msg(DMConv(b.id.ID), reply.ID)
		return r != nil && r.Reply != nil && r.Reply.Preview == "Lunch at 12?" && r.Reply.Mine
	})
	// Replying to a message of another chat is refused.
	if _, err := b.svc.SendText(DMConv(a.id.ID), "x", "00000000000000000000000000000000"); err == nil {
		t.Error("reply to unknown message accepted")
	}

	if _, err := a.svc.EditMessage(orig.ID, "Lunch at 12:30?"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "bob sees edit", func() bool {
		m := b.msg(DMConv(a.id.ID), orig.ID)
		return m.Text == "Lunch at 12:30?" && m.EditedAt > 0
	})
	if _, err := b.svc.EditMessage(orig.ID, "hijack"); err == nil {
		t.Error("edited someone else's message")
	}
	// A forged edit from Bob for Alice's message is ignored by Alice.
	a.svc.receiveOp(p2p.Sender{ID: b.id.ID}, "edit", &wireOp{ID: orig.ID, Text: "forged", At: time.Now().UnixMilli() + 1e6})
	if got := a.msg(DMConv(b.id.ID), orig.ID).Text; got != "Lunch at 12:30?" {
		t.Fatalf("forged edit applied: %q", got)
	}

	if err := a.svc.DeleteMessage(orig.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "bob sees delete", func() bool {
		m := b.msg(DMConv(a.id.ID), orig.ID)
		return m.Deleted && m.Text == ""
	})
	// The reply now quotes a deleted message.
	if r := b.msg(DMConv(a.id.ID), reply.ID); r.Reply == nil || r.Reply.Preview != "🚫 This message was deleted" {
		t.Fatalf("reply after delete = %+v", r.Reply)
	}
}

func TestDeletedFileIsNoLongerServed(t *testing.T) {
	a, b := newNode(t, "Alice"), newNode(t, "Bob")
	mesh(a, b)
	m, _ := a.svc.SendFile(DMConv(b.id.ID), "", "", "secret.txt", "", bytes.NewReader([]byte("oops")))
	eventually(t, "bob receives", func() bool { return b.msg(DMConv(a.id.ID), m.ID) != nil })
	a.svc.DeleteMessage(m.ID)
	eventually(t, "deleted at bob", func() bool { return b.msg(DMConv(a.id.ID), m.ID).Deleted })
	if _, _, err := b.svc.BlobPath(m.File.Hash); err == nil {
		t.Error("deleted attachment still served")
	}
}

func TestReactions(t *testing.T) {
	a, b, c := newNode(t, "Alice"), newNode(t, "Bob"), newNode(t, "Carol")
	mesh(a, b, c)
	g, _ := a.svc.CreateGroup("G", []string{b.id.ID})
	conv := GroupConv(g.ID)
	m, _ := a.svc.SendText(conv, "Ship it?", "")
	eventually(t, "bob receives", func() bool { return b.msg(conv, m.ID) != nil })

	if _, err := b.svc.React(m.ID, "👍"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "alice sees reaction", func() bool {
		r := a.msg(conv, m.ID).Reactions
		return len(r) == 1 && r[0].Emoji == "👍" && r[0].Count == 1 && r[0].Names[0] == "Bob"
	})
	a.svc.React(m.ID, "👍")
	eventually(t, "two thumbs", func() bool {
		r := b.msg(conv, m.ID).Reactions
		return len(r) == 1 && r[0].Count == 2 && r[0].Mine
	})
	b.svc.React(m.ID, "") // remove
	eventually(t, "bob's reaction removed", func() bool {
		r := a.msg(conv, m.ID).Reactions
		return len(r) == 1 && r[0].Count == 1 && r[0].Mine
	})

	// Carol is not in the group: her reaction is ignored.
	a.svc.receiveOp(p2p.Sender{ID: c.id.ID}, "react", &wireOp{ID: m.ID, Group: g.ID, Emoji: "💩", At: 1})
	if r := a.msg(conv, m.ID).Reactions; len(r) != 1 {
		t.Fatalf("non-member reaction applied: %+v", r)
	}
}

func TestTypingAndNotifyRouting(t *testing.T) {
	a, b := newNode(t, "Alice"), newNodeOpts(t, "Bob", Options{NotifyCooldown: time.Millisecond})
	mesh(a, b)
	ch, cancel := b.svc.Bus.Subscribe()
	defer cancel()

	if err := a.svc.SendTyping(DMConv(b.id.ID)); err != nil {
		t.Fatal(err)
	}
	e := waitEvent(t, ch, "typing")
	if te := e.Data.(TypingEvent); te.Conv != DMConv(a.id.ID) || te.Name != "Alice" {
		t.Fatalf("typing = %+v", te)
	}

	// With a chat window open that can show notifications, the window gets
	// a "notify" event and no native notification is shown.
	detach := b.svc.AttachUI()
	b.svc.SetUIState(false, "", true)
	a.svc.SendText(DMConv(b.id.ID), "via browser", "")
	n := waitEvent(t, ch, "notify").Data.(Notification)
	if n.Title != "Alice" || n.Body != "via browser" || n.Conv != DMConv(a.id.ID) {
		t.Fatalf("notify = %+v", n)
	}
	select {
	case got := <-b.ntf.ch:
		t.Fatalf("unexpected native notification %q", got)
	case <-time.After(200 * time.Millisecond):
	}

	// Window closed: back to native notifications.
	detach()
	a.svc.SendText(DMConv(b.id.ID), "via tray", "")
	select {
	case got := <-b.ntf.ch:
		if got != "Alice: via tray" {
			t.Fatalf("native = %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no native notification")
	}
}
