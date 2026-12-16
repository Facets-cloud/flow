package app

import (
	"database/sql"
	"errors"
	"flow/internal/flowdb"
	"flow/internal/harness"
	"flow/internal/harness/claude"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestVerifiedStop(t *testing.T) {
	failure := errors.New("permission denied")
	start := time.Unix(10, 0)
	for _, tc := range []struct {
		name          string
		before, after time.Time
		signalErr     error
		wantSignals   int
		wantError     string
	}{
		{name: "exited", after: start},
		{name: "stale PID", before: start.Add(time.Second)},
		{name: "verified exit", before: start, wantSignals: 1},
		{name: "reused during wait", before: start, after: start.Add(time.Second), wantSignals: 1},
		{name: "timeout", before: start, after: start, wantSignals: 1, wantError: "timed out"},
		{name: "signal failure", before: start, after: start, signalErr: failure, wantSignals: 1, wantError: "permission denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			signals := 0
			read := func(int) (time.Time, error) {
				if signals == 0 {
					return tc.before, nil
				}
				return tc.after, nil
			}
			term := func(id stopIdentity) error {
				signals++
				if id.pid != 456 || id.start != start {
					t.Errorf("wrong identity: %+v", id)
				}
				return tc.signalErr
			}
			err := verifySessionStop(stopIdentity{456, start}, read, term, time.Millisecond)
			if signals != tc.wantSignals || (err != nil) != (tc.wantError != "") || (err != nil && !strings.Contains(err.Error(), tc.wantError)) {
				t.Fatalf("signals=%d, err=%v", signals, err)
			}
		})
	}
}

func TestDoneSweepsBeforeInteractiveStop(t *testing.T) {
	setupFlowRoot(t)
	if rc := cmdAdd([]string{"task", "Stop Fixture"}); rc != 0 {
		t.Fatal(rc)
	}
	db := openFlowDB(t)
	sid := fakeSessionID("stop-fixture")
	if _, err := db.Exec("UPDATE tasks SET session_id=?, session_started=? WHERE slug='stop-fixture'", sid, flowdb.NowISO()); err != nil {
		t.Fatal(err)
	}
	db.Close()
	stubClaudeRunner(t, nil)
	swept := false
	claude.SkipPermissionsRunner = func(string, harness.LaunchOpts) error { swept = true; return nil }
	old := stopInteractive
	t.Cleanup(func() { stopInteractive = old })
	calls := 0
	stopInteractive = func(task *flowdb.Task, opts stopOptions) error {
		calls++
		if !swept || task.Slug != "stop-fixture" || task.SessionID.String != sid || opts.startedBefore.IsZero() {
			t.Errorf("stop reached before sweep or for wrong task: swept=%v task=%s session=%s", swept, task.Slug, task.SessionID.String)
		}
		return nil
	}
	if rc := Run([]string{"stop", "stop-fixture", "--close"}); rc != 0 || calls != 1 {
		t.Fatalf("rc=%d, stops=%d", rc, calls)
	}
	if rc := cmdDone([]string{"stop-fixture"}); rc != 0 || calls != 1 {
		t.Fatalf("repeat rc=%d, stops=%d", rc, calls)
	}
}

func TestStopDoesNotSignalItsOwnSession(t *testing.T) {
	setupFlowRoot(t)
	t.Setenv("CODEX_THREAD_ID", fakeSessionID("self"))
	task := &flowdb.Task{Slug: "self", SessionID: sql.NullString{String: os.Getenv("CODEX_THREAD_ID"), Valid: true}}
	if err := stopInteractiveSession(task, stopOptions{}); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("self stop: %v", err)
	}
}

func TestNativeVerifiedStopFixture(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("verified stop platform")
	}
	child := exec.Command("sleep", "3")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- child.Wait() }()
	defer func() {
		if waited != nil {
			<-waited
		}
	}()
	pid := child.Process.Pid
	start, err := stopProcessStart(pid)
	if err != nil || start.IsZero() {
		t.Fatalf("read fixture PID %d: start=%v err=%v", pid, start, err)
	}
	stale := stopIdentity{pid, start.Add(time.Second)}
	if err := signalStopProcess(stale); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("stale native identity accepted: %v", err)
	}
	if err := verifySessionStop(stopIdentity{pid, start}, stopProcessStart, signalStopProcess, time.Second); err != nil {
		t.Fatal(err)
	}
	if err := <-waited; err == nil || !strings.Contains(err.Error(), "terminated") {
		t.Fatalf("fixture exit should be SIGTERM: %v", err)
	}
	waited = nil
}

func TestInteractiveStopTargetsOnlyRecordedHarness(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("verified stop platform")
	}
	setupFlowRoot(t)
	sid := fakeSessionID("real-stop-fixture")
	task := &flowdb.Task{Slug: "fixture", SessionID: sql.NullString{String: sid, Valid: true},
		Harness: sql.NullString{String: "codex", Valid: true}}
	if err := stopInteractiveSession(task, stopOptions{}); !errors.Is(err, errUnknownStopIdentity) {
		t.Fatalf("missing identity: %v", err)
	}

	child := exec.Command("sleep", "4")
	// A disposable sleep advertises the harness argv name; no real
	// harness or Operator process is used for this test.
	child.Args[0] = "codex"
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- child.Wait() }()
	defer func() {
		if waited != nil {
			<-waited
		}
	}()
	path := harnessEventsPath(sid)
	pid := child.Process.Pid
	appendHarnessEvent(path, harnessEvent{Kind: evSessionStart, PID: pid, TS: time.Now().Add(-2 * time.Second).Format(time.RFC3339Nano)})
	if err := stopInteractiveSession(task, stopOptions{}); err != nil {
		t.Fatal(err)
	}
	if start, err := stopProcessStart(pid); err != nil || start.IsZero() {
		t.Fatalf("stale receipt stopped the fixture: %v, %v", start, err)
	}

	if runtime.GOOS == "linux" {
		time.Sleep(time.Second)
	}
	appendHarnessEvent(path, harnessEvent{Kind: evTurnStart, PID: pid, TS: time.Now().Format(time.RFC3339Nano)})
	if err := stopInteractiveSession(task, stopOptions{verifyOnly: true}); err == nil {
		t.Fatal("verify-only mode accepted a live process")
	}
	if err := stopInteractiveSession(task, stopOptions{}); err != nil {
		t.Fatal(err)
	}
	err := <-waited
	waited = nil
	if err == nil || !strings.Contains(err.Error(), "terminated") {
		t.Fatalf("fixture exit should be SIGTERM: %v", err)
	}
	if err := stopInteractiveSession(task, stopOptions{verifyOnly: true}); err != nil {
		t.Fatalf("exited process: %v", err)
	}
}

func TestDoneInsideTargetStillRunsSweep(t *testing.T) {
	setupFlowRoot(t)
	seedHarnessTask(t, "self-target", "claude")
	t.Setenv("CLAUDE_CODE_SESSION_ID", taskStatus(t, "self-target").SessionID.String)
	calls := stubClaudeRunner(t, nil)
	if rc := cmdDone([]string{"self-target"}); rc != 1 {
		t.Fatalf("done from within its stopped session should report that stop is pending: rc=%d", rc)
	}
	if len(*calls) != 1 || taskStatus(t, "self-target").Status != "done" {
		t.Fatalf("close-out did not finish before the self-stop refusal: %d sweeps", len(*calls))
	}
}

func TestVerifiedCloseDoesNotSignalOnSweepFailure(t *testing.T) {
	setupFlowRoot(t)
	seedHarnessTask(t, "sweep-fails", "claude")
	stubClaudeRunner(t, errors.New("sweep failure"))
	old := stopInteractive
	t.Cleanup(func() { stopInteractive = old })
	stopInteractive = func(*flowdb.Task, stopOptions) error {
		t.Error("attempted to stop the session after a failed sweep")
		return nil
	}
	if rc := cmdStop([]string{"sweep-fails", "--close"}); rc != 1 {
		t.Fatalf("strict close should report a sweep failure: rc=%d", rc)
	}
}
