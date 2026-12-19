package flowdb

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func openBusTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := OpenDB(filepath.Join(t.TempDir(), "flow.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestBusMessageLifecycle(t *testing.T) {
	db := openBusTestDB(t)

	m := &BusMessage{
		ID: "aaaa0001", CreatedAt: NowISO(), Kind: "message",
		FromAssignee: "user", FromTaskSlug: "task-a", SenderSessionID: "sid-1",
		ToAssignee: "user", Body: "need approval", Urgent: true,
	}
	if err := InsertBusMessage(db, m); err != nil {
		t.Fatalf("insert: %v", err)
	}

	pending, err := PendingForHuman(db, "user")
	if err != nil || len(pending) != 1 {
		t.Fatalf("PendingForHuman = %v, %v; want 1 row", pending, err)
	}
	if !pending[0].Urgent || pending[0].FromTaskSlug != "task-a" {
		t.Errorf("row roundtrip mismatch: %+v", pending[0])
	}

	acked, err := AckHumanMessagesFromSession(db, "sid-1", "user", Consumer{By: "prompt"})
	if err != nil || len(acked) != 1 {
		t.Fatalf("AckHumanMessagesFromSession = %v, %v; want 1", acked, err)
	}
	if pending, _ = PendingForHuman(db, "user"); len(pending) != 0 {
		t.Errorf("acked message still pending")
	}
	s, err := GetBusStats(db, "user")
	if err != nil || s.Acked != 1 || s.Pending != 0 {
		t.Errorf("stats = %+v, %v; want acked=1 pending=0", s, err)
	}
}

func TestBusTaskInboxDeliver(t *testing.T) {
	db := openBusTestDB(t)
	if err := InsertBusMessage(db, &BusMessage{
		ID: "bbbb0001", CreatedAt: NowISO(), Kind: "broadcast",
		FromAssignee: "user", FromTaskSlug: "task-a",
		ToAssignee: "user", ToTaskSlug: "task-b", Body: "fyi done",
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	rows, err := PendingForTask(db, "task-b")
	if err != nil || len(rows) != 1 {
		t.Fatalf("PendingForTask = %v, %v; want 1", rows, err)
	}
	claimed, err := ClaimDelivered(db, "bbbb0001", Consumer{})
	if err != nil || !claimed {
		t.Fatalf("claim deliver = %v, %v", claimed, err)
	}
	// A second claim must lose: exactly-once consumption.
	if claimed, _ := ClaimDelivered(db, "bbbb0001", Consumer{}); claimed {
		t.Errorf("double claim succeeded")
	}
	if rows, _ = PendingForTask(db, "task-b"); len(rows) != 0 {
		t.Errorf("delivered row still pending")
	}
}

func TestBusWatches(t *testing.T) {
	db := openBusTestDB(t)
	for _, w := range [][2]string{
		{"user/task-b", "task-a"},
		{"user", "proj-x"},
		{"user/task-c", "someone-else"},
	} {
		if err := AddWatch(db, w[0], w[1]); err != nil {
			t.Fatalf("AddWatch(%v): %v", w, err)
		}
	}
	if err := AddWatch(db, "user/task-b", "task-a"); err != nil { // dup: no-op
		t.Fatalf("dup AddWatch: %v", err)
	}
	got, err := WatchersOf(db, []string{"task-a", "proj-x", "user"})
	if err != nil || len(got) != 2 {
		t.Fatalf("WatchersOf = %v, %v; want 2 watchers", got, err)
	}
	ws, _ := ListWatches(db, "user/task-b")
	if len(ws) != 1 || ws[0] != "task-a" {
		t.Errorf("ListWatches = %v", ws)
	}
	removed, err := RemoveWatch(db, "user/task-b", "task-a")
	if err != nil || !removed {
		t.Errorf("RemoveWatch = %v, %v", removed, err)
	}
}

func TestCleanupTaskBus(t *testing.T) {
	db := openBusTestDB(t)
	// Rows the cleanup must remove:
	_ = InsertBusMessage(db, &BusMessage{ID: "to000001", CreatedAt: NowISO(), Kind: "message",
		FromAssignee: "user", ToAssignee: "user", ToTaskSlug: "task-x", Body: "undeliverable"})
	_ = AddWatch(db, "user/task-x", "other-task")
	_ = AddWatch(db, "user", "task-x")
	_ = RecordNudge(db, "task-x")
	// Rows the cleanup must keep:
	_ = InsertBusMessage(db, &BusMessage{ID: "fr000001", CreatedAt: NowISO(), Kind: "message",
		FromAssignee: "user", FromTaskSlug: "task-x", ToAssignee: "user", Body: "still asks the human"})
	_ = AddWatch(db, "user/task-y", "unrelated")

	if err := CleanupTaskBus(db, "task-x"); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if rows, _ := PendingForTask(db, "task-x"); len(rows) != 0 {
		t.Errorf("undeliverable inbox rows survived")
	}
	if ws, _ := ListWatches(db, "user/task-x"); len(ws) != 0 {
		t.Errorf("watches BY closed task survived: %v", ws)
	}
	if got, _ := WatchersOf(db, []string{"task-x"}); len(got) != 0 {
		t.Errorf("watches ON closed task survived: %v", got)
	}
	if nudged, _, _ := GetNudgeState(db, "task-x"); nudged != "" {
		t.Errorf("nudge stamp survived")
	}
	// Pending question to the human must survive close-out.
	if rows, _ := PendingForHuman(db, "user"); len(rows) != 1 || rows[0].ID != "fr000001" {
		t.Errorf("human-directed pending message did not survive: %v", rows)
	}
	if ws, _ := ListWatches(db, "user/task-y"); len(ws) != 1 {
		t.Errorf("unrelated watch was deleted")
	}
}

func TestBusSweepRollsConsumedByCount(t *testing.T) {
	db := openBusTestDB(t)
	// 5 consumed rows + 1 pending; a keep-window larger than 5 keeps all.
	for i := 0; i < 5; i++ {
		id := NowISO() + string(rune('a'+i))
		_ = InsertBusMessage(db, &BusMessage{
			ID: id, CreatedAt: NowISO(), Kind: "message",
			FromAssignee: "user", ToAssignee: "user", Body: "old"})
		if _, err := db.Exec(`UPDATE bus_messages SET status='acked' WHERE id=?`, id); err != nil {
			t.Fatal(err)
		}
	}
	_ = InsertBusMessage(db, &BusMessage{
		ID: "pend0001", CreatedAt: NowISO(), Kind: "message",
		FromAssignee: "user", ToAssignee: "user", Body: "pending forever"})
	// A pending BROADCAST is rollable (FYI, not a debt) — unlike the
	// pending directed message above.
	_ = InsertBusMessage(db, &BusMessage{
		ID: "bcst0001", CreatedAt: NowISO(), Kind: "broadcast",
		FromAssignee: "user", ToAssignee: "user", Body: "unread fyi"})

	if err := SweepBus(db, time.Now()); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	var rollable, immortal int
	_ = db.QueryRow(`SELECT COUNT(*) FROM bus_messages WHERE status != 'pending' OR kind='broadcast'`).Scan(&rollable)
	_ = db.QueryRow(`SELECT COUNT(*) FROM bus_messages WHERE status='pending' AND kind='message'`).Scan(&immortal)
	if rollable != 6 || immortal != 1 {
		t.Errorf("within window: rollable=%d immortal=%d", rollable, immortal)
	}

	// Shrink the window via the same rolling delete to prove only the
	// newest N rollable rows survive and the pending directed message
	// never expires.
	if _, err := db.Exec(`DELETE FROM bus_messages WHERE (status != 'pending' OR kind='broadcast')
        AND id NOT IN (SELECT id FROM bus_messages WHERE (status != 'pending' OR kind='broadcast')
                       ORDER BY created_at DESC LIMIT 2)`); err != nil {
		t.Fatal(err)
	}
	_ = db.QueryRow(`SELECT COUNT(*) FROM bus_messages WHERE status != 'pending' OR kind='broadcast'`).Scan(&rollable)
	_ = db.QueryRow(`SELECT COUNT(*) FROM bus_messages WHERE status='pending' AND kind='message'`).Scan(&immortal)
	if rollable != 2 || immortal != 1 {
		t.Errorf("after roll: rollable=%d immortal=%d — pending messages must never expire", rollable, immortal)
	}
}

func TestReplyToRoundtripAndValidation(t *testing.T) {
	db := openBusTestDB(t)
	parent := &BusMessage{ID: "par00001", CreatedAt: NowISO(), Kind: "message",
		FromAssignee: "user", FromTaskSlug: "task-a", ToAssignee: "user", Body: "which region?"}
	if err := InsertBusMessage(db, parent); err != nil {
		t.Fatal(err)
	}
	child := &BusMessage{ID: "chi00001", CreatedAt: NowISO(), Kind: "message",
		FromAssignee: "user", ToAssignee: "user", ToTaskSlug: "task-a",
		Body: "us-east-1", ReplyTo: "par00001"}
	if err := InsertBusMessage(db, child); err != nil {
		t.Fatal(err)
	}
	got, err := GetBusMessageByID(db, "chi00001")
	if err != nil || got == nil || got.ReplyTo != "par00001" {
		t.Fatalf("reply_to did not roundtrip: %+v, %v", got, err)
	}
	if miss, _ := GetBusMessageByID(db, "nope"); miss != nil {
		t.Errorf("GetBusMessageByID returned a row for a missing id")
	}
}

func TestReadMessageByID(t *testing.T) {
	db := openBusTestDB(t)
	// Human-directed unread → read/acked, wait recorded.
	_ = InsertBusMessage(db, &BusMessage{ID: "hum00001", CreatedAt: NowISO(), Kind: "message",
		FromAssignee: "user", FromTaskSlug: "task-a", ToAssignee: "user", Body: "approve?"})
	m, newly, err := ReadMessageByID(db, "hum00001", Consumer{By: "read"})
	if err != nil || m == nil || !newly || m.Status != "acked" {
		t.Fatalf("read unread human msg: %+v newly=%v err=%v", m, newly, err)
	}
	// Reading again is a display-only no-op.
	if _, newly2, _ := ReadMessageByID(db, "hum00001", Consumer{By: "read"}); newly2 {
		t.Errorf("second read of an acked message reported newly-read")
	}
	if s, _ := GetBusStats(db, "user"); s.Acked != 1 {
		t.Errorf("read did not ack the human message: %+v", s)
	}

	// A delivered-but-unanswered human message (as a --keep-unread reader
	// leaves it) is still readable → acked.
	_ = InsertBusMessage(db, &BusMessage{ID: "hum00002", CreatedAt: NowISO(), Kind: "message",
		FromAssignee: "user", ToAssignee: "user", Body: "forwarded then answered"})
	if ok, _ := ClaimDelivered(db, "hum00002", Consumer{}); !ok {
		t.Fatal("claim delivered")
	}
	m, newly, err = ReadMessageByID(db, "hum00002", Consumer{By: "read"})
	if err != nil || !newly || m.Status != "acked" {
		t.Fatalf("read delivered human msg: %+v newly=%v err=%v", m, newly, err)
	}

	// Task-directed unread → delivered (not acked).
	_ = InsertBusMessage(db, &BusMessage{ID: "tsk00001", CreatedAt: NowISO(), Kind: "message",
		FromAssignee: "user", FromTaskSlug: "task-a", ToAssignee: "user", ToTaskSlug: "task-b",
		Body: "re-read state"})
	m, newly, err = ReadMessageByID(db, "tsk00001", Consumer{By: "read"})
	if err != nil || !newly || m.Status != "delivered" {
		t.Fatalf("read task msg: %+v newly=%v err=%v", m, newly, err)
	}
	if miss, _, _ := ReadMessageByID(db, "ghost", Consumer{By: "read"}); miss != nil {
		t.Errorf("ReadMessageByID returned a row for a missing id")
	}
}

func TestAllForHumanIncludesReadAndUnread(t *testing.T) {
	db := openBusTestDB(t)
	_ = InsertBusMessage(db, &BusMessage{ID: "all00001", CreatedAt: NowISO(), Kind: "message",
		FromAssignee: "user", ToAssignee: "user", Body: "unread one"})
	_ = InsertBusMessage(db, &BusMessage{ID: "all00002", CreatedAt: NowISO(), Kind: "message",
		FromAssignee: "user", ToAssignee: "user", Body: "will be read"})
	if _, err := ClaimAcked(db, &BusMessage{ID: "all00002", CreatedAt: NowISO()}, Consumer{By: "read"}); err != nil {
		t.Fatal(err)
	}
	pending, _ := PendingForHuman(db, "user")
	if len(pending) != 1 {
		t.Fatalf("PendingForHuman should show only unread: %v", pending)
	}
	all, err := AllForHuman(db, "user")
	if err != nil || len(all) != 2 {
		t.Fatalf("AllForHuman should show read+unread: %v, %v", all, err)
	}
}

func TestDeliveredHumanMessageIsImmortal(t *testing.T) {
	db := openBusTestDB(t)
	// A human-directed message a reader left delivered-but-unacked is an
	// unanswered question — it must survive the rolling sweep like pending.
	_ = InsertBusMessage(db, &BusMessage{ID: "imm00001", CreatedAt: NowISO(), Kind: "message",
		FromAssignee: "user", ToAssignee: "user", Body: "forwarded, awaiting answer"})
	if ok, _ := ClaimDelivered(db, "imm00001", Consumer{}); !ok {
		t.Fatal("claim delivered")
	}
	// Pile on rollable rows and shrink the window hard.
	for i := 0; i < 5; i++ {
		id := NowISO() + string(rune('a'+i))
		_ = InsertBusMessage(db, &BusMessage{ID: id, CreatedAt: NowISO(), Kind: "broadcast",
			FromAssignee: "user", ToAssignee: "user", Body: "fyi"})
	}
	if _, err := db.Exec(`DELETE FROM bus_messages WHERE ` + busRollable + `
        AND id NOT IN (SELECT id FROM bus_messages WHERE ` + busRollable + `
                       ORDER BY created_at DESC, rowid DESC LIMIT 1)`); err != nil {
		t.Fatal(err)
	}
	if m, _ := GetBusMessageByID(db, "imm00001"); m == nil {
		t.Errorf("delivered-but-unacked human message was rolled away — must be immortal")
	}
}

func TestAckScopedToRepliersOwnQueue(t *testing.T) {
	db := openBusTestDB(t)
	_ = InsertBusMessage(db, &BusMessage{
		ID: "cccc0001", CreatedAt: NowISO(), Kind: "message",
		FromAssignee: "user", SenderSessionID: "sid-x",
		ToAssignee: "shashwat", Body: "queued for someone else"})
	acked, err := AckHumanMessagesFromSession(db, "sid-x", "user", Consumer{By: "prompt"})
	if err != nil || len(acked) != 0 {
		t.Fatalf("self reply acked another assignee's message: %v, %v", acked, err)
	}
	if rows, _ := PendingForHuman(db, "shashwat"); len(rows) != 1 {
		t.Errorf("shashwat's message was consumed by self's reply")
	}
}

func TestDeleteBusMessage(t *testing.T) {
	db := openBusTestDB(t)
	_ = InsertBusMessage(db, &BusMessage{ID: "del00001", CreatedAt: NowISO(), Kind: "message",
		FromAssignee: "user", ToAssignee: "user", ToTaskSlug: "t", Body: "gone"})
	_ = InsertBusMessage(db, &BusMessage{ID: "kep00001", CreatedAt: NowISO(), Kind: "message",
		FromAssignee: "user", ToAssignee: "user", ToTaskSlug: "t", Body: "kept"})
	if err := DeleteBusMessage(db, "del00001"); err != nil {
		t.Fatal(err)
	}
	if m, _ := GetBusMessageByID(db, "del00001"); m != nil {
		t.Errorf("row survived delete")
	}
	if m, _ := GetBusMessageByID(db, "kep00001"); m == nil {
		t.Errorf("unrelated row deleted")
	}
}

func TestSweepBusKeepsNewestWakeAttempts(t *testing.T) {
	db := openBusTestDB(t)
	now := time.Now().UTC()
	for i := 0; i < busKeepRolled+1; i++ {
		if err := RecordWakeAttempt(db, WakeAttempt{At: now, Reason: fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := RecordWakeAttempt(db, WakeAttempt{At: now.Add(-time.Second), Reason: "older timestamp"}); err != nil {
		t.Fatal(err)
	}

	if err := SweepBus(db, now); err != nil {
		t.Fatal(err)
	}
	attempts, err := ListWakeAttempts(db, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(attempts) != busKeepRolled {
		t.Fatalf("retained %d attempts, want %d", len(attempts), busKeepRolled)
	}
	for i, attempt := range attempts {
		if want := fmt.Sprint(i + 1); attempt.Reason != want {
			t.Fatalf("attempt %d has reason %q, want %q", i, attempt.Reason, want)
		}
	}
}
