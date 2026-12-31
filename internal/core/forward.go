package core

import (
	"fmt"
	"strings"

	"github.com/Jeffiston/V-Chat/internal/store"
)

// MaxForwardTargets is the most chats one message can be forwarded to at once.
const MaxForwardTargets = 20

// Forward sends a copy of message msgID to each chat in convs (people or
// groups, the message's own chat included). The copies are new messages from
// the local user, marked as forwarded. An attachment is sent from the local
// blob store again, without copying it; the outbox uploads it to recipients
// that do not have it yet, as for any other file. Every target is checked
// before anything is sent, so a bad target sends nothing.
func (s *Service) Forward(msgID string, convs []string) ([]MessageView, error) {
	m, err := s.loadMessage(msgID)
	if err != nil {
		return nil, err
	}
	if m.Deleted {
		return nil, fmt.Errorf("%w: a deleted message cannot be forwarded", ErrBadRequest)
	}
	if m.File != nil && !s.blobs.Has(m.File.Hash) {
		return nil, fmt.Errorf("%w: the attachment is no longer on this computer", ErrBadRequest)
	}
	seen := map[string]bool{}
	var targets []string
	for _, c := range convs {
		c = strings.TrimSpace(c)
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		targets = append(targets, c)
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("%w: choose at least one chat", ErrBadRequest)
	}
	if len(targets) > MaxForwardTargets {
		return nil, fmt.Errorf("%w: at most %d chats at once", ErrBadRequest, MaxForwardTargets)
	}
	for _, c := range targets {
		if _, _, err := s.recipients(c); err != nil {
			return nil, err
		}
	}
	out := make([]MessageView, 0, len(targets))
	for _, c := range targets {
		cp := &store.Message{Kind: m.Kind, Text: m.Text, Forwarded: true}
		if m.File != nil {
			f := *m.File
			cp.File = &f
		}
		v, err := s.send(c, cp)
		if err != nil {
			return out, err
		}
		out = append(out, *v)
	}
	return out, nil
}
