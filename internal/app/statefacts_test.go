package app

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"flow/internal/flowdb"
)

// perTaskFacts is the rule stated one task and one query at a time.
func perTaskFacts(t *testing.T, db *sql.DB, slug string) stateFacts {
	t.Helper()
	var f stateFacts
	msgs, err := flowdb.PendingForTask(db, slug)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if m.Kind == "broadcast" || m.FYI {
			f.mailFYI++
			continue
		}
		f.mailUnread++
		if f.mailOldest == "" || m.CreatedAt < f.mailOldest {
			f.mailOldest = m.CreatedAt
		}
	}
	err = db.QueryRow(`SELECT created_at, body FROM bus_messages
		WHERE from_task_slug=? AND to_task_slug IS NULL AND kind='message' AND fyi=0 AND status='pending'
		ORDER BY created_at DESC, rowid LIMIT 1`, slug).Scan(&f.askAt, &f.askBody)
	if err != nil && err != sql.ErrNoRows {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM tasks WHERE parent_slug=? AND status='in-progress' AND archived_at IS NULL`,
		slug).Scan(&f.children); err != nil {
		t.Fatal(err)
	}
	f.noAutoWake = suppressesAutoWake(db, slug)
	return f
}

func TestLoadStateFactsMatchesPerTaskRule(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	slugs := []string{"busy", "asker", "parent", "quiet-only", "kid-1", "kid-2", "kid-done", "kid-archived"}
	for i, s := range slugs {
		mkBusTask(t, db, s, fmt.Sprintf("00000000-0000-4000-8000-%012d", i))
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE tasks SET parent_slug='parent' WHERE slug LIKE 'kid-%'`)
	exec(`UPDATE tasks SET status='done' WHERE slug='kid-done'`)
	exec(`UPDATE tasks SET archived_at=created_at WHERE slug='kid-archived'`)
	if err := flowdb.AddTaskTag(db, "busy", noAutoWakeTag); err != nil {
		t.Fatal(err)
	}
	n := 0
	msg := func(at, kind, from, to string, fyi int, status, body string) {
		t.Helper()
		n++
		exec(`INSERT INTO bus_messages (id, created_at, kind, from_assignee, from_task_slug, to_assignee, to_task_slug, body, status, fyi)
			VALUES (?, ?, ?, 'user', NULLIF(?,''), 'user', NULLIF(?,''), ?, ?, ?)`, fmt.Sprint("m", n), at, kind, from, to, body, status, fyi)
	}
	const t1, t2, t3 = "2026-12-01T10:00:00Z", "2026-12-01T11:00:00Z", "2026-12-01T12:00:00Z"
	msg(t2, "message", "asker", "busy", 0, "pending", "later")
	msg(t1, "message", "", "busy", 0, "pending", "oldest actionable")
	msg("2026-11-01T10:00:00Z", "message", "", "busy", 1, "pending", "older, but an FYI")
	msg(t3, "broadcast", "", "busy", 0, "pending", "broadcast")
	msg("2026-11-01T09:00:00Z", "message", "", "busy", 0, "acked", "read already")
	msg(t1, "broadcast", "", "quiet-only", 0, "pending", "broadcast")
	msg(t1, "message", "asker", "", 0, "pending", "old ask")
	msg(t2, "message", "asker", "", 0, "pending", "newest ask")
	msg(t2, "message", "asker", "", 0, "pending", "same second, sent after")
	msg(t3, "message", "asker", "", 1, "pending", "an FYI is no ask")
	msg(t3, "message", "asker", "", 0, "acked", "answered")
	msg(t3, "message", "", "not-listed", 0, "pending", "other task")

	batch := loadStateFacts(db, slugs...)
	for _, s := range slugs {
		want := perTaskFacts(t, db, s)
		if batch[s] != want {
			t.Errorf("%s: batch = %+v, want %+v", s, batch[s], want)
		}
		if one := loadStateFacts(db, s)[s]; one != want {
			t.Errorf("%s: single = %+v, want %+v", s, one, want)
		}
	}
	// Pin the values too, so both sides cannot be wrong together.
	if got, want := batch["busy"], (stateFacts{mailUnread: 2, mailFYI: 2, mailOldest: t1, noAutoWake: true}); got != want {
		t.Errorf("busy = %+v, want %+v", got, want)
	}
	if got, want := batch["asker"], (stateFacts{askAt: t2, askBody: "newest ask"}); got != want {
		t.Errorf("asker = %+v, want %+v", got, want)
	}
	if got := batch["parent"].children; got != 2 {
		t.Errorf("parent children = %d, want 2", got)
	}
	if _, ok := batch["not-listed"]; ok {
		t.Error("facts loaded for a task that was not asked for")
	}
	if got := loadStateFacts(db); len(got) != 0 {
		t.Errorf("no slugs: %v", got)
	}
}

// A slow tmux must not block writers: the listing holds no DB lock while
// it probes a tmux-hosted session.
func TestListTasksHoldsNoLockDuringTmuxProbe(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	// Two tasks: a lock taken while handling the first shows at the second.
	for _, sid := range []string{"11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"} {
		slug := "hosted-" + sid[:1]
		mkBusTask(t, db, slug, sid)
		host, err := json.Marshal(tmuxHost{Kind: "tmux", Thread: sid, PID: 4242})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE tasks SET harness='codex', session_host=? WHERE slug=?`, string(host), slug); err != nil {
			t.Fatal(err)
		}
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA busy_timeout = 0`); err != nil {
		t.Fatal(err)
	}
	probes := 0
	old := runHostTmux
	t.Cleanup(func() { runHostTmux = old })
	runHostTmux = func(string, ...string) (string, error) {
		probes++
		if _, err := db.Exec(`UPDATE tasks SET waiting_on=? WHERE slug='hosted-1'`, time.Now().String()); err != nil {
			t.Errorf("write during the tmux probe: %v", err)
		}
		return "", nil
	}
	captureStdout(t, func() {
		if rc := cmdList([]string{"tasks"}); rc != 0 {
			t.Errorf("rc=%d", rc)
		}
	})
	if probes != 2 {
		t.Fatalf("%d tmux probes, want 2", probes)
	}
}
