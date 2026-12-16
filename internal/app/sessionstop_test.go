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

func TestDoneInsideTargetDefersStopUntilCommandReturns(t *testing.T) {
	setupFlowRoot(t)
	seedHarnessTask(t, "self-target", "claude")
	task := taskStatus(t, "self-target")
	t.Setenv("CLAUDE_CODE_SESSION_ID", task.SessionID.String)
	calls := stubClaudeRunner(t, nil)

	child := exec.Command("sleep", "5")
	child.Args[0] = "claude"
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- child.Wait() }()
	defer func() { <-waited }()
	if runtime.GOOS == "linux" {
		time.Sleep(time.Second)
	}
	appendHarnessEvent(harnessEventsPath(task.SessionID.String), harnessEvent{
		Kind: evSessionStart, PID: child.Process.Pid, TS: time.Now().Format(time.RFC3339Nano),
	})
	old := launchDeferredStop
	t.Cleanup(func() { launchDeferredStop = old })
	queued := false
	launchDeferredStop = func(got *flowdb.Task, pin stopIdentity, opts stopOptions) error {
		if len(*calls) != 1 || got.Slug != task.Slug || pin.pid != child.Process.Pid || pin.start.IsZero() || opts.startedBefore.IsZero() {
			t.Errorf("unverified or early handoff: %+v %+v", pin, opts)
		}
		queued = true
		return nil
	}
	if rc := cmdDone([]string{task.Slug}); rc != 0 || !queued || taskStatus(t, task.Slug).Status != "done" {
		t.Fatalf("done rc=%d, queued=%v", rc, queued)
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

func TestCloseStopRetryRequiresSuccessfulSweepAndUsesPinnedIdentity(t *testing.T) {
	setupFlowRoot(t)
	seedHarnessTask(t, "retry-close", "claude")
	calls := stubClaudeRunner(t, nil)
	var pin = stopIdentity{12345, time.Now()}
	var attempts int
	old := stopInteractive
	t.Cleanup(func() { stopInteractive = old })
	stopInteractive = func(task *flowdb.Task, opts stopOptions) error {
		attempts++
		if opts.record {
			if err := saveCloseStop(task, pin, opts.startedBefore); err != nil {
				t.Fatal(err)
			}
			return errors.New("timeout")
		}
		if attempts != 2 || opts.expected.pid != pin.pid || !opts.expected.start.Equal(pin.start) {
			t.Errorf("retry did not use the original process: %+v", opts)
		}
		return nil
	}
	if rc := cmdStop([]string{"retry-close", "--close", "--retry"}); rc != 1 || attempts != 0 {
		t.Fatalf("retry before close: rc=%d, stop attempts=%d", rc, attempts)
	}
	if rc := cmdStop([]string{"retry-close", "--close"}); rc != 1 || attempts != 1 {
		t.Fatalf("initial close: rc=%d, stop attempts=%d", rc, attempts)
	}
	if rc := cmdStop([]string{"retry-close", "--close", "--retry"}); rc != 0 || attempts != 2 || len(*calls) != 1 {
		t.Fatalf("retry: rc=%d, stop attempts=%d, sweeps=%d", rc, attempts, len(*calls))
	}
}

func TestDeferredVerifierWaitsForInitiatorEOF(t *testing.T) {
	setupFlowRoot(t)
	seedHarnessTask(t, "wait-for-exit", "claude")
	db := openFlowDB(t)
	cutoff := time.Now()
	if _, err := db.Exec("UPDATE tasks SET status='done',status_changed_at=? WHERE slug='wait-for-exit'", flowdb.NowISO()); err != nil {
		t.Fatal(err)
	}
	db.Close()
	task := taskStatus(t, "wait-for-exit")
	unlock, err := lockTaskClose(task.Slug)
	if err != nil {
		t.Fatal(err)
	}
	err = saveCloseStop(task, stopIdentity{12345, cutoff}, cutoff)
	unlock()
	if err != nil {
		t.Fatal(err)
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	originalStdin, originalStop := os.Stdin, stopInteractive
	t.Cleanup(func() { os.Stdin, stopInteractive = originalStdin, originalStop })
	os.Stdin = r
	stop := make(chan stopIdentity, 1)
	stopInteractive = func(_ *flowdb.Task, opts stopOptions) error {
		stop <- opts.expected
		return nil
	}
	done := make(chan int, 1)
	go func() {
		done <- cmdVerifyDeferredStop([]string{task.Slug, cutoff.Format(time.RFC3339Nano)})
	}()
	written := make(chan error, 1)
	go func() {
		// More than the pipe's buffer, so a successful write proves the
		// worker is reading while the initiating side is still open.
		_, err := w.Write(make([]byte, 1<<20))
		written <- err
	}()
	select {
	case rc := <-done:
		t.Fatalf("verifier returned before initiator EOF: rc=%d", rc)
	case pin := <-stop:
		t.Fatalf("verifier reached stop before initiator EOF: %+v", pin)
	case err := <-written:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("verifier never read its exit barrier")
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case rc := <-done:
		if rc != 0 || len(stop) != 1 {
			t.Fatalf("verifier rc=%d, stop calls=%d", rc, len(stop))
		}
		if pin := <-stop; pin.pid != 12345 || !pin.start.Equal(cutoff) {
			t.Fatalf("verifier lost pinned identity: %+v", pin)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("verifier did not run after initiator EOF")
	}
}
