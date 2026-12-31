package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Jeffiston/V-Chat/internal/identity"
	"github.com/Jeffiston/V-Chat/internal/p2p"
	"github.com/Jeffiston/V-Chat/internal/store"
)

// Message kinds.
const (
	KindText   = "text"
	KindFile   = "file"
	KindSystem = "system"
)

// MaxTextLen is the maximum length of a text message, in bytes.
const MaxTextLen = 32 * 1024

// envelope is the unit delivered to a peer's inbox.
type envelope struct {
	Type  string       `json:"type"` // msg | group | read | typing | react | edit | delete
	Name  string       `json:"name"` // sender's display name
	Msg   *wireMsg     `json:"msg,omitempty"`
	Group *store.Group `json:"group,omitempty"`
	Op    *wireOp      `json:"op,omitempty"`
}

type wireMsg struct {
	ID      string          `json:"id"`
	Group   string          `json:"group,omitempty"`
	SentAt  int64           `json:"sentAt"`
	Kind    string          `json:"kind"`
	Text    string          `json:"text,omitempty"`
	File    *store.FileMeta `json:"file,omitempty"`
	ReplyTo string          `json:"replyTo,omitempty"`
	Fwd     bool            `json:"fwd,omitempty"` // forwarded (older versions ignore it)
}

// wireOp carries the small operations on existing messages and chats.
type wireOp struct {
	IDs   []string `json:"ids,omitempty"`   // read: messages that were read
	ID    string   `json:"id,omitempty"`    // react / edit / delete: target message
	Group string   `json:"group,omitempty"` // typing / react: group id ("" for a direct chat)
	Emoji string   `json:"emoji,omitempty"` // react ("" removes the reaction)
	Text  string   `json:"text,omitempty"`  // edit
	At    int64    `json:"at,omitempty"`    // react / edit: sender's clock
}

// recipients returns the peers a message in conv must be delivered to.
func (s *Service) recipients(conv string) (to []string, groupID string, err error) {
	kind, id, ok := parseConv(conv)
	if !ok {
		return nil, "", ErrUnknownConv
	}
	if kind == "dm" {
		if id == s.id.ID {
			return nil, "", ErrUnknownConv
		}
		p, err := s.st.Peer(id)
		if err != nil {
			return nil, "", err
		}
		if p == nil {
			return nil, "", ErrUnknownConv
		}
		return []string{id}, "", nil
	}
	g, err := s.st.Group(id)
	if err != nil {
		return nil, "", err
	}
	if g == nil {
		return nil, "", ErrUnknownConv
	}
	if !g.HasMember(s.id.ID) {
		return nil, "", ErrNotMember
	}
	for _, m := range g.Members {
		if m != s.id.ID {
			to = append(to, m)
		}
	}
	return to, g.ID, nil
}

// cleanText validates and normalizes message text.
func cleanText(text string, allowEmpty bool) (string, bool) {
	text = strings.TrimRight(text, " \t\r\n")
	if (!allowEmpty && strings.TrimSpace(text) == "") || len(text) > MaxTextLen || !utf8.ValidString(text) {
		return "", false
	}
	return text, true
}

// SendText sends a text message to a conversation, optionally as a reply.
func (s *Service) SendText(conv, text, replyTo string) (*MessageView, error) {
	text, ok := cleanText(text, false)
	if !ok {
		return nil, ErrBadRequest
	}
	return s.send(conv, &store.Message{Kind: KindText, Text: text, ReplyTo: replyTo})
}

// SendFile stores the content of r as an attachment and sends it with an
// optional caption, optionally as a reply.
func (s *Service) SendFile(conv, caption, replyTo, name, mimeType string, r io.Reader) (*MessageView, error) {
	if _, _, err := s.recipients(conv); err != nil {
		return nil, err
	}
	caption, ok := cleanText(caption, true)
	if !ok {
		return nil, ErrBadRequest
	}
	if err := s.checkReply(conv, replyTo); err != nil {
		return nil, err
	}
	maxBytes := int64(s.cfg.Get().MaxFileMB) << 20
	hash, size, err := s.blobs.Put(r, "", maxBytes)
	if err != nil {
		if errors.Is(err, ErrTooLarge) {
			return nil, fmt.Errorf("%w: limit is %d MB", ErrTooLarge, s.cfg.Get().MaxFileMB)
		}
		return nil, err
	}
	meta := &store.FileMeta{Hash: hash, Name: cleanFileName(name), Size: size, Mime: s.detectMime(hash, name, mimeType)}
	return s.send(conv, &store.Message{Kind: KindFile, Text: strings.TrimSpace(caption), File: meta, ReplyTo: replyTo})
}

func (s *Service) detectMime(hash, name, given string) string {
	if t := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); t != "" {
		return cleanMime(t)
	}
	if given != "" && given != "application/octet-stream" {
		return cleanMime(given)
	}
	if f, err := s.blobs.Open(hash); err == nil {
		defer f.Close()
		buf := make([]byte, 512)
		n, _ := io.ReadFull(f, buf)
		return cleanMime(http.DetectContentType(buf[:n]))
	}
	return "application/octet-stream"
}

// checkReply verifies that replyTo (if set) is a message of the same chat.
func (s *Service) checkReply(conv, replyTo string) error {
	if replyTo == "" {
		return nil
	}
	q, err := s.st.Message(replyTo)
	if err != nil {
		return err
	}
	if q == nil || q.Conv != conv || q.Kind == KindSystem {
		return fmt.Errorf("%w: cannot reply to that message", ErrBadRequest)
	}
	return nil
}

func (s *Service) send(conv string, m *store.Message) (*MessageView, error) {
	to, groupID, err := s.recipients(conv)
	if err != nil {
		return nil, err
	}
	if err := s.checkReply(conv, m.ReplyTo); err != nil {
		return nil, err
	}
	ts := s.nextTS()
	s.mu.Lock()
	delete(s.typingAt, conv) // typing the next message should be announced at once
	s.mu.Unlock()
	m.ID = identity.RandomID()
	m.Conv = conv
	m.From = s.id.ID
	m.TS = ts
	m.SentAt = ts
	m.Read = true
	m.Pending = len(to)
	m.Recipients = len(to)
	if _, err := s.st.InsertMessage(m); err != nil {
		return nil, err
	}
	env := envelope{Type: "msg", Name: s.cfg.Get().Name, Msg: &wireMsg{
		ID: m.ID, Group: groupID, SentAt: m.SentAt, Kind: m.Kind, Text: m.Text, File: m.File, ReplyTo: m.ReplyTo,
		Fwd: m.Forwarded,
	}}
	if err := s.enqueue(to, m.ID, env); err != nil {
		return nil, err
	}
	v := s.messageView(*m)
	s.Bus.Publish(Event{Type: "message", Data: v})
	return &v, nil
}

func (s *Service) enqueue(to []string, ref string, env envelope) error {
	payload, err := json.Marshal(env)
	if err != nil {
		return err
	}
	for _, peer := range to {
		if err := s.st.Enqueue(peer, ref, payload); err != nil {
			return err
		}
	}
	for _, peer := range to {
		s.kick(peer)
	}
	return nil
}

// addSystem records a local system notice in a conversation.
func (s *Service) addSystem(conv, text string) {
	ts := s.nextTS()
	m := store.Message{ID: identity.RandomID(), Conv: conv, TS: ts, SentAt: ts, Kind: KindSystem, Text: text, Read: true}
	if _, err := s.st.InsertMessage(&m); err != nil {
		s.logf("store: %v", err)
		return
	}
	s.Bus.Publish(Event{Type: "message", Data: s.messageView(m)})
}

// ---- receiving (p2p.Handler) ----

// HandleEnvelope processes an envelope delivered by a peer.
func (s *Service) HandleEnvelope(from p2p.Sender, body []byte) error {
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return fmt.Errorf("bad envelope: %w", err)
	}
	if from.ID == s.id.ID {
		return errors.New("message from self")
	}
	if err := s.ensurePeer(from, env.Name); err != nil {
		return err
	}
	switch env.Type {
	case "msg":
		if env.Msg == nil {
			return errors.New("missing msg")
		}
		return s.receiveMessage(from, env.Msg)
	case "group":
		if env.Group == nil {
			return errors.New("missing group")
		}
		return s.receiveGroup(from, *env.Group)
	case "read", "typing", "react", "edit", "delete":
		if env.Op == nil {
			return errors.New("missing op")
		}
		return s.receiveOp(from, env.Type, env.Op)
	}
	return fmt.Errorf("unknown envelope type %q", env.Type)
}

// ensurePeer records a sender we have not discovered yet (e.g. discovery
// packets are blocked but HTTP works).
func (s *Service) ensurePeer(from p2p.Sender, name string) error {
	p, err := s.st.Peer(from.ID)
	if err != nil {
		return err
	}
	if p != nil {
		if p.Hidden { // they wrote to us again: show the chat again
			p.Hidden = false
			if err := s.st.UpsertPeer(*p); err != nil {
				return err
			}
			s.publishPeer(*p)
		}
		return nil
	}
	np := store.Peer{ID: from.ID, Name: cleanName(name, from.ID), Key: from.Key, Addr: from.Addr}
	if err := s.st.UpsertPeer(np); err != nil {
		return err
	}
	s.publishPeer(np)
	return nil
}

func (s *Service) receiveMessage(from p2p.Sender, w *wireMsg) error {
	if !identity.ValidID(w.ID) || len(w.Text) > MaxTextLen || !utf8.ValidString(w.Text) ||
		(w.ReplyTo != "" && !identity.ValidID(w.ReplyTo)) {
		return errors.New("invalid message")
	}
	switch w.Kind {
	case KindText:
		if w.File != nil {
			return errors.New("invalid message")
		}
	case KindFile:
		if w.File == nil || !p2p.ValidHash(w.File.Hash) || w.File.Size < 0 {
			return errors.New("invalid attachment")
		}
		w.File.Name = cleanFileName(w.File.Name)
		w.File.Mime = cleanMime(w.File.Mime)
	default:
		return fmt.Errorf("unsupported message kind %q", w.Kind)
	}

	conv := DMConv(from.ID)
	if w.Group != "" {
		g, err := s.st.Group(w.Group)
		if err != nil {
			return err
		}
		if g == nil || !g.HasMember(from.ID) || !g.HasMember(s.id.ID) {
			s.logf("dropping group message %s from %s: not a member", w.ID, from.ID[:8])
			return nil // permanent: do not make the sender retry
		}
		conv = GroupConv(g.ID)
	}
	if existing, err := s.st.Message(w.ID); err != nil || existing != nil {
		return err // duplicate delivery: acknowledge
	}
	if w.File != nil && !s.blobs.Has(w.File.Hash) {
		return p2p.ErrRetryLater
	}
	m := store.Message{ID: w.ID, Conv: conv, From: from.ID, TS: s.nextTS(), SentAt: w.SentAt,
		Kind: w.Kind, Text: w.Text, File: w.File, ReplyTo: w.ReplyTo, Forwarded: w.Fwd}
	inserted, err := s.st.InsertMessage(&m)
	if err != nil || !inserted {
		return err
	}
	s.Bus.Publish(Event{Type: "message", Data: s.messageView(m)})
	s.publishUnread()
	s.notifyMessage(&m)
	return nil
}

// notifyMessage shows a pop-up (and plays a sound) for a new message,
// rate-limited per chat: during a burst of messages the chat notifies once,
// then once more when the cooldown ends if new messages are still unread.
func (s *Service) notifyMessage(m *store.Message) {
	if !s.cfg.Get().Notifications || s.uiWatching(m.Conv) {
		s.resetBurst(m.Conv)
		return
	}
	now := time.Now()
	s.mu.Lock()
	b := s.bursts[m.Conv]
	if b == nil {
		b = &burst{}
		s.bursts[m.Conv] = b
	}
	if now.Sub(b.last) >= s.cooldown {
		b.last, b.pending, b.latest = now, 0, nil
		s.mu.Unlock()
		s.showMessageNotification(m, 1)
		return
	}
	b.pending++
	b.latest = m
	if b.timer == nil {
		conv := m.Conv
		b.timer = time.AfterFunc(b.last.Add(s.cooldown).Sub(now), func() { s.flushBurst(conv) })
	}
	s.mu.Unlock()
}

// flushBurst runs when a chat's cooldown ends with messages held back.
func (s *Service) flushBurst(conv string) {
	s.mu.Lock()
	b := s.bursts[conv]
	if b == nil || s.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	b.timer = nil
	count, latest := b.pending, b.latest
	b.pending, b.latest = 0, nil
	if count == 0 || latest == nil {
		s.mu.Unlock()
		return
	}
	b.last = time.Now() // the reminder starts a new cooldown
	s.mu.Unlock()
	cur, err := s.st.Message(latest.ID)
	if err != nil || cur == nil || cur.Read || !s.cfg.Get().Notifications || s.uiWatching(conv) {
		return // already read (or being read) meanwhile
	}
	s.showMessageNotification(cur, count)
}

// resetBurst forgets a chat's cooldown (the user read or is reading it).
func (s *Service) resetBurst(conv string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b := s.bursts[conv]; b != nil {
		if b.timer != nil {
			b.timer.Stop()
		}
		delete(s.bursts, conv)
	}
}

// showMessageNotification shows the pop-up for m; count > 1 summarizes
// several new messages of the chat.
func (s *Service) showMessageNotification(m *store.Message, count int) {
	c := s.cfg.Get()
	title := s.nameOf(m.From, false)
	if kind, gid, _ := parseConv(m.Conv); kind == "group" {
		if g, _ := s.st.Group(gid); g != nil {
			title += " @ " + g.Name
		}
	}
	body := "New message"
	if count > 1 {
		body = fmt.Sprintf("%d new messages", count)
	}
	if c.NotifyPreview {
		if count > 1 {
			body += " · " + Preview(m)
		} else {
			body = Preview(m)
		}
	}
	s.notify(title, body, m.Conv)
}

// Preview returns a one-line summary of a message for notifications.
func Preview(m *store.Message) string {
	if m.Deleted {
		return "🚫 This message was deleted"
	}
	text := strings.Join(strings.Fields(PlainText(m.Text)), " ")
	if m.File != nil {
		prefix := "📎 " + m.File.Name
		if strings.HasPrefix(m.File.Mime, "image/") {
			prefix = "📷 Photo"
		}
		if text != "" {
			text = prefix + ": " + text
		} else {
			text = prefix
		}
	}
	return limit(text, 140)
}

// HasBlob implements p2p.Handler.
func (s *Service) HasBlob(hash string) bool { return s.blobs.Has(hash) }

// StoreBlob implements p2p.Handler.
func (s *Service) StoreBlob(from p2p.Sender, hash string, r io.Reader) error {
	_, _, err := s.blobs.Put(r, hash, int64(s.cfg.Get().MaxFileMB)<<20)
	return err
}

// BlobPath returns the local path of an attachment, with its metadata.
func (s *Service) BlobPath(hash string) (string, *store.FileMeta, error) {
	if !p2p.ValidHash(hash) || !s.blobs.Has(hash) {
		return "", nil, ErrUnknownConv
	}
	meta, err := s.st.FileByHash(hash)
	if err != nil || meta == nil {
		return "", nil, ErrUnknownConv
	}
	return s.blobs.Path(hash), meta, nil
}

func cleanFileName(n string) string {
	n = strings.ReplaceAll(n, "\\", "/")
	if i := strings.LastIndex(n, "/"); i >= 0 {
		n = n[i+1:]
	}
	n = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, n)
	n = strings.Trim(n, ". ")
	if n == "" {
		n = "file"
	}
	return limit(n, 200)
}

func cleanMime(m string) string {
	t, _, err := mime.ParseMediaType(m)
	if err != nil || len(t) > 100 {
		return "application/octet-stream"
	}
	return t
}
