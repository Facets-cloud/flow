package app

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flow/internal/flowdb"
)

func armTestCheck(t *testing.T, command string) (*sql.DB, string) {
	t.Helper()
	setupFlowRoot(t)
	stubReminderClock(t)
	t.Setenv(wakeOffEnv, "1")
	db := openFlowDB(t)
	mkBusTask(t, db, "check", "")
	task, err := flowdb.GetTask(db, "check")
	if err != nil {
		t.Fatal(err)
	}
	if Run([]string{"remind", "when", command, "--matches", "^DONE$", "--every", "1m", "--with", "check again", "--task", "check"}) != 0 {
		t.Fatal("arm failed")
	}
	return db, task.WorkDir
}

func forceCheckTick(t *testing.T, db *sql.DB) {
	t.Helper()
	past := time.Now().Add(-time.Second).UTC().Format(time.RFC3339)
	if _, err := db.Exec("UPDATE reminders SET ring_at = ?", past); err != nil {
		t.Fatal(err)
	}
	if Run([]string{"remind", "tick"}) != 0 {
		t.Fatal("tick failed")
	}
}

func assertCheckMail(t *testing.T, db *sql.DB, want string) {
	t.Helper()
	mail, err := flowdb.PendingForTask(db, "check")
	if err != nil {
		t.Fatal(err)
	}
	if want == "" {
		if len(mail) != 0 {
			t.Fatalf("expected no task mail, got %d", len(mail))
		}
	} else if len(mail) != 1 || !strings.Contains(mail[0].Body, want) {
		t.Fatalf("expected one message containing %q, got %+v", want, mail)
	}
}

func TestReminderWhenMatchRingsOnce(t *testing.T) {
	db, dir := armTestCheck(t, "cat flag 2>/dev/null || true")
	if err := os.WriteFile(filepath.Join(dir, "flag"), []byte("DONE\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE tasks SET status='done', session_id='check-session', harness='codex', auto_run_status='dead' WHERE slug='check'"); err != nil {
		t.Fatal(err)
	}
	calls, _, _, _, _ := stubAutoLauncher(t, 4242)
	oldFind, oldAlive := harnessFindPID, processAlive
	t.Cleanup(func() { harnessFindPID, processAlive = oldFind, oldAlive })
	harnessFindPID = func(string) int { return 0 }
	processAlive = func(pid int) bool { return pid == 4242 }
	forceCheckTick(t, db)
	forceCheckTick(t, db)
	if *calls != 1 {
		t.Fatalf("want one wake, got %d", *calls)
	}
	assertCheckMail(t, db, "check again · because: DONE")
	task, err := flowdb.GetTask(db, "check")
	if err != nil || task.Status != "in-progress" {
		t.Fatalf("task=%+v err=%v", task, err)
	}
	assertNoReminders(t)
}

func TestReminderWhenNoMatchReschedules(t *testing.T) {
	db, _ := armTestCheck(t, "echo waiting")
	forceCheckTick(t, db)
	assertCheckMail(t, db, "")
	var next, output, checked string
	if err := db.QueryRow("SELECT ring_at, last_output, last_checked_at FROM reminders").Scan(&next, &output, &checked); err != nil {
		t.Fatal(err)
	}
	if next <= time.Now().UTC().Format(time.RFC3339) || output != "waiting" || checked == "" {
		t.Fatalf("next=%q output=%q checked=%q", next, output, checked)
	}
}

func TestReminderWhenFailuresPause(t *testing.T) {
	db, dir := armTestCheck(t, "if test -f flag; then echo broken >&2; exit 4; fi")
	if err := os.WriteFile(filepath.Join(dir, "flag"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		forceCheckTick(t, db)
	}
	var fails int
	var paused bool
	if err := db.QueryRow("SELECT fails, paused FROM reminders").Scan(&fails, &paused); err != nil {
		t.Fatal(err)
	}
	mail, err := flowdb.PendingForHuman(db, busUser)
	if err != nil || fails != 3 || !paused || len(mail) != 1 || !strings.Contains(mail[0].Body, "paused: exit status 4: broken") {
		t.Fatalf("fails=%d paused=%v mail=%+v err=%v", fails, paused, mail, err)
	}
	assertCheckMail(t, db, "")
}

func TestReminderWhenExpiryRingsOnce(t *testing.T) {
	db, _ := armTestCheck(t, "echo waiting")
	if _, err := db.Exec("UPDATE reminders SET expires_at = ?", time.Now().Add(-time.Second).UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	forceCheckTick(t, db)
	forceCheckTick(t, db)
	assertCheckMail(t, db, "gave up: never matched by")
	assertCheckMail(t, db, "(last: waiting)")
	assertNoReminders(t)
}

func TestReminderWhenRejectsFailedPipeline(t *testing.T) {
	setupFlowRoot(t)
	stubReminderClock(t)
	mkBusTask(t, openFlowDB(t), "check", "")
	if got := Run([]string{"remind", "when", "false | cat", "--matches", "^DONE$", "--with", "check again", "--task", "check"}); got != 1 {
		t.Fatalf("expected pipeline failure to refuse reminder with exit 1, got %d", got)
	}
	assertNoReminders(t)
}
