package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// A database created by V-Chat 0.1 (schema v1, user_version 0) must be
// upgraded in place without losing messages.
func TestMigrateFromV1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vchat.db")
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO messages(id,conv,sender,ts,sent_at,kind,text,pending,read)
		VALUES('m1','dm:x','x',1,1,'text','hello',0,0)`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m, err := st.Message("m1")
	if err != nil || m == nil || m.Text != "hello" || m.ReplyTo != "" || m.Deleted {
		t.Fatalf("message after migration: %+v, %v", m, err)
	}
	var v int
	st.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != len(migrations) {
		t.Fatalf("user_version = %d", v)
	}
	// Re-opening an up-to-date database is a no-op.
	st.Close()
	if st, err = Open(path); err != nil {
		t.Fatal(err)
	}
}

func TestReactionsReceiptsEditDelete(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "vchat.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := &Message{ID: "m1", Conv: "g:1", From: "me", TS: 1, SentAt: 1, Kind: "text", Text: "hi", Recipients: 2, Pending: 2,
		File: &FileMeta{Hash: "h", Name: "a.txt", Size: 1, Mime: "text/plain"}}
	if _, err := st.InsertMessage(m); err != nil {
		t.Fatal(err)
	}

	if ch, _ := st.SetReaction("m1", "bob", "👍", 1); !ch {
		t.Error("new reaction not reported")
	}
	if ch, _ := st.SetReaction("m1", "bob", "👍", 2); ch {
		t.Error("same reaction reported as change")
	}
	st.SetReaction("m1", "carol", "❤️", 3)
	rs, _ := st.Reactions([]string{"m1", "other"})
	if len(rs["m1"]) != 2 {
		t.Fatalf("reactions = %+v", rs)
	}
	st.SetReaction("m1", "bob", "", 4)
	if rs, _ = st.Reactions([]string{"m1"}); len(rs["m1"]) != 1 || rs["m1"][0].User != "carol" {
		t.Fatalf("after removal = %+v", rs)
	}

	for i := 0; i < 2; i++ { // duplicate receipts count once
		st.AddReadReceipt("m1", "bob", 5)
	}
	if got, _ := st.Message("m1"); got.ReadCount != 1 {
		t.Fatalf("read count = %d", got.ReadCount)
	}

	if ok, _ := st.EditMessage("m1", "hi there", 10); !ok {
		t.Error("edit failed")
	}
	if ok, _ := st.EditMessage("m1", "older edit", 9); ok {
		t.Error("stale edit applied")
	}
	if ok, _ := st.DeleteMessage("m1"); !ok {
		t.Error("delete failed")
	}
	got, _ := st.Message("m1")
	if !got.Deleted || got.Text != "" || got.File != nil {
		t.Fatalf("after delete: %+v", got)
	}
	if rs, _ = st.Reactions([]string{"m1"}); len(rs["m1"]) != 0 {
		t.Error("reactions kept after delete")
	}
	if ok, _ := st.EditMessage("m1", "zombie", 20); ok {
		t.Error("edited a deleted message")
	}
}

func TestMarkReadUpToAndPins(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "vchat.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for i, id := range []string{"a", "b", "c"} {
		st.InsertMessage(&Message{ID: id, Conv: "dm:x", From: "x", TS: int64(10 * (i + 1)), Kind: "text", Text: id})
	}
	refs, err := st.MarkRead("dm:x", 20)
	if err != nil || len(refs) != 2 {
		t.Fatalf("read up to 20: %v, %v", refs, err)
	}
	if n, _ := st.UnreadTotal(); n != 1 {
		t.Fatalf("unread = %d", n)
	}
	if refs, _ = st.MarkRead("dm:x", 0); len(refs) != 1 || refs[0].ID != "c" {
		t.Fatalf("read all: %v", refs)
	}

	st.SetPinned("g:1", 100)
	st.SetPinned("dm:x", 200)
	st.SetPinned("g:1", 0)
	pins, _ := st.Pins()
	if len(pins) != 1 || pins["dm:x"] != 200 {
		t.Fatalf("pins = %v", pins)
	}
}
