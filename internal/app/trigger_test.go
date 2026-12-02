package app

import (
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"flow/internal/flowdb"
	"flow/internal/harness"
	"flow/internal/harness/claude"
)

// fastTriggers makes the runner scan on every tick and shortens the
// check timeout.
func fastTriggers(t *testing.T, timeout time.Duration) {
	t.Helper()
	scan, to := triggerScanEvery, triggerTimeout
	triggerScanEvery, triggerTimeout = 0, timeout
	t.Cleanup(func() { triggerScanEvery, triggerTimeout = scan, to })
}

// stubClaudeAlive makes claude.ProcessAlive answer from alive (pid → bool);
// unknown pids fall through to the real check.
func stubClaudeAlive(t *testing.T, alive map[int]bool) {
	t.Helper()
	orig := claude.ProcessAlive
	claude.ProcessAlive = func(pid int) bool {
		if v, ok := alive[pid]; ok {
			return v
		}
		return orig(pid)
	}
	t.Cleanup(func() { claude.ProcessAlive = orig })
}

func addTrigger(t *testing.T, db *sql.DB, slug, cmd string, mut func(*flowdb.Trigger)) *flowdb.Trigger {
	t.Helper()
	tr := &flowdb.Trigger{TaskSlug: slug, Name: "t", Cmd: cmd, Cwd: t.TempDir(), Every: "1m",
		NextRunAt: flowdb.TriggerTime(time.Now().Add(-time.Second))}
	if mut != nil {
		mut(tr)
	}
	if err := flowdb.InsertTrigger(db, tr); err != nil {
		t.Fatal(err)
	}
	return tr
}

func getTrigger(t *testing.T, db *sql.DB, id int64) *flowdb.Trigger {
	t.Helper()
	tr, err := flowdb.GetTrigger(db, id)
	if err != nil || tr == nil {
		t.Fatalf("get trigger %d: %v", id, err)
	}
	return tr
}

// makeDue reschedules id to run now.
func makeDue(t *testing.T, db *sql.DB, id int64) {
	t.Helper()
	if _, err := db.Exec(`UPDATE triggers SET next_run_at = ? WHERE id = ?`,
		flowdb.TriggerTime(time.Now().Add(-time.Second)), id); err != nil {
		t.Fatal(err)
	}
}

// runOnce: one runner tick, then wait for its checks to finish.
func runOnce(t *testing.T, r *triggerRunner) {
	t.Helper()
	r.tick(time.Now())
	r.waitIdle(10 * time.Second)
}

func triggerMail(t *testing.T, db *sql.DB, slug string) []*flowdb.BusMessage {
	t.Helper()
	ms, err := flowdb.PendingForTask(db, slug)
	if err != nil {
		t.Fatal(err)
	}
	var out []*flowdb.BusMessage
	for _, m := range ms {
		if strings.HasPrefix(m.FromAssignee, triggerSenderPrefix) {
			out = append(out, m)
		}
	}
	return out
}

func TestTriggerFiresMessageAndDedupes(t *testing.T) {
	db := wakeSetup(t)
	stubWaker(t, &fakeWaker{live: false})
	fastTriggers(t, 10*time.Second)
	state := filepath.Join(t.TempDir(), "out")
	_ = os.WriteFile(state, []byte("PR #1 has a new comment"), 0o600)
	tr := addTrigger(t, db, "w", "cat "+state, func(tr *flowdb.Trigger) { tr.Name = "pr" })
	r := newTriggerRunner(db)

	runOnce(t, r)
	ms := triggerMail(t, db, "w")
	if len(ms) != 1 {
		t.Fatalf("want 1 message after first fire, got %d", len(ms))
	}
	if ms[0].FromAssignee != "trigger:pr" || !strings.Contains(ms[0].Body, "PR #1 has a new comment") {
		t.Errorf("message: from=%q body=%q", ms[0].FromAssignee, ms[0].Body)
	}
	got := getTrigger(t, db, tr.ID)
	if got.Fires != 1 || got.Status != "active" || got.LastFP == "" || got.LeasePID != 0 {
		t.Errorf("after fire: %+v", got)
	}
	if at, _ := time.Parse(time.RFC3339, got.NextRunAt); time.Until(at) < 50*time.Second {
		t.Errorf("next run not pushed out by every: %s", got.NextRunAt)
	}

	// Same output again: deduped, no second message.
	makeDue(t, db, tr.ID)
	runOnce(t, r)
	if n := len(triggerMail(t, db, "w")); n != 1 {
		t.Fatalf("duplicate output must not fire again: %d messages", n)
	}
	if got := getTrigger(t, db, tr.ID); got.Fires != 1 || got.Status != "active" {
		t.Errorf("after duplicate: %+v", got)
	}

	// New output fires again.
	_ = os.WriteFile(state, []byte("PR #1 has another comment"), 0o600)
	makeDue(t, db, tr.ID)
	runOnce(t, r)
	if n := len(triggerMail(t, db, "w")); n != 2 {
		t.Fatalf("changed output must fire: %d messages", n)
	}
}

func TestTriggerNotYetDoesNotFire(t *testing.T) {
	db := wakeSetup(t)
	stubWaker(t, &fakeWaker{})
	fastTriggers(t, 10*time.Second)
	a := addTrigger(t, db, "w", "echo not-yet; exit 1", nil)
	b := addTrigger(t, db, "w", "true", nil) // exit 0, empty stdout
	r := newTriggerRunner(db)
	runOnce(t, r)
	runOnce(t, r) // second tick picks up the one the first skipped, if any
	if n := len(triggerMail(t, db, "w")); n != 0 {
		t.Fatalf("not-yet checks fired %d messages", n)
	}
	if got := getTrigger(t, db, a.ID); !got.LastExit.Valid || got.LastExit.Int64 != 1 || got.LastOutput != "not-yet" {
		t.Errorf("a: exit=%v out=%q", got.LastExit, got.LastOutput)
	}
	if got := getTrigger(t, db, b.ID); !got.LastExit.Valid || got.LastExit.Int64 != 0 || got.Fires != 0 {
		t.Errorf("b: %+v", got)
	}
}

// Two runners racing for the same due row: exactly one claims it.
func TestTriggerClaimRace(t *testing.T) {
	db := wakeSetup(t)
	tr := addTrigger(t, db, "w", "echo x", nil)
	const n = 8
	var wg sync.WaitGroup
	wins := make(chan int, n)
	seen := getTrigger(t, db, tr.ID) // every runner read the row while it was free
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(pid int) {
			defer wg.Done()
			row := *seen
			if ok, err := flowdb.ClaimTrigger(db, &row, pid, time.Now(), time.Now().Add(time.Minute), n); err != nil {
				t.Error(err)
			} else if ok {
				wins <- pid
			}
		}(100000 + i)
	}
	wg.Wait()
	close(wins)
	if len(wins) != 1 {
		t.Fatalf("want exactly one winner, got %d", len(wins))
	}

	// Through the runners: one runs it, the other sees a live lease.
	fastTriggers(t, 10*time.Second)
	stubWaker(t, &fakeWaker{})
	_, _ = db.Exec(`UPDATE triggers SET lease_pid = NULL, lease_until = NULL`)
	a, b := newTriggerRunner(db), newTriggerRunner(db)
	b.pid = os.Getpid() + 1
	stubClaudeAlive(t, map[int]bool{a.pid: true, b.pid: true})
	now := time.Now()
	a.tick(now)
	b.tick(now)
	if !a.busy() || b.busy() {
		t.Fatalf("a running=%v b running=%v, want only a", a.busy(), b.busy())
	}
	a.waitIdle(10 * time.Second)
	if n := len(triggerMail(t, db, "w")); n != 1 {
		t.Fatalf("want 1 message, got %d", n)
	}
}

// A lease held by a dead waiter is reclaimed before it expires; a live
// one is respected until lease_until, then reclaimed too.
func TestTriggerLeaseReclaim(t *testing.T) {
	db := wakeSetup(t)
	stubWaker(t, &fakeWaker{})
	fastTriggers(t, 10*time.Second)
	const dead, live = 999991, 999992
	stubClaudeAlive(t, map[int]bool{dead: false, live: true})
	tr := addTrigger(t, db, "w", "echo fired", nil)
	lease := func(pid int, until time.Time) {
		if _, err := db.Exec(`UPDATE triggers SET lease_pid = ?, lease_until = ? WHERE id = ?`,
			pid, flowdb.TriggerTime(until), tr.ID); err != nil {
			t.Fatal(err)
		}
	}
	r := newTriggerRunner(db)

	lease(live, time.Now().Add(time.Hour))
	runOnce(t, r)
	if got := getTrigger(t, db, tr.ID); got.LeasePID != live || got.LastRunAt != "" {
		t.Fatalf("live lease was stolen: %+v", got)
	}

	lease(dead, time.Now().Add(time.Hour))
	runOnce(t, r)
	got := getTrigger(t, db, tr.ID)
	if got.LeasePID != 0 || got.Fires != 1 {
		t.Fatalf("dead waiter's lease not reclaimed: %+v", got)
	}

	// An expired lease of a still-live pid is reclaimed too.
	_ = os.WriteFile(filepath.Join(tr.Cwd, "x"), nil, 0o600)
	_, _ = db.Exec(`UPDATE triggers SET cmd = 'echo second' WHERE id = ?`, tr.ID)
	makeDue(t, db, tr.ID)
	lease(live, time.Now().Add(-time.Second))
	runOnce(t, r)
	if got := getTrigger(t, db, tr.ID); got.Fires != 2 {
		t.Fatalf("expired lease not reclaimed: %+v", got)
	}
}

func TestTriggerRetire(t *testing.T) {
	db := wakeSetup(t)
	stubWaker(t, &fakeWaker{})
	fastTriggers(t, 10*time.Second)
	mkBusTask(t, db, "closed", "sid-closed")
	mkBusTask(t, db, "gone", "sid-gone")

	once := addTrigger(t, db, "w", "echo once", func(tr *flowdb.Trigger) { tr.Once = true })
	ttl := addTrigger(t, db, "w", "echo ttl", func(tr *flowdb.Trigger) {
		tr.ExpiresAt = flowdb.TriggerTime(time.Now().Add(-time.Minute))
	})
	done := addTrigger(t, db, "closed", "echo done", nil)
	arch := addTrigger(t, db, "gone", "echo archived", nil)
	_, _ = db.Exec(`UPDATE tasks SET status = 'done' WHERE slug = 'closed'`)
	_, _ = db.Exec(`UPDATE tasks SET archived_at = ? WHERE slug = 'gone'`, flowdb.NowISO())

	r := newTriggerRunner(db)
	for i := 0; i < 3; i++ {
		runOnce(t, r)
	}
	if got := getTrigger(t, db, once.ID); got.Status != "retired" || got.Fires != 1 {
		t.Errorf("once: %+v", got)
	}
	for _, c := range []struct {
		tr  *flowdb.Trigger
		why string
	}{{ttl, "ttl"}, {done, "done"}, {arch, "archived"}} {
		got := getTrigger(t, db, c.tr.ID)
		if got.Status != "retired" || got.LastRunAt != "" || !strings.Contains(got.LastError, c.why) {
			t.Errorf("%s: want retired before running, got %+v", c.why, got)
		}
	}
	if n := len(triggerMail(t, db, "w")); n != 1 {
		t.Errorf("only the once trigger fires: %d messages", n)
	}
	if n, _ := flowdb.ActiveTriggerCount(db); n != 0 {
		t.Errorf("active = %d", n)
	}

	// A ttl that lapses during a run retires the trigger when the run ends.
	late := addTrigger(t, db, "w", "exit 1", func(tr *flowdb.Trigger) {
		tr.ExpiresAt = flowdb.TriggerTime(time.Now().Add(time.Hour))
	})
	row := getTrigger(t, db, late.ID)
	if ok, err := flowdb.ClaimTrigger(db, row, os.Getpid(), time.Now(), time.Now().Add(time.Minute), triggerMaxRunning); !ok || err != nil {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if _, err := flowdb.FinishTriggerRun(db, row, flowdb.TriggerRun{At: time.Now().Add(2 * time.Hour), Exit: 1}, nil); err != nil {
		t.Fatal(err)
	}
	if got := getTrigger(t, db, late.ID); got.Status != "retired" || got.LastRunAt == "" {
		t.Errorf("ttl lapsing mid-run: %+v", got)
	}
}

// A check past its timeout is killed with its whole process group.
func TestTriggerTimeoutKillsProcessGroup(t *testing.T) {
	db := wakeSetup(t)
	stubWaker(t, &fakeWaker{})
	fastTriggers(t, 1500*time.Millisecond)
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	tr := addTrigger(t, db, "w", "sleep 30 & echo $! > "+pidFile+"; wait", nil)
	r := newTriggerRunner(db)
	start := time.Now()
	runOnce(t, r)
	if time.Since(start) > 5*time.Second {
		t.Fatalf("timeout did not cut the check: %s", time.Since(start))
	}
	got := getTrigger(t, db, tr.ID)
	if !got.LastExit.Valid || got.LastExit.Int64 != -1 || !strings.Contains(got.LastError, "timed out") || got.Fires != 0 {
		t.Fatalf("after timeout: %+v", got)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	deadline := time.Now().Add(3 * time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if syscall.Kill(pid, 0) == nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("grandchild %d survived the timeout", pid)
	}
}

// A waiter that exits mid-check kills it and frees the lease at once.
func TestTriggerRunnerStopReleasesLeases(t *testing.T) {
	db := wakeSetup(t)
	stubWaker(t, &fakeWaker{})
	fastTriggers(t, 30*time.Second)
	tr := addTrigger(t, db, "w", "sleep 30", nil)
	r := newTriggerRunner(db)
	r.tick(time.Now())
	if !r.busy() || getTrigger(t, db, tr.ID).LeasePID != r.pid {
		t.Fatal("check not running under this runner's lease")
	}
	pid := r.running[tr.ID].Process.Pid
	r.stop()
	if got := getTrigger(t, db, tr.ID); got.LeasePID != 0 || got.LeaseUntil != "" {
		t.Fatalf("lease kept after stop: %+v", got)
	}
	deadline := time.Now().Add(3 * time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	var ws syscall.WaitStatus
	_, _ = syscall.Wait4(pid, &ws, syscall.WNOHANG, nil)
	if err := syscall.Kill(pid, 0); err == nil {
		t.Fatalf("check %d still running after stop", pid)
	}
}

// An unbound session's waiter runs triggers only: it fires a due trigger
// for another task and exits once no trigger is active.
func TestRewakeUnboundRunsTriggersOnly(t *testing.T) {
	db := wakeSetup(t)
	stubWaker(t, &fakeWaker{live: false})
	fastTriggers(t, 10*time.Second)
	tr := addTrigger(t, db, "w", "echo ci-green", func(tr *flowdb.Trigger) { tr.Once = true })
	start := time.Now()
	rc, _, _ := runInboxWait(t, `{"session_id":"unbound-sid","hook_event_name":"Stop"}`, "--rewake", "--timeout", "10")
	if rc != 0 {
		t.Fatalf("unbound waiter rc=%d, want 0 (never delivers)", rc)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("waiter lingered %s after its last trigger retired", time.Since(start))
	}
	if n := len(triggerMail(t, db, "w")); n != 1 {
		t.Fatalf("want 1 trigger message for w, got %d", n)
	}
	if got := getTrigger(t, db, tr.ID); got.Status != "retired" {
		t.Errorf("once trigger: %+v", got)
	}
	// With no active trigger the unbound waiter exits at once.
	start = time.Now()
	if rc, _, _ := runInboxWait(t, `{"session_id":"unbound-sid"}`, "--rewake", "--timeout", "10"); rc != 0 || time.Since(start) > 2*time.Second {
		t.Fatalf("no triggers: rc=%d after %s", rc, time.Since(start))
	}
}

// A bound waiter fires its own task's trigger and then delivers the mail
// through the normal wake path (exit 2 + notice).
func TestRewakeBoundTriggerDelivers(t *testing.T) {
	db := wakeSetup(t)
	stubWaker(t, &fakeWaker{live: false})
	shortRewakeGrace(t)
	fastTriggers(t, 10*time.Second)
	_ = flowdb.SetSessionState(db, "w", flowdb.SessionIdle, time.Now())
	addTrigger(t, db, "w", "echo deploy-finished", nil)
	rc, _, errOut := runInboxWait(t, `{"session_id":"sid-w","hook_event_name":"Stop"}`, "--rewake", "--timeout", "10")
	if rc != 2 || !strings.Contains(errOut, harness.WakeMarker) {
		t.Fatalf("rc=%d stderr=%q, want the wake notice", rc, errOut)
	}
	if n := len(triggerMail(t, db, "w")); n != 1 {
		t.Fatalf("want 1 trigger message, got %d", n)
	}
}

// Auto runs, headless Claude and FLOW_NO_WAKE still exit at once and run
// no trigger: a headless run must never hang on this hook.
func TestRewakeEarlyExitsSkipTriggers(t *testing.T) {
	for _, c := range []struct {
		name, env, val string
	}{
		{"auto", autoRunEnvVar, "1"},
		{"headless", "CLAUDE_CODE_ENTRYPOINT", "sdk-cli"},
		{"no-wake", wakeOffEnv, "1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			db := wakeSetup(t)
			stubWaker(t, &fakeWaker{})
			fastTriggers(t, 10*time.Second)
			tr := addTrigger(t, db, "w", "echo should-not-run", nil)
			t.Setenv(c.env, c.val)
			for _, sid := range []string{"sid-w", "unbound-sid"} {
				start := time.Now()
				rc, _, _ := runInboxWait(t, `{"session_id":"`+sid+`","hook_event_name":"Stop"}`, "--rewake", "--timeout", "5")
				if rc != 0 || time.Since(start) > 2*time.Second {
					t.Fatalf("%s: rc=%d after %s, want 0 at once", sid, rc, time.Since(start))
				}
			}
			if got := getTrigger(t, db, tr.ID); got.LastRunAt != "" {
				t.Fatalf("trigger ran: %+v", got)
			}
		})
	}
	// A bound auto-run SESSION (no env marker) exits too.
	db := wakeSetup(t)
	stubWaker(t, &fakeWaker{})
	fastTriggers(t, 10*time.Second)
	tr := addTrigger(t, db, "w", "echo should-not-run", nil)
	_, _ = db.Exec(`UPDATE tasks SET auto_run_status = 'running' WHERE slug = 'w'`)
	if !isAutoRunSession(mustTask(t, db, "w")) {
		t.Skip("auto-run detection needs more than auto_run_status here")
	}
	start := time.Now()
	if rc, _, _ := runInboxWait(t, `{"session_id":"sid-w"}`, "--rewake", "--timeout", "5"); rc != 0 || time.Since(start) > 2*time.Second {
		t.Fatalf("auto-run session: rc=%d", rc)
	}
	if got := getTrigger(t, db, tr.ID); got.LastRunAt != "" {
		t.Fatalf("trigger ran in an auto run: %+v", got)
	}
}

func mustTask(t *testing.T, db *sql.DB, slug string) *flowdb.Task {
	t.Helper()
	tk, err := flowdb.GetTask(db, slug)
	if err != nil || tk == nil {
		t.Fatalf("task %s: %v", slug, err)
	}
	return tk
}

func TestTriggerCLI(t *testing.T) {
	db := wakeSetup(t)
	stubWaker(t, &fakeWaker{})
	dir := t.TempDir()
	t.Chdir(dir)
	out := captureStdout(t, func() {
		if rc := cmdTrigger([]string{"add", "--task", "w", "--every", "30s", "--once", "--name", "ci", "--", "echo", "it's green"}); rc != 0 {
			t.Fatalf("add rc=%d", rc)
		}
	})
	if !strings.Contains(out, "trigger #1") {
		t.Fatalf("add output: %q", out)
	}
	tr := getTrigger(t, db, 1)
	if tr.Cmd != `echo 'it'"'"'s green'` && tr.Cmd != `'echo' 'it'\''s green'` && !strings.Contains(tr.Cmd, "green") {
		t.Errorf("cmd = %q", tr.Cmd)
	}
	if real, _ := filepath.EvalSymlinks(dir); tr.Cwd != dir && tr.Cwd != real {
		t.Errorf("cwd = %q, want %q", tr.Cwd, dir)
	}
	if !tr.Once || tr.Every != "30s" || tr.Name != "ci" {
		t.Errorf("row: %+v", tr)
	}

	// Usage errors.
	for _, args := range [][]string{
		{"add", "--task", "w", "--", "true"},                  // no --every
		{"add", "--task", "w", "--every", "1s", "--", "true"}, // too often
		{"add", "--task", "w", "--every", "1m"},               // no command
		{"add", "--every", "1m", "--", "true"},                // unbound, no --task
	} {
		_ = captureStdout(t, func() {
			if rc := cmdTrigger(args); rc != 2 {
				t.Errorf("%v: rc=%d, want 2", args, rc)
			}
		})
	}
	mkBusTask(t, db, "fin", "sid-fin")
	_, _ = db.Exec(`UPDATE tasks SET status = 'done' WHERE slug = 'fin'`)
	_ = captureStdout(t, func() {
		if rc := cmdTrigger([]string{"add", "--task", "fin", "--every", "1m", "--", "true"}); rc != 1 {
			t.Errorf("done task: rc=%d, want 1", rc)
		}
	})

	// run: shows the verdict, never fires or records.
	out = captureStdout(t, func() {
		if rc := cmdTrigger([]string{"run", "1"}); rc != 0 {
			t.Fatalf("run rc=%d", rc)
		}
	})
	if !strings.Contains(out, "would fire") || !strings.Contains(out, "it's green") {
		t.Errorf("run output: %q", out)
	}
	if got := getTrigger(t, db, 1); got.LastRunAt != "" || got.Fires != 0 || len(triggerMail(t, db, "w")) != 0 {
		t.Errorf("run must not fire or record: %+v", got)
	}

	// pause / resume / list / rm.
	_ = captureStdout(t, func() {
		if rc := cmdTrigger([]string{"pause", "1"}); rc != 0 {
			t.Errorf("pause rc=%d", rc)
		}
		if rc := cmdTrigger([]string{"pause", "1"}); rc != 1 {
			t.Errorf("pause twice rc=%d, want 1", rc)
		}
	})
	if n, _ := flowdb.ActiveTriggerCount(db); n != 0 {
		t.Errorf("paused trigger counted active")
	}
	_ = captureStdout(t, func() {
		if rc := cmdTrigger([]string{"resume", "1"}); rc != 0 {
			t.Errorf("resume rc=%d", rc)
		}
	})
	out = captureStdout(t, func() { _ = cmdTrigger([]string{"list"}) })
	if !strings.Contains(out, "ci") || !strings.Contains(out, "active") {
		t.Errorf("list: %q", out)
	}
	_ = captureStdout(t, func() {
		if rc := cmdTrigger([]string{"rm", "1"}); rc != 0 {
			t.Errorf("rm rc=%d", rc)
		}
		if rc := cmdTrigger([]string{"rm", "1"}); rc != 1 {
			t.Errorf("rm missing rc=%d, want 1", rc)
		}
	})
}

// The bound default: `flow trigger add` from a bound session targets its
// own task.
func TestTriggerAddDefaultsToBoundTask(t *testing.T) {
	db := wakeSetup(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "sid-w")
	_ = captureStdout(t, func() {
		if rc := cmdTrigger([]string{"add", "--every", "1m", "--", "true"}); rc != 0 {
			t.Fatalf("add rc=%d", rc)
		}
	})
	if got := getTrigger(t, db, 1); got.TaskSlug != "w" || got.Name != "true" {
		t.Errorf("row: %+v", got)
	}
}

// shortRewakeLifetime shrinks the default (no --timeout) waiter lifetime:
// base 1s, extended to at most max while a trigger is active.
func shortRewakeLifetime(t *testing.T, base, max time.Duration) {
	t.Helper()
	b, m := rewakeBaseTimeout, rewakeMaxTimeout
	rewakeBaseTimeout, rewakeMaxTimeout = base, max
	t.Cleanup(func() { rewakeBaseTimeout, rewakeMaxTimeout = b, m })
}

// Without --timeout: no trigger → the waiter keeps its base lifetime; an
// active trigger extends it up to the max; once the last trigger stops
// being active, the extended waiter exits.
func TestRewakeLifetimeExtendsOnlyWhileTriggersActive(t *testing.T) {
	db := wakeSetup(t)
	stubWaker(t, &fakeWaker{live: false})
	fastTriggers(t, 10*time.Second)
	shortRewakeLifetime(t, time.Second, 4*time.Second)
	payload := `{"session_id":"sid-w","hook_event_name":"Stop"}`

	start := time.Now()
	if rc, _, _ := runInboxWait(t, payload, "--rewake"); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	if d := time.Since(start); d < 900*time.Millisecond || d > 4*time.Second {
		t.Fatalf("no triggers: lived %s, want the 1s base", d)
	}

	// A never-firing active trigger extends the waiter to the max.
	tr := addTrigger(t, db, "w", "exit 1", func(tr *flowdb.Trigger) { tr.Every = "1s" })
	start = time.Now()
	if rc, _, _ := runInboxWait(t, payload, "--rewake"); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	if d := time.Since(start); d < 3800*time.Millisecond || d > 8*time.Second {
		t.Fatalf("active trigger: lived %s, want the 4s max", d)
	}
	if getTrigger(t, db, tr.ID).LastRunAt == "" {
		t.Error("trigger never ran in the extended waiter")
	}

	// Pausing the trigger mid-extension ends the waiter soon after.
	go func() {
		time.Sleep(1500 * time.Millisecond)
		_, _ = flowdb.SetTriggerStatus(db, tr.ID, "paused", "active")
	}()
	start = time.Now()
	if rc, _, _ := runInboxWait(t, payload, "--rewake"); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	if d := time.Since(start); d < 1400*time.Millisecond || d > 5*time.Second {
		t.Fatalf("paused at 1.5s: lived %s, want exit just after", d)
	}

	// An explicit --timeout is never extended.
	_, _ = flowdb.SetTriggerStatus(db, tr.ID, "active", "paused")
	start = time.Now()
	if rc, _, _ := runInboxWait(t, payload, "--rewake", "--timeout", "1"); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("explicit --timeout 1 extended to %s", d)
	}
}

// A runner holding a stale read of a row another runner already ran and
// finished must not run it again (the claim also compares next_run_at).
func TestTriggerStaleReadCannotRerun(t *testing.T) {
	db := wakeSetup(t)
	stubWaker(t, &fakeWaker{})
	tr := addTrigger(t, db, "w", "echo x", nil)
	stale := getTrigger(t, db, tr.ID) // runner B's read, row free and due
	a := getTrigger(t, db, tr.ID)
	now := time.Now()
	if ok, _ := flowdb.ClaimTrigger(db, a, 111, now, now.Add(time.Minute), triggerMaxRunning); !ok {
		t.Fatal("A could not claim")
	}
	if _, err := flowdb.FinishTriggerRun(db, a, flowdb.TriggerRun{At: now, Exit: 1}, nil); err != nil {
		t.Fatal(err)
	}
	if ok, _ := flowdb.ClaimTrigger(db, stale, 222, now, now.Add(time.Minute), triggerMaxRunning); ok {
		t.Fatal("B re-claimed a check A already finished")
	}
}

// At most triggerMaxRunning checks hold a live lease machine-wide, across
// waiters.
func TestTriggerGlobalRunningCap(t *testing.T) {
	db := wakeSetup(t)
	stubWaker(t, &fakeWaker{})
	fastTriggers(t, 10*time.Second)
	const other = 999993
	stubClaudeAlive(t, map[int]bool{other: true})
	var ids []int64
	for i := 0; i < triggerMaxRunning+1; i++ {
		ids = append(ids, addTrigger(t, db, "w", "echo x", nil).ID)
	}
	// Another live waiter is running the first triggerMaxRunning checks.
	for _, id := range ids[:triggerMaxRunning] {
		if _, err := db.Exec(`UPDATE triggers SET lease_pid = ?, lease_until = ? WHERE id = ?`,
			other, flowdb.TriggerTime(time.Now().Add(time.Hour)), id); err != nil {
			t.Fatal(err)
		}
	}
	r := newTriggerRunner(db)
	runOnce(t, r)
	if got := getTrigger(t, db, ids[triggerMaxRunning]); got.LastRunAt != "" {
		t.Fatalf("ran a check past the machine-wide cap: %+v", got)
	}
	// One of them finishes: the waiting check may run.
	_, _ = db.Exec(`UPDATE triggers SET lease_pid = NULL, lease_until = NULL, next_run_at = ? WHERE id = ?`,
		flowdb.TriggerTime(time.Now().Add(time.Hour)), ids[0])
	runOnce(t, r)
	if got := getTrigger(t, db, ids[triggerMaxRunning]); got.LastRunAt == "" {
		t.Fatal("check never ran after a slot freed")
	}
}

// A waiter exiting right after a check finished still records (and fires)
// that result instead of dropping it.
func TestTriggerStopRecordsFinishedChecks(t *testing.T) {
	db := wakeSetup(t)
	stubWaker(t, &fakeWaker{})
	fastTriggers(t, 10*time.Second)
	tr := addTrigger(t, db, "w", "echo done-before-exit", nil)
	r := newTriggerRunner(db)
	r.tick(time.Now())
	deadline := time.Now().Add(5 * time.Second)
	for len(r.results) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	r.stop()
	if got := getTrigger(t, db, tr.ID); got.Fires != 1 || len(triggerMail(t, db, "w")) != 1 {
		t.Fatalf("finished check lost on stop: %+v", got)
	}
}

// A check that exits 0 but leaves a background child holding stdout
// still fires, and the child is killed.
func TestTriggerBackgroundChildStillFires(t *testing.T) {
	db := wakeSetup(t)
	stubWaker(t, &fakeWaker{})
	fastTriggers(t, 20*time.Second)
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	tr := addTrigger(t, db, "w", "sleep 30 & echo $! > "+pidFile+"; echo fired", nil)
	r := newTriggerRunner(db)
	runOnce(t, r)
	got := getTrigger(t, db, tr.ID)
	if got.Fires != 1 || !got.LastExit.Valid || got.LastExit.Int64 != 0 {
		t.Fatalf("background child: %+v", got)
	}
	raw, _ := os.ReadFile(pidFile)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	deadline := time.Now().Add(3 * time.Second)
	for pid > 0 && syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if pid > 0 && syscall.Kill(pid, 0) == nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("background child %d survived", pid)
	}
}

// `-- " " " "` (only whitespace args) is a usage error, not a panic.
func TestTriggerAddWhitespaceCommand(t *testing.T) {
	_ = wakeSetup(t)
	_ = captureStdout(t, func() {
		if rc := cmdTrigger([]string{"add", "--task", "w", "--every", "1m", "--", " ", " "}); rc != 2 {
			t.Errorf("rc=%d, want 2", rc)
		}
	})
}
