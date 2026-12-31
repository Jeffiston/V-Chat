// Package store persists peers, groups, messages and the delivery outbox in SQLite.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver
)

// Peer is a known LAN user.
type Peer struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Key      string `json:"key"`
	Addr     string `json:"addr"`
	Port     int    `json:"port"`
	Host     string `json:"host"`
	OS       string `json:"os"`
	LastSeen int64  `json:"lastSeen"`
	Hidden   bool   `json:"-"` // conversation deleted; shown again when the peer returns
}

// Group is the replicated state of a group chat.
type Group struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Members   []string `json:"members"`
	Admins    []string `json:"admins"`
	Version   int64    `json:"version"`
	CreatedBy string   `json:"createdBy"`
	CreatedAt int64    `json:"createdAt"`
	UpdatedBy string   `json:"updatedBy"`
	UpdatedAt int64    `json:"updatedAt"`
}

// HasMember reports whether id is a member of the group.
func (g *Group) HasMember(id string) bool { return contains(g.Members, id) }

// IsAdmin reports whether id is an admin of the group.
func (g *Group) IsAdmin(id string) bool { return contains(g.Admins, id) }

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// FileMeta describes an attachment stored in the blob store.
type FileMeta struct {
	Hash string `json:"hash"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	Mime string `json:"mime"`
}

// Message is a chat message (or system notice) in a conversation.
type Message struct {
	ID         string    `json:"id"`
	Conv       string    `json:"conv"`
	From       string    `json:"from"`
	TS         int64     `json:"ts"`     // local ordering time, unix ms
	SentAt     int64     `json:"sentAt"` // sender's clock, unix ms
	Kind       string    `json:"kind"`   // text | file | system
	Text       string    `json:"text"`
	File       *FileMeta `json:"file,omitempty"`
	ReplyTo    string    `json:"replyTo,omitempty"`   // id of the quoted message
	EditedAt   int64     `json:"editedAt,omitempty"`  // sender's clock of the last edit
	Deleted    bool      `json:"deleted,omitempty"`   // deleted for everyone
	Forwarded  bool      `json:"forwarded,omitempty"` // forwarded from another chat
	Pending    int       `json:"-"`                   // outgoing: recipients not yet delivered
	Recipients int       `json:"-"`                   // outgoing: number of recipients
	ReadCount  int       `json:"-"`                   // outgoing: recipients who read it
	Read       bool      `json:"read"`
}

// Reaction is one user's emoji reaction to a message.
type Reaction struct {
	MsgID string `json:"-"`
	User  string `json:"user"`
	Emoji string `json:"emoji"`
	TS    int64  `json:"ts"`
}

// Receipt records that a peer read one of our messages.
type Receipt struct {
	Peer string `json:"peer"`
	TS   int64  `json:"ts"`
}

// MsgRef identifies a message and its sender.
type MsgRef struct {
	ID     string
	Sender string
}

// OutboxItem is one pending delivery of a payload to a peer.
type OutboxItem struct {
	Seq      int64
	Peer     string
	Ref      string // message id, or "" for group updates
	Payload  []byte
	Attempts int
}

// ConvStat summarizes a conversation for the chat list.
type ConvStat struct {
	Last   *Message
	Unread int
}

// Store is the SQLite-backed persistence layer.
type Store struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS peers(
	id TEXT PRIMARY KEY, name TEXT NOT NULL DEFAULT '', key TEXT NOT NULL DEFAULT '',
	addr TEXT NOT NULL DEFAULT '', port INTEGER NOT NULL DEFAULT 0,
	host TEXT NOT NULL DEFAULT '', os TEXT NOT NULL DEFAULT '', last_seen INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS groups(
	id TEXT PRIMARY KEY, data TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS messages(
	id TEXT PRIMARY KEY, conv TEXT NOT NULL, sender TEXT NOT NULL,
	ts INTEGER NOT NULL, sent_at INTEGER NOT NULL, kind TEXT NOT NULL, text TEXT NOT NULL DEFAULT '',
	file_hash TEXT NOT NULL DEFAULT '', file_name TEXT NOT NULL DEFAULT '',
	file_size INTEGER NOT NULL DEFAULT 0, file_mime TEXT NOT NULL DEFAULT '',
	pending INTEGER NOT NULL DEFAULT 0, read INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_messages_conv_ts ON messages(conv, ts);
CREATE INDEX IF NOT EXISTS idx_messages_unread ON messages(read) WHERE read = 0;
CREATE INDEX IF NOT EXISTS idx_messages_file ON messages(file_hash) WHERE file_hash <> '';
CREATE TABLE IF NOT EXISTS outbox(
	seq INTEGER PRIMARY KEY AUTOINCREMENT, peer TEXT NOT NULL, ref TEXT NOT NULL DEFAULT '',
	payload BLOB NOT NULL, attempts INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL, last_error TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_outbox_peer ON outbox(peer, seq);
`

// migrations upgrade the schema; migrations[i] moves user_version i -> i+1.
// Never edit an existing entry: databases in the field have already run it.
var migrations = []string{
	// v1 -> v2: replies, edits, deletes, read receipts, reactions.
	`ALTER TABLE messages ADD COLUMN reply_to TEXT NOT NULL DEFAULT '';
	ALTER TABLE messages ADD COLUMN edited_at INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE messages ADD COLUMN deleted INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE messages ADD COLUMN recipients INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE messages ADD COLUMN read_count INTEGER NOT NULL DEFAULT 0;
	CREATE TABLE IF NOT EXISTS reactions(
		msg_id TEXT NOT NULL, user TEXT NOT NULL, emoji TEXT NOT NULL, ts INTEGER NOT NULL,
		PRIMARY KEY(msg_id, user)
	);
	CREATE TABLE IF NOT EXISTS receipts(
		msg_id TEXT NOT NULL, peer TEXT NOT NULL, ts INTEGER NOT NULL,
		PRIMARY KEY(msg_id, peer)
	);`,
	// v2 -> v3: per-conversation preferences (pin to top).
	`CREATE TABLE IF NOT EXISTS conv_prefs(
		conv TEXT PRIMARY KEY, pinned_at INTEGER NOT NULL DEFAULT 0
	);`,
	// v3 -> v4: hide peers whose conversation was deleted.
	`ALTER TABLE peers ADD COLUMN hidden INTEGER NOT NULL DEFAULT 0;`,
	// v4 -> v5: forwarded messages.
	`ALTER TABLE messages ADD COLUMN forwarded INTEGER NOT NULL DEFAULT 0;`,
}

func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	for ; version < len(migrations); version++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[version]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", version+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, version+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Open opens (or creates) the database at path.
func Open(path string) (*Store, error) {
	q := url.Values{}
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "synchronous(NORMAL)")
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite: serialize writers, avoid SQLITE_BUSY
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade database: %w", err)
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// ---- peers ----

// UpsertPeer inserts or updates a peer.
func (s *Store) UpsertPeer(p Peer) error {
	_, err := s.db.Exec(`INSERT INTO peers(id,name,key,addr,port,host,os,last_seen,hidden) VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, key=excluded.key, addr=excluded.addr,
		port=excluded.port, host=excluded.host, os=excluded.os, last_seen=excluded.last_seen, hidden=excluded.hidden`,
		p.ID, p.Name, p.Key, p.Addr, p.Port, p.Host, p.OS, p.LastSeen, boolInt(p.Hidden))
	return err
}

// Peer returns the peer with id, or nil if unknown.
func (s *Store) Peer(id string) (*Peer, error) {
	var p Peer
	err := s.db.QueryRow(`SELECT id,name,key,addr,port,host,os,last_seen,hidden FROM peers WHERE id=?`, id).
		Scan(&p.ID, &p.Name, &p.Key, &p.Addr, &p.Port, &p.Host, &p.OS, &p.LastSeen, &p.Hidden)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// Peers returns all known peers.
func (s *Store) Peers() ([]Peer, error) {
	rows, err := s.db.Query(`SELECT id,name,key,addr,port,host,os,last_seen,hidden FROM peers ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Peer
	for rows.Next() {
		var p Peer
		if err := rows.Scan(&p.ID, &p.Name, &p.Key, &p.Addr, &p.Port, &p.Host, &p.OS, &p.LastSeen, &p.Hidden); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// HidePeer hides a peer whose conversation was deleted.
func (s *Store) HidePeer(id string) error {
	_, err := s.db.Exec(`UPDATE peers SET hidden=1 WHERE id=?`, id)
	return err
}

// ---- groups ----

// PutGroup stores the group state.
func (s *Store) PutGroup(g Group) error {
	data, err := json.Marshal(g)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO groups(id,data) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET data=excluded.data`, g.ID, string(data))
	return err
}

// Group returns the group with id, or nil if unknown.
func (s *Store) Group(id string) (*Group, error) {
	var data string
	err := s.db.QueryRow(`SELECT data FROM groups WHERE id=?`, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var g Group
	if err := json.Unmarshal([]byte(data), &g); err != nil {
		return nil, err
	}
	return &g, nil
}

// DeleteGroup removes a group's state.
func (s *Store) DeleteGroup(id string) error {
	_, err := s.db.Exec(`DELETE FROM groups WHERE id=?`, id)
	return err
}

// Groups returns all known groups.
func (s *Store) Groups() ([]Group, error) {
	rows, err := s.db.Query(`SELECT data FROM groups`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Group
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var g Group
		if err := json.Unmarshal([]byte(data), &g); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// ---- messages ----

const msgCols = `id,conv,sender,ts,sent_at,kind,text,file_hash,file_name,file_size,file_mime,pending,read,` +
	`reply_to,edited_at,deleted,recipients,read_count,forwarded`

type scanner interface{ Scan(...any) error }

func scanMessage(r scanner) (*Message, error) {
	var m Message
	var fh, fn, fm string
	var fs int64
	var read, deleted, forwarded int
	if err := r.Scan(&m.ID, &m.Conv, &m.From, &m.TS, &m.SentAt, &m.Kind, &m.Text, &fh, &fn, &fs, &fm, &m.Pending, &read,
		&m.ReplyTo, &m.EditedAt, &deleted, &m.Recipients, &m.ReadCount, &forwarded); err != nil {
		return nil, err
	}
	m.Deleted = deleted != 0
	m.Forwarded = forwarded != 0
	if fh != "" {
		m.File = &FileMeta{Hash: fh, Name: fn, Size: fs, Mime: fm}
	}
	m.Read = read != 0
	return &m, nil
}

// InsertMessage stores m. It returns false (and no error) if a message with
// the same ID already exists.
func (s *Store) InsertMessage(m *Message) (bool, error) {
	var fh, fn, fm string
	var fs int64
	if m.File != nil {
		fh, fn, fs, fm = m.File.Hash, m.File.Name, m.File.Size, m.File.Mime
	}
	read := 0
	if m.Read {
		read = 1
	}
	deleted := 0
	if m.Deleted {
		deleted = 1
	}
	forwarded := 0
	if m.Forwarded {
		forwarded = 1
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO messages(`+msgCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.ID, m.Conv, m.From, m.TS, m.SentAt, m.Kind, m.Text, fh, fn, fs, fm, m.Pending, read,
		m.ReplyTo, m.EditedAt, deleted, m.Recipients, m.ReadCount, forwarded)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// Message returns the message with id, or nil.
func (s *Store) Message(id string) (*Message, error) {
	m, err := scanMessage(s.db.QueryRow(`SELECT `+msgCols+` FROM messages WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return m, err
}

// Messages returns up to limit messages of conv older than before (unix ms;
// 0 = newest), in chronological order.
func (s *Store) Messages(conv string, before int64, limit int) ([]Message, error) {
	if before <= 0 {
		before = 1<<62 - 1
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT `+msgCols+` FROM messages WHERE conv=? AND ts<? ORDER BY ts DESC, id DESC LIMIT ?`, conv, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

// DecPending marks one more recipient of message id as delivered and returns
// the remaining count.
func (s *Store) DecPending(id string) (int, error) {
	if _, err := s.db.Exec(`UPDATE messages SET pending = pending - 1 WHERE id=? AND pending > 0`, id); err != nil {
		return 0, err
	}
	var n int
	err := s.db.QueryRow(`SELECT pending FROM messages WHERE id=?`, id).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return n, err
}

// MarkRead marks the messages of conv up to (and including) local time upTo
// as read (upTo <= 0: all of them) and returns the messages that were unread,
// so read receipts can be sent to their senders.
func (s *Store) MarkRead(conv string, upTo int64) ([]MsgRef, error) {
	if upTo <= 0 {
		upTo = 1<<62 - 1
	}
	rows, err := s.db.Query(`SELECT id, sender FROM messages WHERE conv=? AND read=0 AND ts<=?`, conv, upTo)
	if err != nil {
		return nil, err
	}
	var out []MsgRef
	for rows.Next() {
		var r MsgRef
		if err := rows.Scan(&r.ID, &r.Sender); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, r)
	}
	rows.Close()
	if len(out) == 0 {
		return nil, rows.Err()
	}
	_, err = s.db.Exec(`UPDATE messages SET read=1 WHERE conv=? AND read=0 AND ts<=?`, conv, upTo)
	return out, err
}

// DeleteConversation removes a conversation's messages (with their
// reactions and receipts) and its preferences. Attachment files stay in the
// blob store.
func (s *Store) DeleteConversation(conv string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM reactions WHERE msg_id IN (SELECT id FROM messages WHERE conv=?)`,
		`DELETE FROM receipts WHERE msg_id IN (SELECT id FROM messages WHERE conv=?)`,
		`DELETE FROM messages WHERE conv=?`,
		`DELETE FROM conv_prefs WHERE conv=?`,
	} {
		if _, err := tx.Exec(q, conv); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// SetPinned pins a conversation to the top of the list (at > 0, the pin
// time) or unpins it (at = 0).
func (s *Store) SetPinned(conv string, at int64) error {
	_, err := s.db.Exec(`INSERT INTO conv_prefs(conv, pinned_at) VALUES(?,?)
		ON CONFLICT(conv) DO UPDATE SET pinned_at=excluded.pinned_at`, conv, at)
	return err
}

// Pins returns the pin time of every pinned conversation.
func (s *Store) Pins() (map[string]int64, error) {
	rows, err := s.db.Query(`SELECT conv, pinned_at FROM conv_prefs WHERE pinned_at > 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var c string
		var at int64
		if err := rows.Scan(&c, &at); err != nil {
			return nil, err
		}
		out[c] = at
	}
	return out, rows.Err()
}

// EditMessage replaces the text of a message if editedAt is newer than the
// last edit. It reports whether the message changed.
func (s *Store) EditMessage(id, text string, editedAt int64) (bool, error) {
	res, err := s.db.Exec(`UPDATE messages SET text=?, edited_at=? WHERE id=? AND deleted=0 AND edited_at<?`, text, editedAt, id, editedAt)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// DeleteMessage blanks a message (text, attachment, reactions) and marks it
// deleted. It reports whether the message changed.
func (s *Store) DeleteMessage(id string) (bool, error) {
	res, err := s.db.Exec(`UPDATE messages SET deleted=1, text='', file_hash='', file_name='', file_size=0, file_mime=''
		WHERE id=? AND deleted=0`, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 1 {
		_, err = s.db.Exec(`DELETE FROM reactions WHERE msg_id=?`, id)
	}
	return n == 1, err
}

// ---- reactions ----

// SetReaction sets (or, with an empty emoji, removes) user's reaction to a
// message. It reports whether anything changed.
func (s *Store) SetReaction(msgID, user, emoji string, ts int64) (bool, error) {
	var res sql.Result
	var err error
	if emoji == "" {
		res, err = s.db.Exec(`DELETE FROM reactions WHERE msg_id=? AND user=?`, msgID, user)
	} else {
		res, err = s.db.Exec(`INSERT INTO reactions(msg_id,user,emoji,ts) VALUES(?,?,?,?)
			ON CONFLICT(msg_id,user) DO UPDATE SET emoji=excluded.emoji, ts=excluded.ts WHERE emoji<>excluded.emoji`,
			msgID, user, emoji, ts)
	}
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// Reactions returns the reactions of the given messages, keyed by message id.
func (s *Store) Reactions(ids []string) (map[string][]Reaction, error) {
	out := map[string][]Reaction{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.Query(`SELECT msg_id,user,emoji,ts FROM reactions WHERE msg_id IN (?`+
		strings.Repeat(",?", len(ids)-1)+`) ORDER BY ts`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r Reaction
		if err := rows.Scan(&r.MsgID, &r.User, &r.Emoji, &r.TS); err != nil {
			return nil, err
		}
		out[r.MsgID] = append(out[r.MsgID], r)
	}
	return out, rows.Err()
}

// ---- read receipts ----

// AddReadReceipt records that peer has read one of our messages. It reports
// whether this receipt is new.
func (s *Store) AddReadReceipt(msgID, peer string, ts int64) (bool, error) {
	res, err := s.db.Exec(`INSERT OR IGNORE INTO receipts(msg_id,peer,ts) VALUES(?,?,?)`, msgID, peer, ts)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	_, err = s.db.Exec(`UPDATE messages SET read_count = read_count + 1 WHERE id=?`, msgID)
	return true, err
}

// ReadBy returns who has read a message, oldest first.
func (s *Store) ReadBy(msgID string) ([]Receipt, error) {
	rows, err := s.db.Query(`SELECT peer, ts FROM receipts WHERE msg_id=? ORDER BY ts`, msgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Receipt
	for rows.Next() {
		var r Receipt
		if err := rows.Scan(&r.Peer, &r.TS); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ConvStats returns the last message and unread count per conversation.
func (s *Store) ConvStats() (map[string]*ConvStat, error) {
	out := map[string]*ConvStat{}
	rows, err := s.db.Query(`SELECT ` + prefixCols("m") + ` FROM messages m
		JOIN (SELECT conv, MAX(ts) mts FROM messages GROUP BY conv) x ON m.conv = x.conv AND m.ts = x.mts`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		if out[m.Conv] == nil {
			out[m.Conv] = &ConvStat{Last: m}
		}
	}
	rows.Close()
	rows, err = s.db.Query(`SELECT conv, COUNT(*) FROM messages WHERE read=0 GROUP BY conv`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var conv string
		var n int
		if err := rows.Scan(&conv, &n); err != nil {
			return nil, err
		}
		if out[conv] == nil {
			out[conv] = &ConvStat{}
		}
		out[conv].Unread = n
	}
	return out, rows.Err()
}

func prefixCols(p string) string {
	cols := strings.Split(msgCols, ",")
	for i, c := range cols {
		cols[i] = p + "." + c
	}
	return strings.Join(cols, ",")
}

// UnreadTotal returns the number of unread messages across all conversations.
func (s *Store) UnreadTotal() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE read=0`).Scan(&n)
	return n, err
}

// FileByHash returns metadata of a stored attachment by content hash.
func (s *Store) FileByHash(hash string) (*FileMeta, error) {
	var f FileMeta
	err := s.db.QueryRow(`SELECT file_hash,file_name,file_size,file_mime FROM messages WHERE file_hash=? LIMIT 1`, hash).
		Scan(&f.Hash, &f.Name, &f.Size, &f.Mime)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &f, nil
}

// ---- outbox ----

// Enqueue adds a payload to the delivery queue of peer.
func (s *Store) Enqueue(peer, ref string, payload []byte) error {
	_, err := s.db.Exec(`INSERT INTO outbox(peer,ref,payload,created_at) VALUES(?,?,?,?)`, peer, ref, payload, time.Now().UnixMilli())
	return err
}

// NextOutbox returns the oldest pending item for peer, or nil.
func (s *Store) NextOutbox(peer string) (*OutboxItem, error) {
	var it OutboxItem
	err := s.db.QueryRow(`SELECT seq,peer,ref,payload,attempts FROM outbox WHERE peer=? ORDER BY seq LIMIT 1`, peer).
		Scan(&it.Seq, &it.Peer, &it.Ref, &it.Payload, &it.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &it, nil
}

// DeleteOutbox removes a delivered item.
func (s *Store) DeleteOutbox(seq int64) error {
	_, err := s.db.Exec(`DELETE FROM outbox WHERE seq=?`, seq)
	return err
}

// OutboxFailed records a failed delivery attempt.
func (s *Store) OutboxFailed(seq int64, msg string) error {
	_, err := s.db.Exec(`UPDATE outbox SET attempts=attempts+1, last_error=? WHERE seq=?`, msg, seq)
	return err
}

// DropOutbox discards every pending delivery to peer and returns the ids of
// the messages that were waiting for it.
func (s *Store) DropOutbox(peer string) ([]string, error) {
	rows, err := s.db.Query(`SELECT ref FROM outbox WHERE peer=? AND ref<>''`, peer)
	if err != nil {
		return nil, err
	}
	var refs []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			rows.Close()
			return nil, err
		}
		refs = append(refs, r)
	}
	rows.Close()
	_, err = s.db.Exec(`DELETE FROM outbox WHERE peer=?`, peer)
	return refs, err
}

// OutboxPeers returns the peers that have pending deliveries.
func (s *Store) OutboxPeers() ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT peer FROM outbox`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
