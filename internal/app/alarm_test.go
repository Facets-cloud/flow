package app

import (
	"strings"
	"testing"
	"time"

	"flow/internal/flowdb"
)

func TestAlarmRingsOnce(t *testing.T) {
	testAlarmWake(t, "in-progress")
}

func TestAlarmReopensDoneTask(t *testing.T) {
	testAlarmWake(t, "done")
}

func testAlarmWake(t *testing.T, status string) {
	t.Helper()
	setupFlowRoot(t)
	stubAlarmClock(t)
	t.Setenv(wakeOffEnv, "1")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "alarm-session")
	db := openFlowDB(t)
	mkBusTask(t, db, "ring", "alarm-session")
	if Run([]string{"alarm", "--in", "1m", "--with", "check again"}) != 0 {
		t.Fatal("set failed")
	}
	if _, err := db.Exec("UPDATE alarms SET ring_at = ?", time.Now().Add(-3*time.Minute).UTC().Format(time.RFC3339)); err != nil {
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
		if Run([]string{"alarm", "tick"}) != 0 {
			t.Fatal("tick failed")
		}
	}
	if *calls != 1 || !strings.Contains(*inject, "alarm 1 (set by ring): check again [late ") {
		t.Fatalf("launches=%d instruction=%q", *calls, *inject)
	}
	task, err := flowdb.GetTask(db, "ring")
	if err != nil || task.Status != "in-progress" {
		t.Fatalf("task=%+v err=%v", task, err)
	}
	assertNoAlarms(t)
}

func TestArchiveClearsAlarms(t *testing.T) {
	setupFlowRoot(t)
	stubAlarmClock(t)
	mkBusTask(t, openFlowDB(t), "ring", "")
	if Run([]string{"alarm", "--in", "2d", "--with", "check again", "--task", "ring"}) != 0 {
		t.Fatal("set failed")
	}
	if cmdArchive([]string{"ring"}) != 0 {
		t.Fatal("archive failed")
	}
	assertNoAlarms(t)
}

func assertNoAlarms(t *testing.T) {
	t.Helper()
	out := captureStdout(t, func() {
		if Run([]string{"alarm", "list", "--json"}) != 0 {
			t.Fatal("list failed")
		}
	})
	if strings.TrimSpace(out) != "[]" {
		t.Fatalf("want no alarms, got %q", out)
	}
}

func stubAlarmClock(t *testing.T) {
	t.Helper()
	old := installAlarmClock
	installAlarmClock = func(string) error { return nil }
	t.Cleanup(func() { installAlarmClock = old })
}
