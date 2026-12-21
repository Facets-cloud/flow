package app

import (
	"errors"
	"testing"
	"time"

	"flow/internal/flowdb"
	"flow/internal/harness"
)

func sessionState(t *testing.T, slug string) string {
	t.Helper()
	db := openFlowDB(t)
	defer db.Close()
	st, err := flowdb.GetSessionState(db, slug)
	if err != nil {
		t.Fatal(err)
	}
	return st.State
}

// An auto run's PreToolUse marks the session busy; its Stop must flip it
// back to idle, or bus_session_state stays "busy" forever (seen on the
// Operator task, run by `flow do --auto` on Antigravity and Codex).
func TestAutoRunStopRecordsIdle(t *testing.T) {
	db := wakeSetup(t)
	stubWaker(t, &fakeWaker{live: false})
	if _, err := db.Exec(`UPDATE tasks SET auto_run_status='running' WHERE slug='w'`); err != nil {
		t.Fatal(err)
	}
	hookRun(t, `{"session_id":"sid-w","tool_name":"Bash","tool_use_id":"auto-tool"}`, cmdHookPreToolUse)
	if got := sessionState(t, "w"); got != flowdb.SessionBusy {
		t.Fatalf("after PreToolUse state=%q, want busy", got)
	}
	if out := stopHookPayload(t, `{"session_id":"sid-w","stop_hook_active":false}`); out != "" {
		t.Errorf("auto-run Stop emitted output: %q", out)
	}
	if got := sessionState(t, "w"); got != flowdb.SessionIdle {
		t.Errorf("after auto-run Stop state=%q, want idle", got)
	}
}

// When the headless harness exits without a Stop hook (crash, kill), the
// supervisor settles the session idle once it finalizes the run.
func TestAutoExecSettlesBusySessionOnExit(t *testing.T) {
	setupFlowRoot(t)
	seedTask(t, "auto-task")
	seedRunningAuto(t, "auto-task", 4242)
	stubAutoRunner(t, func(h harness.Harness, sessionID, prompt string, opts harness.LaunchOpts) error {
		db := openFlowDB(t)
		defer db.Close()
		_ = flowdb.SetSessionState(db, "auto-task", flowdb.SessionBusy, time.Now())
		return errors.New("harness killed mid-turn")
	})
	cmdAutoExec([]string{"auto-task"})
	if got := sessionState(t, "auto-task"); got != flowdb.SessionIdle {
		t.Errorf("after supervisor exit state=%q, want idle", got)
	}
}

// A newer run owns the row: the old supervisor leaves its state alone.
func TestAutoExecSupersededLeavesSessionState(t *testing.T) {
	setupFlowRoot(t)
	seedTask(t, "auto-task")
	seedRunningAuto(t, "auto-task", 4242)
	stubAutoRunner(t, func(h harness.Harness, sessionID, prompt string, opts harness.LaunchOpts) error {
		db := openFlowDB(t)
		defer db.Close()
		// `flow do --auto --force` launched a newer run, now mid-turn.
		_ = flowdb.SetSessionState(db, "auto-task", flowdb.SessionBusy, time.Now())
		return recordAutoRunLaunched(db, "auto-task", 5555, "/runs/new.log")
	})
	cmdAutoExec([]string{"auto-task"})
	if got := sessionState(t, "auto-task"); got != flowdb.SessionBusy {
		t.Errorf("superseded supervisor changed state to %q, want busy", got)
	}
}

// A supervisor that died (kill -9, reboot) is reconciled on read; that
// also settles the session it left busy.
func TestReconcileAutoRunSettlesBusySession(t *testing.T) {
	setupFlowRoot(t)
	seedTask(t, "auto-task")
	seedRunningAuto(t, "auto-task", 999999)
	oldAlive := processAlive
	processAlive = func(int) bool { return false }
	t.Cleanup(func() { processAlive = oldAlive })
	pinLiveness(t, false, nil) // the harness is gone too
	db := openFlowDB(t)
	defer db.Close()
	_ = flowdb.SetSessionState(db, "auto-task", flowdb.SessionBusy, time.Now())
	task, err := flowdb.GetTask(db, "auto-task")
	if err != nil {
		t.Fatal(err)
	}
	reconcileAutoRun(db, task)
	if got := sessionState(t, "auto-task"); got != flowdb.SessionIdle {
		t.Errorf("after reconcile state=%q, want idle", got)
	}
}

// Only the supervisor died: the harness it started still runs the turn,
// so reconcile marks the run dead but leaves the session busy.
func TestReconcileAutoRunKeepsBusyWhileHarnessAlive(t *testing.T) {
	setupFlowRoot(t)
	seedTask(t, "auto-task")
	seedRunningAuto(t, "auto-task", 999999)
	oldAlive := processAlive
	processAlive = func(int) bool { return false } // supervisor dead
	t.Cleanup(func() { processAlive = oldAlive })
	pinLiveness(t, true, nil) // harness pid alive
	now := time.Now()
	writeEvents(t, fakeSessionID("auto-task"), now, evAt(now, time.Minute, evTurnStart))
	db := openFlowDB(t)
	defer db.Close()
	_ = flowdb.SetSessionState(db, "auto-task", flowdb.SessionBusy, now)
	task, err := flowdb.GetTask(db, "auto-task")
	if err != nil {
		t.Fatal(err)
	}
	reconcileAutoRun(db, task)
	if task.AutoRunStatus.String != "dead" {
		t.Errorf("auto_run_status=%q, want dead", task.AutoRunStatus.String)
	}
	if got := sessionState(t, "auto-task"); got != flowdb.SessionBusy {
		t.Errorf("live harness turn settled to %q, want busy", got)
	}
}

// A newer run launched after the caller read the dead row: reconcile must
// neither take over that run's row nor settle its busy session.
func TestReconcileAutoRunLeavesNewerRun(t *testing.T) {
	setupFlowRoot(t)
	seedTask(t, "auto-task")
	seedRunningAuto(t, "auto-task", 999999)
	oldAlive := processAlive
	processAlive = func(int) bool { return false }
	t.Cleanup(func() { processAlive = oldAlive })
	pinLiveness(t, false, nil)
	db := openFlowDB(t)
	defer db.Close()
	stale, err := flowdb.GetTask(db, "auto-task")
	if err != nil {
		t.Fatal(err)
	}
	if err := recordAutoRunLaunched(db, "auto-task", 5555, "/runs/new.log"); err != nil {
		t.Fatal(err)
	}
	_ = flowdb.SetSessionState(db, "auto-task", flowdb.SessionBusy, time.Now())
	reconcileAutoRun(db, stale)
	got, _ := flowdb.GetTask(db, "auto-task")
	if got.AutoRunStatus.String != "running" || got.AutoRunPID.Int64 != 5555 {
		t.Errorf("newer run clobbered: status=%q pid=%v", got.AutoRunStatus.String, got.AutoRunPID)
	}
	if st := sessionState(t, "auto-task"); st != flowdb.SessionBusy {
		t.Errorf("newer run's busy state settled to %q", st)
	}
}

// A session whose recorded harness pid is gone reads Down; that read
// settles a busy bus state, for every harness (no Stop will ever come).
// A live one is left alone.
func TestHarnessDownSettlesBusySession(t *testing.T) {
	for _, alive := range []bool{false, true} {
		setupFlowRoot(t)
		db := openFlowDB(t)
		now := time.Now()
		pinLiveness(t, alive, nil)
		sid := "00000000-0000-0000-0000-0000000f0001"
		mkBusTask(t, db, "down", sid)
		writeEvents(t, sid, now, evAt(now, time.Hour, evTurnStart))
		_ = flowdb.SetSessionState(db, "down", flowdb.SessionBusy, now.Add(-time.Hour))
		tk, err := flowdb.GetTask(db, "down")
		if err != nil {
			t.Fatal(err)
		}
		got := evalTaskHarnessState(db, tk, now)
		want := flowdb.SessionBusy
		if !alive {
			want = flowdb.SessionIdle
			if got.State != StateDown {
				t.Fatalf("state=%s, want Down", got.State)
			}
		}
		if st := sessionState(t, "down"); st != want {
			t.Errorf("alive=%v: bus state=%q, want %q", alive, st, want)
		}
		db.Close()
	}
}
