package app

import (
	"database/sql"
	"os"
	"os/exec"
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
	if err := tickReminderChecks(); err != nil {
		t.Fatal(err)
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

func TestReminderWhenPausedExpiryNotifiesSetter(t *testing.T) {
	db, _ := armTestCheck(t, "echo waiting")
	mkBusTask(t, db, "setter", "done-setter-session")
	if _, err := db.Exec("UPDATE tasks SET status='done' WHERE slug='setter'"); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Second).UTC().Format(time.RFC3339)
	if _, err := db.Exec("UPDATE reminders SET paused=1, expires_at=?, set_by='setter'", past); err != nil {
		t.Fatal(err)
	}
	forceCheckTick(t, db)
	forceCheckTick(t, db)
	assertNoReminders(t)
	assertCheckMail(t, db, "")
	mail, err := flowdb.PendingForHuman(db, busUser)
	if err != nil || len(mail) != 1 || !strings.Contains(mail[0].Body, "gave up: never matched by") {
		t.Fatalf("want one expiry notice to setter, got %+v (%v)", mail, err)
	}
}

func TestReminderListShowsCheckCommand(t *testing.T) {
	armTestCheck(t, "printf waiting")
	out := captureStdout(t, func() { Run([]string{"remind", "list"}) })
	if !strings.Contains(out, "printf waiting") {
		t.Fatalf("missing command in %q", out)
	}
}

func TestTimedRemindersRingDuringChecks(t *testing.T) {
	db, dir := armTestCheck(t, `if test -f gate; then touch "started-$$"; while ! test -f release; do sleep 0.05; done; fi`)
	rows, err := flowdb.ListReminders(db, "")
	if err != nil || len(rows) != 1 {
		t.Fatalf("check setup: %v (%v)", rows, err)
	}
	for range 4 {
		if _, err := flowdb.InsertReminderCheck(db, rows[0]); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-time.Second).UTC().Format(time.RFC3339)
	if _, err := db.Exec("UPDATE reminders SET ring_at=?", past); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gate"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- tickReminderChecks() }()
	defer func() {
		if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0600); err != nil {
			t.Error(err)
		}
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	started := func() int {
		files, _ := filepath.Glob(filepath.Join(dir, "started-*"))
		return len(files)
	}
	deadline := time.Now().Add(5 * time.Second)
	for started() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if started() == 0 {
		t.Fatal("checks did not start")
	}
	if _, err := flowdb.InsertReminder(db, flowdb.Reminder{
		TaskSlug: "check", Instruction: "timed", RingAt: past, CreatedAt: past, SetBy: busUser,
	}); err != nil {
		t.Fatal(err)
	}
	if err := tickTimedReminders(); err != nil {
		t.Fatal(err)
	}
	assertCheckMail(t, db, "timed")
	for started() < 4 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := started(); got != 4 {
		t.Fatalf("want four concurrent checks, got %d", got)
	}
}

func TestReminderCheckRejectsTruncatedOutput(t *testing.T) {
	check := &flowdb.ReminderCheck{Command: "head -c 131072 /dev/zero; printf DONE", Path: os.Getenv("PATH")}
	output, err := runReminderCheck(check, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "stdout") || len(output) > 64*1024 {
		t.Fatalf("want bounded stdout and a truncation error, got %d bytes (%v)", len(output), err)
	}
}

func TestReminderWhenCapsEveryAtSevenDays(t *testing.T) {
	for _, every := range []string{"168h", "168h1ns"} {
		_, _, err := prepareReminderCheck(time.Now(), "echo waiting", "DONE", every, "7d")
		if every == "168h" && err != nil || every != "168h" && (err == nil || !strings.Contains(err.Error(), "7d")) {
			t.Errorf("--every %s: %v", every, err)
		}
	}
}

func TestReminderCheckPrefersBash(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash unavailable")
	}
	check := &flowdb.ReminderCheck{Command: `test -n "$BASH_VERSION" && ! shopt -qo posix && echo bash`, Path: os.Getenv("PATH")}
	output, err := runReminderCheck(check, t.TempDir())
	if err != nil || output != "bash" {
		t.Fatalf("want bash, got %q (%v)", output, err)
	}
}
