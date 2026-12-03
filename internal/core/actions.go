package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Jeffiston/V-Chat/internal/identity"
	"github.com/Jeffiston/V-Chat/internal/p2p"
	"github.com/Jeffiston/V-Chat/internal/store"
)

// Operations on existing messages: reactions, edits, deletes, read receipts
// and typing notices. Reactions, edits, deletes and receipts go through the
// store-and-forward outbox; typing notices are best-effort and never queued.

// DefaultEditWindow is how long after sending a message it may still be
// edited (and only while no recipient has seen it).
const DefaultEditWindow = time.Hour

// editGrace tolerates small clock differences when a receiver checks an
// edit against EditWindow.
const editGrace = 2 * time.Minute

// editable reports whether the local user may still edit their message m.
// ErrBadRequest explains why not.
func (s *Service) editable(m *store.Message) error {
	switch {
	case m.From != s.id.ID || m.Kind != KindText || m.Deleted:
		return fmt.Errorf("%w: you can only edit your own text messages", ErrBadRequest)
	case m.ReadCount > 0:
		return fmt.Errorf("%w: this message has already been seen, so it can no longer be edited", ErrBadRequest)
	case time.Since(time.UnixMilli(m.SentAt)) > s.editWindow:
		return fmt.Errorf("%w: messages can only be edited for %s after sending", ErrBadRequest, fmtDuration(s.editWindow))
	}
	return nil
}

func fmtDuration(d time.Duration) string {
	if d%time.Hour == 0 {
		if d == time.Hour {
			return "1 hour"
		}
		return fmt.Sprintf("%d hours", d/time.Hour)
	}
	return fmt.Sprintf("%d minutes", d/time.Minute)
}

const (
	maxEmojiLen    = 64 // bytes; the longest standard emoji is 28
	typingInterval = 3 * time.Second
	maxReadIDs     = 500
)

// loadMessage loads a non-system message by id.
func (s *Service) loadMessage(id string) (*store.Message, error) {
	if !identity.ValidID(id) {
		return nil, ErrBadRequest
	}
	m, err := s.st.Message(id)
	if err != nil {
		return nil, err
	}
	if m == nil || m.Kind == KindSystem {
		return nil, ErrUnknownConv
	}
	return m, nil
}

func (s *Service) publishUpdate(id string) {
	if m, err := s.st.Message(id); err == nil && m != nil {
		s.Bus.Publish(Event{Type: "update", Data: s.messageView(*m)})
	}
}

// React sets the local user's reaction to a message ("" removes it).
func (s *Service) React(msgID, emoji string) (*MessageView, error) {
	emoji = strings.TrimSpace(emoji)
	if len(emoji) > maxEmojiLen || !utf8.ValidString(emoji) || strings.ContainsAny(emoji, "\x00\r\n\t") {
		return nil, ErrBadRequest
	}
	m, err := s.loadMessage(msgID)
	if err != nil {
		return nil, err
	}
	if m.Deleted {
		return nil, ErrBadRequest
	}
	to, groupID, err := s.recipients(m.Conv)
	if err != nil {
		return nil, err
	}
	at := time.Now().UnixMilli()
	changed, err := s.st.SetReaction(m.ID, s.id.ID, emoji, at)
	if err != nil {
		return nil, err
	}
	if changed {
		op := &wireOp{ID: m.ID, Group: groupID, Emoji: emoji, At: at}
		if err := s.enqueue(to, "", envelope{Type: "react", Name: s.cfg.Get().Name, Op: op}); err != nil {
			return nil, err
		}
		s.publishUpdate(m.ID)
	}
	v := s.messageView(*m)
	return &v, nil
}

// EditMessage changes the text of one of the local user's text messages.
func (s *Service) EditMessage(msgID, text string) (*MessageView, error) {
	text, ok := cleanText(text, false)
	if !ok {
		return nil, ErrBadRequest
	}
	m, err := s.loadMessage(msgID)
	if err != nil {
		return nil, err
	}
	if err := s.editable(m); err != nil {
		return nil, err
	}
	if text == m.Text {
		v := s.messageView(*m)
		return &v, nil
	}
	to, _, err := s.recipients(m.Conv)
	if err != nil {
		return nil, err
	}
	at := time.Now().UnixMilli()
	if at <= m.EditedAt {
		at = m.EditedAt + 1
	}
	if _, err := s.st.EditMessage(m.ID, text, at); err != nil {
		return nil, err
	}
	if err := s.enqueue(to, "", envelope{Type: "edit", Name: s.cfg.Get().Name, Op: &wireOp{ID: m.ID, Text: text, At: at}}); err != nil {
		return nil, err
	}
	s.publishUpdate(m.ID)
	m, _ = s.st.Message(msgID)
	v := s.messageView(*m)
	return &v, nil
}

// DeleteMessage deletes one of the local user's messages for everyone.
func (s *Service) DeleteMessage(msgID string) error {
	m, err := s.loadMessage(msgID)
	if err != nil {
		return err
	}
	if m.From != s.id.ID {
		return fmt.Errorf("%w: you can only delete your own messages", ErrBadRequest)
	}
	if m.Deleted {
		return nil
	}
	to, _, err := s.recipients(m.Conv)
	if err != nil {
		return err
	}
	if _, err := s.st.DeleteMessage(m.ID); err != nil {
		return err
	}
	if err := s.enqueue(to, "", envelope{Type: "delete", Name: s.cfg.Get().Name, Op: &wireOp{ID: m.ID}}); err != nil {
		return err
	}
	s.publishUpdate(m.ID)
	return nil
}

// SendTyping tells the online participants of conv that the user is typing.
// Notices are rate-limited and never queued for offline peers.
func (s *Service) SendTyping(conv string) error {
	to, groupID, err := s.recipients(conv)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if time.Since(s.typingAt[conv]) < typingInterval {
		s.mu.Unlock()
		return nil
	}
	s.typingAt[conv] = time.Now()
	ctx := s.ctx
	s.mu.Unlock()

	body, err := json.Marshal(envelope{Type: "typing", Name: s.cfg.Get().Name, Op: &wireOp{Group: groupID}})
	if err != nil {
		return err
	}
	for _, id := range to {
		if !s.IsOnline(id) {
			continue
		}
		p, err := s.st.Peer(id)
		if err != nil || p == nil || p.Port == 0 {
			continue
		}
		go func(p store.Peer) {
			c, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			_ = s.client.PostEnvelope(c, p.Addr, p.Port, p.ID, body)
		}(*p)
	}
	return nil
}

// sendReadReceipts tells the senders of refs that their messages were read.
func (s *Service) sendReadReceipts(refs []store.MsgRef) {
	if !s.cfg.Get().ReadReceipts {
		return
	}
	bySender := map[string][]string{}
	for _, r := range refs {
		if r.Sender != "" && r.Sender != s.id.ID {
			bySender[r.Sender] = append(bySender[r.Sender], r.ID)
		}
	}
	name := s.cfg.Get().Name
	for sender, ids := range bySender {
		for len(ids) > 0 {
			n := min(len(ids), maxReadIDs)
			env := envelope{Type: "read", Name: name, Op: &wireOp{IDs: ids[:n]}}
			if err := s.enqueue([]string{sender}, "", env); err != nil {
				s.logf("read receipts: %v", err)
			}
			ids = ids[n:]
		}
	}
}

// ---- receiving ----

// TypingEvent is published to the UI when a peer is typing.
type TypingEvent struct {
	Conv string `json:"conv"`
	From string `json:"from"`
	Name string `json:"name"`
}

// opConv resolves the conversation an operation refers to and checks that
// both the sender and the local user take part in it.
func (s *Service) opConv(from, groupID string) (string, error) {
	if groupID == "" {
		return DMConv(from), nil
	}
	if !identity.ValidID(groupID) {
		return "", errors.New("invalid group")
	}
	g, err := s.st.Group(groupID)
	if err != nil {
		return "", err
	}
	if g == nil || !g.HasMember(from) || !g.HasMember(s.id.ID) {
		return "", nil // not (or no longer) a shared group: ignore
	}
	return GroupConv(g.ID), nil
}

func (s *Service) receiveOp(from p2p.Sender, typ string, op *wireOp) error {
	switch typ {
	case "typing":
		conv, err := s.opConv(from.ID, op.Group)
		if err != nil || conv == "" {
			return err
		}
		s.Bus.Publish(Event{Type: "typing", Data: TypingEvent{Conv: conv, From: from.ID, Name: s.nameOf(from.ID, false)}})
		return nil

	case "read":
		if len(op.IDs) > maxReadIDs {
			return errors.New("too many ids")
		}
		for _, id := range op.IDs {
			s.receiveReadReceipt(from.ID, id)
		}
		return nil

	case "react":
		if !identity.ValidID(op.ID) || len(op.Emoji) > maxEmojiLen || !utf8.ValidString(op.Emoji) {
			return errors.New("invalid reaction")
		}
		conv, err := s.opConv(from.ID, op.Group)
		if err != nil || conv == "" {
			return err
		}
		m, err := s.st.Message(op.ID)
		if err != nil {
			return err
		}
		if m != nil && (m.Conv != conv || m.Deleted || m.Kind == KindSystem) {
			return nil
		}
		// The reaction is stored even if we do not have the message (yet):
		// it is shown once the message arrives.
		changed, err := s.st.SetReaction(op.ID, from.ID, op.Emoji, op.At)
		if err != nil {
			return err
		}
		if changed && m != nil {
			s.publishUpdate(m.ID)
		}
		return nil

	case "edit", "delete":
		if !identity.ValidID(op.ID) {
			return errors.New("invalid message id")
		}
		m, err := s.st.Message(op.ID)
		if err != nil {
			return err
		}
		if m == nil || m.From != from.ID || m.Kind == KindSystem {
			return nil // only the author may edit or delete; unknown messages are ignored
		}
		var changed bool
		if typ == "delete" {
			changed, err = s.st.DeleteMessage(m.ID)
		} else {
			text, ok := cleanText(op.Text, false)
			if !ok || m.Kind != KindText {
				return nil
			}
			// Edits are only allowed while the message is unseen and young.
			// We enforce it here too: we may have seen it before the sender
			// got our read receipt (or we do not send receipts at all).
			if m.Read || time.Duration(op.At-m.SentAt)*time.Millisecond > s.editWindow+editGrace {
				s.logf("ignoring edit of message %s: already seen or too old", m.ID[:8])
				return nil
			}
			changed, err = s.st.EditMessage(m.ID, text, op.At)
		}
		if err != nil {
			return err
		}
		if changed {
			s.publishUpdate(m.ID)
		}
		return nil
	}
	return fmt.Errorf("unknown operation %q", typ)
}

func (s *Service) receiveReadReceipt(reader, id string) {
	if !identity.ValidID(id) {
		return
	}
	m, err := s.st.Message(id)
	if err != nil || m == nil || m.From != s.id.ID {
		return
	}
	// The reader must be a recipient of the message's conversation.
	kind, cid, _ := parseConv(m.Conv)
	if kind == "dm" && cid != reader {
		return
	}
	if kind == "group" {
		g, _ := s.st.Group(cid)
		if g == nil || !g.HasMember(reader) {
			return
		}
	}
	added, err := s.st.AddReadReceipt(id, reader, time.Now().UnixMilli())
	if err != nil || !added {
		return
	}
	if m.ReadCount == 0 {
		// First reader: the message can no longer be edited.
		s.publishUpdate(id)
	} else if m.Recipients > 0 && m.ReadCount+1 >= m.Recipients && m.Pending == 0 {
		s.Bus.Publish(Event{Type: "status", Data: map[string]string{"id": id, "status": "read"}})
	}
}

// ReadInfo lists who has read one of the local user's messages.
type ReadInfo struct {
	Name string `json:"name"`
	At   int64  `json:"at"`
}

// MessageInfo returns the read receipts of one of the local user's messages.
func (s *Service) MessageInfo(msgID string) ([]ReadInfo, error) {
	m, err := s.loadMessage(msgID)
	if err != nil {
		return nil, err
	}
	if m.From != s.id.ID {
		return nil, ErrBadRequest
	}
	rs, err := s.st.ReadBy(msgID)
	if err != nil {
		return nil, err
	}
	out := make([]ReadInfo, 0, len(rs))
	for _, r := range rs {
		out = append(out, ReadInfo{Name: s.nameOf(r.Peer, false), At: r.TS})
	}
	return out, nil
}
