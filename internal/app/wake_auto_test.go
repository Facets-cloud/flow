package app

import (
	"strings"
	"testing"

	"flow/internal/flowdb"
)

func TestWakeAutoUsesPinnedCodexAndQueuesWhileRunning(t *testing.T) {
	setupFlowRoot(t)
	t.Setenv(wakeOffEnv, "1")
	db := openFlowDB(t)
	defer db.Close()
	mkBusTask(t, db, "auto-wake", "33333333-0000-0000-0000-000000000003")
	if _, err := db.Exec(`UPDATE tasks SET harness='codex', auto_run_status='dead' WHERE slug='auto-wake'`); err != nil {
		t.Fatal(err)
	}
	calls, _, _, _, inject := stubAutoLauncher(t, 4242)
	oldFind, oldAlive, oldProcessAlive := harnessFindPID, harnessAlive, processAlive
	t.Cleanup(func() { harnessFindPID, harnessAlive, processAlive = oldFind, oldAlive, oldProcessAlive })
	harnessFindPID = func(string) int { return 0 }
	harnessAlive = func(pid int) bool { return pid == 4242 }
	processAlive = harnessAlive

	for range wakeInlineLimit {
		if rc := cmdMessage([]string{"user/auto-wake", "older queued mail"}); rc != 0 {
			t.Fatalf("message rc=%d", rc)
		}
	}
	for _, body := range []string{"news: CI green", "second message"} {
		if rc := cmdMessage([]string{"user/auto-wake", body, "--wake"}); rc != 0 {
			t.Fatalf("message rc=%d", rc)
		}
	}
	if *calls != 1 || !strings.Contains(*inject, "news: CI green") {
		t.Fatalf("launches=%d injection=%q", *calls, *inject)
	}
	if n, _ := flowdb.PendingCountForTask(db, "auto-wake"); n != wakeInlineLimit+2 {
		t.Fatalf("pending=%d, want %d", n, wakeInlineLimit+2)
	}
	out := captureStdout(t, func() {
		if cmdWake([]string{"log", "auto-wake", "--json"}) != 0 {
			t.Fatal("wake log failed")
		}
	})
	if !strings.Contains(out, `"outcome":"resumed"`) || !strings.Contains(out, `"outcome":"queued"`) {
		t.Fatalf("wake log: %s", out)
	}
}

func TestCloseBouncesUnreadBySender(t *testing.T) {
	for _, closeTask := range []struct {
		name string
		run  func([]string) int
	}{
		{"done", cmdDone}, {"archive", cmdArchive},
	} {
		t.Run(closeTask.name, func(t *testing.T) {
			setupFlowRoot(t)
			t.Setenv(wakeOffEnv, "1")
			db := openFlowDB(t)
			defer db.Close()
			for _, slug := range []string{"msg-a", "msg-b", "closing"} {
				mkBusTask(t, db, slug, slug+"-session")
			}
			stubCodexSweep(t, nil)
			if _, err := db.Exec(`UPDATE tasks SET harness='codex' WHERE slug='closing'`); err != nil {
				t.Fatal(err)
			}
			for _, from := range []string{"msg-a", "msg-b", "msg-a"} {
				t.Setenv("CLAUDE_CODE_SESSION_ID", from+"-session")
				if cmdMessage([]string{"user/closing", "pending news"}) != 0 {
					t.Fatal("message failed")
				}
			}
			if closeTask.run([]string{"closing"}) != 0 {
				t.Fatal("close failed")
			}
			for _, from := range []string{"msg-a", "msg-b"} {
				rows, _ := flowdb.PendingForTask(db, from)
				if len(rows) != 1 || !strings.HasPrefix(rows[0].Body, "undeliverable: closing closed before reading ") {
					t.Errorf("bounces for %s=%+v", from, rows)
				}
			}
			if rows, _ := flowdb.PendingForHuman(db, busUser); len(rows) != 1 {
				t.Errorf("summary count=%d", len(rows))
			}
			if n, _ := flowdb.PendingCountForTask(db, "closing"); n != 0 {
				t.Errorf("closed task pending=%d", n)
			}
		})
	}
}

func TestFailedTaskDeleteKeepsUnreadMail(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	defer db.Close()
	mkBusTask(t, db, "sender", "sender-session")
	mkBusTask(t, db, "closing", "closing-session")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "sender-session")
	if cmdMessage([]string{"user/closing", "unread news"}) != 0 {
		t.Fatal("message failed")
	}
	if _, err := db.Exec(`CREATE TRIGGER prevent_task_delete BEFORE DELETE ON tasks
		WHEN OLD.slug='closing' BEGIN SELECT RAISE(ABORT, 'delete failed'); END`); err != nil {
		t.Fatal(err)
	}
	if cmdArchive([]string{"--delete", "closing"}) != 1 {
		t.Fatal("delete should fail")
	}
	if n, err := flowdb.PendingCountForTask(db, "closing"); n != 1 || err != nil {
		t.Fatalf("pending after failed deletion = %d, %v; want one original", n, err)
	}
	if rows, err := flowdb.PendingForHuman(db, busUser); len(rows) != 0 || err != nil {
		t.Fatalf("failed deletion sent human mail: %+v, %v", rows, err)
	}
}

func TestWakeLogsRejectedGuardedInsert(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	defer db.Close()
	mkBusTask(t, db, "closing", "closing-session")
	// Model a recipient closing between the address lookup and the guarded
	// insert. IGNORE produces the same empty RETURNING result as the guard.
	if _, err := db.Exec(`CREATE TRIGGER close_on_send BEFORE INSERT ON bus_messages
		WHEN NEW.to_task_slug='closing' BEGIN
			UPDATE tasks SET status='done' WHERE slug='closing';
			SELECT RAISE(IGNORE);
		END`); err != nil {
		t.Fatal(err)
	}
	if cmdMessage([]string{"user/closing", "news", "--wake"}) != 1 {
		t.Fatal("message should fail")
	}
	log, err := flowdb.ListWakeAttempts(db, "closing")
	if err != nil || len(log) != 1 || log[0].Outcome != "rejected" ||
		!strings.Contains(log[0].Reason, "closed before the message could be queued") {
		t.Fatalf("wake log = %+v, %v; want one rejected attempt", log, err)
	}
}
