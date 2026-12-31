package core

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"github.com/Jeffiston/V-Chat/internal/identity"
)

// Bob sends Alice a file; Alice forwards it to Carol and to a group. Carol
// gets the file from Alice (she never talked to Bob about it), and the
// copies survive Bob deleting his original.
func TestForwardFile(t *testing.T) {
	a, b, c := newNode(t, "Alice"), newNode(t, "Bob"), newNode(t, "Carol")
	mesh(a, b, c)
	content := bytes.Repeat([]byte("plan-bytes-"), 30_000)
	orig, err := b.svc.SendFile(DMConv(a.id.ID), "the plan", "", "plan.pdf", "", bytes.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "alice receives the file", func() bool { return a.msg(DMConv(b.id.ID), orig.ID) != nil })
	g, err := a.svc.CreateGroup("Team", []string{b.id.ID, c.id.ID})
	if err != nil {
		t.Fatal(err)
	}

	got, err := a.svc.Forward(orig.ID, []string{DMConv(c.id.ID), GroupConv(g.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("forwarded %d messages, want 2", len(got))
	}
	for _, v := range got {
		if !v.Forwarded || !v.Mine || v.Kind != KindFile || v.Text != "the plan" || v.File == nil ||
			v.File.Hash != orig.File.Hash || v.File.Name != "plan.pdf" || v.ID == orig.ID {
			t.Fatalf("forwarded copy = %+v", v)
		}
	}

	dm := got[0]
	eventually(t, "carol receives the forwarded file", func() bool { return c.msg(DMConv(a.id.ID), dm.ID) != nil })
	cm := c.msg(DMConv(a.id.ID), dm.ID)
	if !cm.Forwarded || cm.From != a.id.ID || cm.Text != "the plan" {
		t.Fatalf("carol's copy = %+v", cm)
	}
	path, _, err := c.svc.BlobPath(orig.File.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, content) {
		t.Fatal("carol's forwarded file differs from the original")
	}
	gm := got[1]
	eventually(t, "the group receives the forwarded file", func() bool {
		x, y := b.msg(GroupConv(g.ID), gm.ID), c.msg(GroupConv(g.ID), gm.ID)
		return x != nil && y != nil && x.Forwarded && y.Forwarded
	})
	eventually(t, "the sender's copies are delivered", func() bool {
		return a.msg(DMConv(c.id.ID), dm.ID).Status != "sent" && a.msg(GroupConv(g.ID), gm.ID).Status != "sent"
	})

	// Deleting the original does not take the forwarded copies with it.
	if err := b.svc.DeleteMessage(orig.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the original is deleted at alice", func() bool { return a.msg(DMConv(b.id.ID), orig.ID).Deleted })
	if m := a.msg(DMConv(c.id.ID), dm.ID); m.Deleted || m.File == nil {
		t.Fatalf("forwarded copy was affected by deleting the original: %+v", m)
	}
	if _, _, err := a.svc.BlobPath(orig.File.Hash); err != nil {
		t.Fatalf("forwarded file no longer served after the original was deleted: %v", err)
	}
}

// A forwarded text keeps its latest (edited) text and drops the reply link.
func TestForwardText(t *testing.T) {
	a, b, c := newNode(t, "Alice"), newNode(t, "Bob"), newNode(t, "Carol")
	mesh(a, b, c)
	first, _ := a.svc.SendText(DMConv(b.id.ID), "first", "")
	reply, err := a.svc.SendText(DMConv(b.id.ID), "lunch at 12?", first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.svc.EditMessage(reply.ID, "lunch at 1?"); err != nil {
		t.Fatal(err)
	}
	// Duplicates count once.
	got, err := a.svc.Forward(reply.ID, []string{DMConv(c.id.ID), " " + DMConv(c.id.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Text != "lunch at 1?" || got[0].ReplyTo != "" || !got[0].Forwarded || got[0].EditedAt != 0 {
		t.Fatalf("forwarded = %+v", got)
	}
	eventually(t, "carol receives it", func() bool {
		m := c.msg(DMConv(a.id.ID), got[0].ID)
		return m != nil && m.Forwarded && m.Text == "lunch at 1?"
	})
	// Received messages can be forwarded too.
	eventually(t, "bob has the reply", func() bool { return b.msg(DMConv(a.id.ID), reply.ID) != nil })
	if _, err := b.svc.Forward(reply.ID, []string{DMConv(c.id.ID)}); err != nil {
		t.Fatalf("forwarding a received message: %v", err)
	}
}

func TestForwardRefused(t *testing.T) {
	a, b, c := newNode(t, "Alice"), newNode(t, "Bob"), newNode(t, "Carol")
	mesh(a, b, c)
	m, _ := a.svc.SendText(DMConv(b.id.ID), "hi", "")
	count := func() int { return len(a.texts(DMConv(c.id.ID))) }
	before := count()

	stranger := DMConv(identity.New().ID)
	if _, err := a.svc.Forward(m.ID, []string{DMConv(c.id.ID), stranger}); !errors.Is(err, ErrUnknownConv) {
		t.Fatalf("unknown target: got %v", err)
	}
	if count() != before {
		t.Fatal("a forward with a bad target still sent to the good one")
	}
	if _, err := a.svc.Forward(m.ID, nil); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("no target: got %v", err)
	}
	many := make([]string, 0, MaxForwardTargets+1)
	for i := 0; i <= MaxForwardTargets; i++ {
		many = append(many, DMConv(identity.New().ID))
	}
	if _, err := a.svc.Forward(m.ID, many); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("too many targets: got %v", err)
	}
	if _, err := a.svc.Forward("not-an-id", []string{DMConv(c.id.ID)}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("bad id: got %v", err)
	}
	if _, err := a.svc.Forward(identity.RandomID(), []string{DMConv(c.id.ID)}); !errors.Is(err, ErrUnknownConv) {
		t.Fatalf("unknown message: got %v", err)
	}

	// A group Alice is not in.
	g, err := b.svc.CreateGroup("Bob's", []string{c.id.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.svc.Forward(m.ID, []string{GroupConv(g.ID)}); err == nil {
		t.Fatal("forwarded into a group alice is not a member of")
	}

	// Deleted messages and system notices cannot be forwarded.
	if err := a.svc.DeleteMessage(m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.svc.Forward(m.ID, []string{DMConv(c.id.ID)}); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("deleted message: got %v", err)
	}
	own, err := a.svc.CreateGroup("Mine", []string{c.id.ID})
	if err != nil {
		t.Fatal(err)
	}
	ms, _ := a.svc.Messages(GroupConv(own.ID), 0, 50)
	for _, x := range ms {
		if x.Kind == KindSystem {
			if _, err := a.svc.Forward(x.ID, []string{DMConv(c.id.ID)}); err == nil {
				t.Fatal("a system notice was forwarded")
			}
		}
	}
	if count() != before {
		t.Fatalf("refused forwards sent %d messages", count()-before)
	}
}
