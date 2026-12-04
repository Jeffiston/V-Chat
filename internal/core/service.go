// Package core contains the V-Chat service: presence, messaging, groups,
// file transfer and the store-and-forward outbox.
package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Jeffiston/V-Chat/internal/config"
	"github.com/Jeffiston/V-Chat/internal/discovery"
	"github.com/Jeffiston/V-Chat/internal/identity"
	"github.com/Jeffiston/V-Chat/internal/p2p"
	"github.com/Jeffiston/V-Chat/internal/sound"
	"github.com/Jeffiston/V-Chat/internal/store"
)

// Version is the application version (set with -ldflags at build time).
var Version = "0.4.1-dev"

// Notifier shows desktop notifications and the unread badge (tray).
type Notifier interface {
	Notify(n Notification)
	SetUnread(n int)
}

type nopNotifier struct{}

func (nopNotifier) Notify(Notification) {}
func (nopNotifier) SetUnread(int)       {}

// DonateURL is the default "Buy me a coffee" link (set with -ldflags; the
// donateURL setting in config.json overrides it). Empty hides the link.
var DonateURL = ""

// Autostarter registers the app to start at sign-in.
type Autostarter interface {
	Enabled() bool
	SetEnabled(on bool) error
}

// Options configures a Service.
type Options struct {
	Config    *config.Config
	Identity  *identity.Identity
	Store     *store.Store
	Blobs     *BlobStore
	Client    *p2p.Client
	P2PPort   int
	Autostart Autostarter // nil if starting at sign-in is not available
	// Portable: this copy keeps its data next to the program.
	Portable bool
	// EditWindow overrides DefaultEditWindow (tests).
	EditWindow time.Duration
	// NotifyCooldown overrides DefaultNotifyCooldown (tests).
	NotifyCooldown time.Duration
	// UpdateStatus reports the network updater's status for the UI.
	UpdateStatus func() any
	// PlaySound plays a notification sound (nil: no sounds).
	PlaySound     func(name string)
	OnlineTimeout time.Duration
	Logf          func(format string, args ...any)
}

// Service is the heart of V-Chat.
type Service struct {
	cfg          *config.Config
	id           *identity.Identity
	st           *store.Store
	blobs        *BlobStore
	client       *p2p.Client
	p2pPort      int
	autostart    Autostarter
	portable     bool
	playSound    func(string)
	updateStatus func() any
	editWindow   time.Duration
	cooldown     time.Duration // per-chat quiet time between notifications
	timeout      time.Duration
	logf         func(string, ...any)

	// Bus delivers live events to UI clients.
	Bus *Bus

	mu       sync.Mutex
	ctx      context.Context
	notifier Notifier
	announce func()
	online   map[string]time.Time
	ui       uiState
	uiConns  int // connected UI event streams
	workers  map[string]*worker
	lastTS   int64
	typingAt map[string]time.Time // conv -> last typing notice we sent
	soundAt  time.Time            // last notification sound
	bursts   map[string]*burst    // per chat: notification cooldown state
}

// burst tracks notifications of one chat: after a pop-up (and sound), the
// chat stays quiet for the cooldown; messages arriving meanwhile are summed
// up in one more notification when it ends, if they are still unread.
type burst struct {
	last    time.Time      // last notification shown for this chat
	pending int            // messages held back since then
	latest  *store.Message // newest held-back message
	timer   *time.Timer
}

type uiState struct {
	visible   bool
	conv      string
	webNotify bool // the UI can show browser notifications
	at        time.Time
}

type worker struct {
	running bool
	dirty   bool
	backoff time.Duration
	retryAt time.Time
}

// Errors returned to the UI.
var (
	ErrUnknownConv = errors.New("unknown conversation")
	ErrNotMember   = errors.New("you are not a member of this group")
	ErrNotAdmin    = errors.New("only group admins can do that")
	ErrBadRequest  = errors.New("invalid request")
)

// New creates a service.
func New(o Options) *Service {
	if o.OnlineTimeout <= 0 {
		o.OnlineTimeout = 17 * time.Second
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	if o.EditWindow <= 0 {
		o.EditWindow = DefaultEditWindow
	}
	if o.NotifyCooldown <= 0 {
		o.NotifyCooldown = DefaultNotifyCooldown
	}
	return &Service{
		cfg:          o.Config,
		id:           o.Identity,
		st:           o.Store,
		blobs:        o.Blobs,
		client:       o.Client,
		p2pPort:      o.P2PPort,
		autostart:    o.Autostart,
		portable:     o.Portable,
		playSound:    o.PlaySound,
		editWindow:   o.EditWindow,
		updateStatus: o.UpdateStatus,
		cooldown:     o.NotifyCooldown,
		bursts:       map[string]*burst{},
		timeout:      o.OnlineTimeout,
		logf:         o.Logf,
		Bus:          NewBus(),
		ctx:          context.Background(),
		notifier:     nopNotifier{},
		announce:     func() {},
		online:       map[string]time.Time{},
		workers:      map[string]*worker{},
		typingAt:     map[string]time.Time{},
	}
}

// SetNotifier installs the desktop notifier.
func (s *Service) SetNotifier(n Notifier) {
	s.mu.Lock()
	s.notifier = n
	s.mu.Unlock()
	if total, err := s.st.UnreadTotal(); err == nil {
		n.SetUnread(total)
	}
}

// SetAnnouncer installs the function that triggers an immediate discovery announcement.
func (s *Service) SetAnnouncer(f func()) {
	s.mu.Lock()
	s.announce = f
	s.mu.Unlock()
}

// SelfID returns the local user's ID.
func (s *Service) SelfID() string { return s.id.ID }

// Run runs background maintenance (presence expiry, outbox retries) until ctx ends.
func (s *Service) Run(ctx context.Context) {
	s.mu.Lock()
	s.ctx = ctx
	s.mu.Unlock()
	presence := time.NewTicker(2 * time.Second)
	defer presence.Stop()
	sweep := time.NewTicker(10 * time.Second)
	defer sweep.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-presence.C:
			s.expirePresence()
		case <-sweep.C:
			if peers, err := s.st.OutboxPeers(); err == nil {
				for _, p := range peers {
					s.kick(p)
				}
			}
		}
	}
}

func (s *Service) notif() Notifier {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notifier
}

// nextTS returns a strictly increasing local timestamp in unix ms.
func (s *Service) nextTS() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	ts := time.Now().UnixMilli()
	if ts <= s.lastTS {
		ts = s.lastTS + 1
	}
	s.lastTS = ts
	return ts
}

// ---- presence ----

// OnHello is called by discovery for every verified announcement.
func (s *Service) OnHello(seen discovery.Seen) {
	now := time.Now()
	p := store.Peer{
		ID: seen.ID, Name: cleanName(seen.Name, seen.ID), Key: seen.Key, Addr: seen.Addr, Port: seen.Port,
		Host: limit(seen.Host, 64), OS: limit(seen.OS, 16), LastSeen: now.UnixMilli(),
	}
	old, err := s.st.Peer(p.ID)
	if err != nil {
		s.logf("store: %v", err)
		return
	}
	changed := old == nil || old.Name != p.Name || old.Addr != p.Addr || old.Port != p.Port || old.Host != p.Host ||
		old.Key != p.Key || old.Hidden // a peer whose chat was deleted reappears when it comes back
	s.mu.Lock()
	_, wasOnline := s.online[p.ID]
	s.online[p.ID] = now
	if w := s.workers[p.ID]; w != nil && (!wasOnline || changed) {
		w.backoff, w.retryAt = 0, time.Time{}
	}
	s.mu.Unlock()
	if changed || !wasOnline || p.LastSeen-old.LastSeen > 30_000 {
		if err := s.st.UpsertPeer(p); err != nil {
			s.logf("store: %v", err)
		}
	}
	if changed || !wasOnline {
		if !wasOnline {
			s.logf("peer online: %s (%s) at %s:%d", p.Name, p.ID[:8], p.Addr, p.Port)
		}
		s.publishPeer(p)
		s.kick(p.ID)
	}
}

// OnBye is called when a peer announces that it is shutting down.
func (s *Service) OnBye(id string) {
	s.mu.Lock()
	_, was := s.online[id]
	delete(s.online, id)
	s.mu.Unlock()
	if was {
		if p, _ := s.st.Peer(id); p != nil {
			s.logf("peer offline: %s (%s)", p.Name, id[:8])
			s.publishPeer(*p)
		}
	}
}

func (s *Service) expirePresence() {
	var gone []string
	s.mu.Lock()
	for id, t := range s.online {
		if time.Since(t) > s.timeout {
			delete(s.online, id)
			gone = append(gone, id)
		}
	}
	s.mu.Unlock()
	for _, id := range gone {
		if p, _ := s.st.Peer(id); p != nil {
			s.logf("peer timed out: %s (%s)", p.Name, id[:8])
			s.publishPeer(*p)
		}
	}
}

// IsOnline reports whether a peer is currently online.
func (s *Service) IsOnline(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.online[id]
	return ok
}

func (s *Service) publishPeer(p store.Peer) {
	s.Bus.Publish(Event{Type: "peer", Data: s.peerView(p)})
}

// ---- UI state & settings ----

// SetUIState records whether the web UI is visible, which chat is open and
// whether it can show browser notifications. Notifications for a chat the
// user is looking at are suppressed.
func (s *Service) SetUIState(visible bool, conv string, webNotify bool) {
	s.mu.Lock()
	s.ui = uiState{visible: visible, conv: conv, webNotify: webNotify, at: time.Now()}
	s.mu.Unlock()
}

// AttachUI registers a connected UI event stream; call the returned function
// when it disconnects.
func (s *Service) AttachUI() (detach func()) {
	s.mu.Lock()
	s.uiConns++
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			s.uiConns--
			s.mu.Unlock()
		})
	}
}

// PublishMe pushes the current Me (settings, update status) to the UI.
func (s *Service) PublishMe() {
	s.Bus.Publish(Event{Type: "me", Data: s.Me()})
}

// UIFocused reports whether the user is in the chat window right now.
func (s *Service) UIFocused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.uiFocusedLocked()
}

// UIAttached reports whether a chat window is connected.
func (s *Service) UIAttached() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.uiConns > 0
}

// ShowInUI asks the open chat window(s) to come to the front and, if conv
// is set, to open that chat.
func (s *Service) ShowInUI(conv string) {
	s.Bus.Publish(Event{Type: "show", Data: map[string]string{"conv": conv}})
}

// Notification describes a new-message pop-up. Conv is the chat to open
// when it is clicked; Persistent keeps it on screen until then.
type Notification struct {
	Title      string `json:"title"`
	Body       string `json:"body"`
	Conv       string `json:"conv"`
	Persistent bool   `json:"persistent"`
}

// DefaultNotifyCooldown is the quiet time per chat after a notification:
// messages arriving meanwhile produce one more notification when it ends.
const DefaultNotifyCooldown = 10 * time.Second

// notify shows a notification and plays the notification sound, unless the
// user is in the chat window (visible and focused): then it stays silent.
// When a chat window is open and allowed to show browser notifications, the
// window shows the pop-up (clicking it focuses the right chat); otherwise
// the tray shows a native one. A notification never marks anything as read.
func (s *Service) notify(title, body, conv string) {
	c := s.cfg.Get()
	n := Notification{Title: title, Body: body, Conv: conv, Persistent: c.PersistentNotify}
	s.mu.Lock()
	viaUI := s.uiConns > 0 && s.ui.webNotify
	notifier := s.notifier
	playSound := s.playSound != nil && c.Sound != sound.Off && c.Sound != "" &&
		!s.uiFocusedLocked() && time.Since(s.soundAt) > soundGap(c.Sound)
	if playSound {
		s.soundAt = time.Now()
	}
	s.mu.Unlock()
	if playSound {
		go s.playSound(c.Sound)
	}
	if viaUI {
		s.Bus.Publish(Event{Type: "notify", Data: n})
		return
	}
	go notifier.Notify(n)
}

// uiFocusedLocked reports whether the user is in the chat window (visible
// and focused). Caller holds s.mu.
func (s *Service) uiFocusedLocked() bool {
	return s.uiConns > 0 && s.ui.visible && time.Since(s.ui.at) < 45*time.Second
}

// soundGap is the minimum time between two notification sounds: at least
// 2 s, and never before the previous sound has finished.
func soundGap(name string) time.Duration {
	return max(2*time.Second, sound.Length(name))
}

// PreviewSound plays a notification sound (from the settings dialog).
func (s *Service) PreviewSound(name string) error {
	if !sound.Valid(name) {
		return ErrBadRequest
	}
	if s.playSound != nil && name != sound.Off {
		go s.playSound(name)
	}
	return nil
}

func (s *Service) uiWatching(conv string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ui.visible && s.ui.conv == conv && time.Since(s.ui.at) < 45*time.Second
}

// Me describes the local user.
type Me struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Host          string   `json:"host"`
	OS            string   `json:"os"`
	Addrs         []string `json:"addrs"`
	P2PPort       int      `json:"p2pPort"`
	Version       string   `json:"version"`
	Notifications bool     `json:"notifications"`
	NotifyPreview bool     `json:"notifyPreview"`
	ReadReceipts  bool     `json:"readReceipts"`
	MaxFileMB     int      `json:"maxFileMB"`
	InactiveDays  int      `json:"inactiveDays"`
	// EditWindowMin: own messages can be edited this many minutes after
	// sending, as long as nobody has seen them.
	EditWindowMin int `json:"editWindowMin"`
	// PersistentNotify keeps pop-ups on screen until the chat is opened.
	PersistentNotify bool     `json:"persistentNotify"`
	Sound            string   `json:"sound"`
	Sounds           []string `json:"sounds"`
	EmojiSuggest     bool     `json:"emojiSuggest"`
	DonateURL        string   `json:"donateURL"`
	// Update is the network updater's status (enabled, version, state...).
	Update any `json:"update,omitempty"`
	// Autostart reports whether V-Chat starts at sign-in; AutostartAvailable
	// is false when it cannot be configured (e.g. a "go run" build).
	Autostart          bool `json:"autostart"`
	AutostartAvailable bool `json:"autostartAvailable"`
	// Portable: the data lives next to the program (DataDir), not in the
	// user profile.
	Portable bool   `json:"portable"`
	DataDir  string `json:"dataDir"`
}

// Me returns information about the local user.
func (s *Service) Me() Me {
	c := s.cfg.Get()
	host, _ := os.Hostname()
	me := Me{
		ID: s.id.ID, Name: c.Name, Host: host, OS: runtime.GOOS, Addrs: discovery.LocalIPv4s(),
		P2PPort: s.p2pPort, Version: Version, Notifications: c.Notifications, NotifyPreview: c.NotifyPreview,
		ReadReceipts: c.ReadReceipts, MaxFileMB: c.MaxFileMB, InactiveDays: InactiveDays,
		EditWindowMin:    int(s.editWindow / time.Minute),
		PersistentNotify: c.PersistentNotify, Sound: c.Sound, Sounds: sound.Names, DonateURL: DonateURL,
		EmojiSuggest: c.EmojiSuggest, Portable: s.portable, DataDir: s.cfg.DataDir,
	}
	if c.DonateURL != "" {
		me.DonateURL = c.DonateURL
	}
	if s.updateStatus != nil {
		me.Update = s.updateStatus()
	}
	if s.autostart != nil {
		me.AutostartAvailable = true
		me.Autostart = s.autostart.Enabled()
	}
	return me
}

// Announcement returns the fields discovery puts in our announcements.
func (s *Service) Announcement() discovery.Announcement {
	host, _ := os.Hostname()
	return discovery.Announcement{Name: s.cfg.Get().Name, Port: s.p2pPort, Host: limit(host, 64), OS: runtime.GOOS}
}

// SettingsUpdate is a partial update of user settings.
type SettingsUpdate struct {
	Name          *string `json:"name"`
	Notifications *bool   `json:"notifications"`
	NotifyPreview *bool   `json:"notifyPreview"`
	ReadReceipts  *bool   `json:"readReceipts"`
	Autostart     *bool   `json:"autostart"`

	PersistentNotify *bool   `json:"persistentNotify"`
	Sound            *string `json:"sound"`
	AutoUpdate       *bool   `json:"autoUpdate"`
	EmojiSuggest     *bool   `json:"emojiSuggest"`
}

// UpdateSettings applies a settings change.
func (s *Service) UpdateSettings(u SettingsUpdate) (Me, error) {
	var nameChanged bool
	if u.Name != nil {
		n := strings.TrimSpace(*u.Name)
		if n == "" || utf8.RuneCountInString(n) > 64 {
			return Me{}, ErrBadRequest
		}
		u.Name = &n
	}
	if u.Sound != nil && !sound.Valid(*u.Sound) {
		return Me{}, ErrBadRequest
	}
	err := s.cfg.Update(func(c *config.Settings) {
		if u.Name != nil && *u.Name != c.Name {
			c.Name = *u.Name
			nameChanged = true
		}
		if u.Notifications != nil {
			c.Notifications = *u.Notifications
		}
		if u.NotifyPreview != nil {
			c.NotifyPreview = *u.NotifyPreview
		}
		if u.ReadReceipts != nil {
			c.ReadReceipts = *u.ReadReceipts
		}
		if u.PersistentNotify != nil {
			c.PersistentNotify = *u.PersistentNotify
		}
		if u.Sound != nil {
			c.Sound = *u.Sound
		}
		if u.AutoUpdate != nil {
			c.AutoUpdate = *u.AutoUpdate
		}
		if u.EmojiSuggest != nil {
			c.EmojiSuggest = *u.EmojiSuggest
		}
	})
	if err != nil {
		return Me{}, err
	}
	if u.Autostart != nil && s.autostart != nil && *u.Autostart != s.autostart.Enabled() {
		if err := s.autostart.SetEnabled(*u.Autostart); err != nil {
			return Me{}, fmt.Errorf("start at sign-in: %w", err)
		}
	}
	if nameChanged {
		s.mu.Lock()
		f := s.announce
		s.mu.Unlock()
		f()
	}
	me := s.Me()
	s.Bus.Publish(Event{Type: "me", Data: me})
	return me, nil
}

// ---- views ----

// PeerView is a peer as shown in the UI.
type PeerView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Host     string `json:"host"`
	OS       string `json:"os"`
	Addr     string `json:"addr"`
	Online   bool   `json:"online"`
	LastSeen int64  `json:"lastSeen"`
}

func (s *Service) peerView(p store.Peer) PeerView {
	return PeerView{ID: p.ID, Name: p.Name, Host: p.Host, OS: p.OS, Addr: p.Addr, Online: s.IsOnline(p.ID), LastSeen: p.LastSeen}
}

// Peers returns all known peers.
func (s *Service) Peers() ([]PeerView, error) {
	ps, err := s.st.Peers()
	if err != nil {
		return nil, err
	}
	out := make([]PeerView, 0, len(ps))
	for _, p := range ps {
		if p.ID != s.id.ID && !p.Hidden {
			out = append(out, s.peerView(p))
		}
	}
	return out, nil
}

// MemberView is a group member as shown in the UI.
type MemberView struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
	Admin  bool   `json:"admin"`
	Me     bool   `json:"me"`
}

// GroupView is a group as shown in the UI.
type GroupView struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	Members   []MemberView `json:"members"`
	IsMember  bool         `json:"isMember"`
	IsAdmin   bool         `json:"isAdmin"`
	CreatedBy string       `json:"createdBy"`
	CreatedAt int64        `json:"createdAt"`
}

func (s *Service) groupView(g *store.Group) *GroupView {
	v := &GroupView{ID: g.ID, Name: g.Name, IsMember: g.HasMember(s.id.ID), IsAdmin: g.IsAdmin(s.id.ID) && g.HasMember(s.id.ID),
		CreatedBy: g.CreatedBy, CreatedAt: g.CreatedAt}
	for _, m := range g.Members {
		v.Members = append(v.Members, MemberView{ID: m, Name: s.nameOf(m, false), Online: m == s.id.ID || s.IsOnline(m), Admin: g.IsAdmin(m), Me: m == s.id.ID})
	}
	return v
}

// MessageView is a message as shown in the UI.
type MessageView struct {
	store.Message
	FromName  string         `json:"fromName"`
	Mine      bool           `json:"mine"`
	Status    string         `json:"status,omitempty"` // sent | delivered | read (own messages)
	Reply     *ReplyView     `json:"reply,omitempty"`
	Reactions []ReactionView `json:"reactions,omitempty"`
	// CanEdit: own text message nobody has seen yet, within EditWindow (the
	// UI re-checks the time, as the window can pass while it is displayed).
	CanEdit bool `json:"canEdit,omitempty"`
}

// ReplyView is the quoted message shown above a reply.
type ReplyView struct {
	ID       string `json:"id"`
	From     string `json:"from"`
	FromName string `json:"fromName"`
	Mine     bool   `json:"mine"`
	Preview  string `json:"preview"`
	Missing  bool   `json:"missing,omitempty"`
}

// ReactionView aggregates one emoji's reactions on a message.
type ReactionView struct {
	Emoji string   `json:"emoji"`
	Count int      `json:"count"`
	Mine  bool     `json:"mine"`
	Names []string `json:"names"`
}

func (s *Service) messageView(m store.Message) MessageView {
	return s.messageViews([]store.Message{m})[0]
}

// messageViews builds UI views, loading reactions for all messages at once.
func (s *Service) messageViews(ms []store.Message) []MessageView {
	ids := make([]string, 0, len(ms))
	for _, m := range ms {
		ids = append(ids, m.ID)
	}
	reactions, err := s.st.Reactions(ids)
	if err != nil {
		s.logf("store: %v", err)
	}
	out := make([]MessageView, 0, len(ms))
	for _, m := range ms {
		v := MessageView{Message: m, Mine: m.From == s.id.ID}
		if m.Kind != KindSystem {
			v.FromName = s.nameOf(m.From, false)
		}
		if v.Mine && m.Kind != KindSystem && !m.Deleted {
			v.Status = messageStatus(&m)
			v.CanEdit = s.editable(&m) == nil
		}
		if m.ReplyTo != "" && !m.Deleted {
			v.Reply = s.replyView(m.ReplyTo)
		}
		v.Reactions = s.reactionViews(reactions[m.ID])
		out = append(out, v)
	}
	return out
}

func messageStatus(m *store.Message) string {
	switch {
	case m.Pending > 0:
		return "sent"
	case m.Recipients > 0 && m.ReadCount >= m.Recipients:
		return "read"
	}
	return "delivered"
}

func (s *Service) replyView(id string) *ReplyView {
	q, err := s.st.Message(id)
	if err != nil || q == nil {
		return &ReplyView{ID: id, Missing: true, Preview: "Original message is not available"}
	}
	return &ReplyView{ID: id, From: q.From, FromName: s.nameOf(q.From, false), Mine: q.From == s.id.ID, Preview: Preview(q)}
}

func (s *Service) reactionViews(rs []store.Reaction) []ReactionView {
	var out []ReactionView
	idx := map[string]int{}
	for _, r := range rs {
		i, ok := idx[r.Emoji]
		if !ok {
			i = len(out)
			idx[r.Emoji] = i
			out = append(out, ReactionView{Emoji: r.Emoji})
		}
		out[i].Count++
		out[i].Names = append(out[i].Names, s.nameOf(r.User, true))
		if r.User == s.id.ID {
			out[i].Mine = true
		}
	}
	return out
}

// ConvView is a conversation in the chat list.
type ConvView struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"` // dm | group
	Title    string `json:"title"`
	Pinned   bool   `json:"pinned"`
	pinnedAt int64
	// CanDelete: the chat can be deleted (a person offline for InactiveDays,
	// or a group you are no longer in).
	CanDelete bool         `json:"canDelete"`
	Peer      *PeerView    `json:"peer,omitempty"`
	Group     *GroupView   `json:"group,omitempty"`
	Last      *MessageView `json:"last,omitempty"`
	Unread    int          `json:"unread"`
}

// Conversations returns every DM (one per known peer) and every group.
func (s *Service) Conversations() ([]ConvView, error) {
	peers, err := s.st.Peers()
	if err != nil {
		return nil, err
	}
	groups, err := s.st.Groups()
	if err != nil {
		return nil, err
	}
	stats, err := s.st.ConvStats()
	if err != nil {
		return nil, err
	}
	pins, err := s.st.Pins()
	if err != nil {
		return nil, err
	}
	var out []ConvView
	add := func(v ConvView) {
		v.pinnedAt = pins[v.ID]
		v.Pinned = v.pinnedAt > 0
		if st := stats[v.ID]; st != nil {
			v.Unread = st.Unread
			if st.Last != nil {
				mv := s.messageView(*st.Last)
				v.Last = &mv
			}
		}
		out = append(out, v)
	}
	now := time.Now()
	for _, p := range peers {
		if p.ID == s.id.ID || p.Hidden {
			continue
		}
		pv := s.peerView(p)
		add(ConvView{ID: DMConv(p.ID), Kind: "dm", Title: p.Name, Peer: &pv, CanDelete: inactive(pv, now)})
	}
	for i := range groups {
		g := &groups[i]
		gv := s.groupView(g)
		add(ConvView{ID: GroupConv(g.ID), Kind: "group", Title: g.Name, Group: gv, CanDelete: !gv.IsMember})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		// Pinned chats first, the most recently pinned on top.
		if a.pinnedAt != b.pinnedAt {
			return a.pinnedAt > b.pinnedAt
		}
		at, bt := int64(0), int64(0)
		if a.Last != nil {
			at = a.Last.TS
		}
		if b.Last != nil {
			bt = b.Last.TS
		}
		if at != bt {
			return at > bt
		}
		ao, bo := a.Peer != nil && a.Peer.Online, b.Peer != nil && b.Peer.Online
		if ao != bo {
			return ao
		}
		return strings.ToLower(a.Title) < strings.ToLower(b.Title)
	})
	return out, nil
}

// Conversation returns one conversation.
func (s *Service) Conversation(conv string) (*ConvView, error) {
	all, err := s.Conversations()
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].ID == conv {
			return &all[i], nil
		}
	}
	return nil, ErrUnknownConv
}

// Messages returns a page of messages for the UI.
func (s *Service) Messages(conv string, before int64, limit int) ([]MessageView, error) {
	ms, err := s.st.Messages(conv, before, limit)
	if err != nil {
		return nil, err
	}
	return s.messageViews(ms), nil
}

// InactiveDays is how long someone must have been offline before their
// conversation can be deleted.
const InactiveDays = 7

func inactive(p PeerView, now time.Time) bool {
	return !p.Online && (p.LastSeen == 0 || now.Sub(time.UnixMilli(p.LastSeen)) >= InactiveDays*24*time.Hour)
}

// DeleteConversation deletes a chat on this computer: the history of a
// person who has been offline for InactiveDays (they are hidden until they
// come back online, and pending deliveries to them are dropped), or a group
// you are no longer a member of.
func (s *Service) DeleteConversation(conv string) error {
	c, err := s.Conversation(conv)
	if err != nil {
		return err
	}
	if !c.CanDelete {
		if c.Kind == "dm" {
			return fmt.Errorf("%w: a chat can be deleted after the person has been offline for %d days", ErrBadRequest, InactiveDays)
		}
		return fmt.Errorf("%w: leave the group before deleting it", ErrBadRequest)
	}
	if c.Kind == "dm" {
		refs, err := s.st.DropOutbox(c.Peer.ID)
		if err != nil {
			return err
		}
		for _, ref := range refs { // group messages no longer wait for this peer
			if left, err := s.st.DecPending(ref); err == nil && left == 0 {
				if m, err := s.st.Message(ref); err == nil && m != nil {
					s.Bus.Publish(Event{Type: "status", Data: map[string]string{"id": ref, "status": messageStatus(m)}})
				}
			}
		}
		if err := s.st.HidePeer(c.Peer.ID); err != nil {
			return err
		}
	} else if err := s.st.DeleteGroup(c.Group.ID); err != nil {
		return err
	}
	if err := s.st.DeleteConversation(conv); err != nil {
		return err
	}
	s.logf("deleted conversation %s (%s)", c.Title, conv)
	s.Bus.Publish(Event{Type: "deleted", Data: map[string]string{"conv": conv}})
	s.publishUnread()
	return nil
}

// SetPinned pins a conversation to the top of the chat list (or unpins it).
// Pins are local to this computer.
func (s *Service) SetPinned(conv string, pinned bool) error {
	if _, err := s.Conversation(conv); err != nil {
		return err
	}
	var at int64
	if pinned {
		at = time.Now().UnixMilli()
	}
	if err := s.st.SetPinned(conv, at); err != nil {
		return err
	}
	s.Bus.Publish(Event{Type: "pins"})
	return nil
}

// MarkRead marks a conversation as read up to local time upTo (the newest
// message the user has actually seen; 0 = everything) and sends read
// receipts for those messages.
func (s *Service) MarkRead(conv string, upTo int64) error {
	s.resetBurst(conv) // the next message after reading alerts at once
	refs, err := s.st.MarkRead(conv, upTo)
	if err != nil {
		return err
	}
	if len(refs) > 0 {
		s.publishUnread()
		s.sendReadReceipts(refs)
	}
	return nil
}

func (s *Service) publishUnread() {
	total, err := s.st.UnreadTotal()
	if err != nil {
		return
	}
	s.Bus.Publish(Event{Type: "unread", Data: map[string]int{"total": total}})
	s.notif().SetUnread(total)
}

// nameOf returns a display name for a user ID. With you=true the local user
// is called "You".
func (s *Service) nameOf(id string, you bool) string {
	if id == s.id.ID {
		if you {
			return "You"
		}
		return s.cfg.Get().Name
	}
	if p, _ := s.st.Peer(id); p != nil && p.Name != "" {
		return p.Name
	}
	if len(id) >= 6 {
		return "User " + id[:6]
	}
	return "Unknown"
}

// ---- helpers ----

// Conversation ID helpers.
func DMConv(peer string) string  { return "dm:" + peer }
func GroupConv(id string) string { return "g:" + id }

func parseConv(conv string) (kind, id string, ok bool) {
	switch {
	case strings.HasPrefix(conv, "dm:"):
		kind, id = "dm", conv[3:]
	case strings.HasPrefix(conv, "g:"):
		kind, id = "group", conv[2:]
	default:
		return "", "", false
	}
	return kind, id, identity.ValidID(id)
}

func cleanName(n, id string) string {
	n = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, n))
	n = limit(n, 64)
	if n == "" {
		return "User " + id[:6]
	}
	return n
}

func limit(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max])
}
