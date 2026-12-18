package app

import (
	"strings"
	"testing"
	"time"

	"flow/internal/flowdb"
)

func TestReminderRingsOnce(t *testing.T) {
	testReminderWake(t, "in-progress")
}

func TestReminderReopensDoneTask(t *testing.T) {
	testReminderWake(t, "done")
}

func testReminderWake(t *testing.T, status string) {
	t.Helper()
	hookSessionID, hookPrompt, hookPromptKnown = "", "", false
	t.Cleanup(func() {
		hookSessionID, hookPrompt, hookPromptKnown = "", "", false
	})
	setupFlowRoot(t)
	stubReminderClock(t)
	t.Setenv(wakeOffEnv, "1")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "reminder-session")
	db := openFlowDB(t)
	mkBusTask(t, db, "ring", "reminder-session")
	if Run([]string{"remind", "in", "1m", "--with", "check again"}) != 0 {
		t.Fatal("set failed")
	}
	if _, err := db.Exec("UPDATE reminders SET ring_at = ?", time.Now().Add(-3*time.Minute).UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	if _, err := db.Exec("UPDATE tasks SET status=?, harness='codex', auto_run_status='dead' WHERE slug='ring'", status); err != nil {
		t.Fatal(err)
	}
	calls, _, _, _, inject := stubAutoLauncher(t, 4242)
	oldFind, oldAlive := harnessFindPID, processAlive
	t.Cleanup(func() { harnessFindPID, processAlive = oldFind, oldAlive })
	harnessFindPID = func(string) int { return 0 }
	processAlive = func(pid int) bool { return pid == 4242 }

	for range 2 {
		if Run([]string{"remind", "tick"}) != 0 {
			t.Fatal("tick failed")
		}
	}
	if *calls != 1 || !strings.Contains(*inject, "🔔 Reminder (from ring): check again · late ") {
		t.Fatalf("launches=%d instruction=%q", *calls, *inject)
	}
	task, err := flowdb.GetTask(db, "ring")
	if err != nil || task.Status != "in-progress" {
		t.Fatalf("task=%+v err=%v", task, err)
	}
	assertNoReminders(t)
}

func TestArchiveClearsReminders(t *testing.T) {
	setupFlowRoot(t)
	stubReminderClock(t)
	mkBusTask(t, openFlowDB(t), "ring", "")
	if Run([]string{"remind", "in", "2d", "--with", "check again", "--task", "ring"}) != 0 {
		t.Fatal("set failed")
	}
	if cmdArchive([]string{"ring"}) != 0 {
		t.Fatal("archive failed")
	}
	assertNoReminders(t)
}

func assertNoReminders(t *testing.T) {
	t.Helper()
	out := captureStdout(t, func() {
		if Run([]string{"remind", "list", "--json"}) != 0 {
			t.Fatal("list failed")
		}
	})
	if strings.TrimSpace(out) != "[]" {
		t.Fatalf("want no reminders, got %q", out)
	}
}

func stubReminderClock(t *testing.T) {
	t.Helper()
	old := installReminderClock
	installReminderClock = func(string) error { return nil }
	t.Cleanup(func() { installReminderClock = old })
}
