package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"flow/internal/flowdb"
	"flow/internal/harness/claude"
)

// Trigger runner: the rewake waiter (`flow inbox wait --rewake`, one per
// interactive Claude session) also runs flow triggers, so watching
// something costs no model tokens and needs no daemon. Any live waiter
// runs ALL due triggers, not just its own task's:
//
//	every triggerScanEvery: due rows ─► retire if task closed / ttl over
//	                                 ─► claim (CAS lease = pid + until)
//	                                 ─► sh -c <cmd> in its own process group
//	check exits ─► exit 0 + stdout? ─► fingerprint == last fire? skip
//	                                 ─► else bus message trigger:<name> ─►
//	                                    user/<task> (normal wake path)
//
// Results are handled on the waiter's own goroutine, so all DB writes
// (and the AfterInsert wake, whose bookkeeping is not goroutine-safe)
// stay single-threaded. A waiter that exits (it delivered mail: exit 2,
// or its session ended) kills its running checks and drops their leases;
// the next waiter re-runs them. Checks must be safe to re-run.

var (
	// triggerScanEvery is how often a waiter looks for due triggers.
	triggerScanEvery = 5 * time.Second
	// triggerTimeout bounds one check; its process group is killed then.
	triggerTimeout = 60 * time.Second
	// triggerLeaseSlack is how long past the timeout a lease is held, so a
	// live runner always finishes before its lease can be reclaimed.
	triggerLeaseSlack = 30 * time.Second
)

const (
	// triggerMaxRunning caps the checks running at once, per waiter and
	// machine-wide (a claim fails while this many rows hold a live lease).
	triggerMaxRunning = 2
	// triggerOutputCap is how much of stdout becomes the message body (and
	// the row's last_output); stderr is kept to the same size.
	triggerOutputCap = 2048
	// triggerCaptureCap bounds what is read from a check's stdout.
	triggerCaptureCap   = 64 << 10
	triggerSenderPrefix = "trigger:"
)

// triggerResult is a finished check handed back to the runner goroutine.
type triggerResult struct {
	t   *flowdb.Trigger
	run flowdb.TriggerRun
}

type triggerRunner struct {
	db      *sql.DB
	pid     int
	last    time.Time
	running map[int64]*exec.Cmd
	results chan triggerResult
}

func newTriggerRunner(db *sql.DB) *triggerRunner {
	return &triggerRunner{
		db: db, pid: os.Getpid(),
		running: map[int64]*exec.Cmd{},
		results: make(chan triggerResult, triggerMaxRunning),
	}
}

// scanned reports whether the tick at now looked for due triggers.
func (r *triggerRunner) scanned(now time.Time) bool { return r.last.Equal(now) }

// busy reports whether checks are still running.
func (r *triggerRunner) busy() bool { return len(r.running) > 0 }

// tick records finished checks and, once per triggerScanEvery, claims and
// starts due ones. Never blocks on a check.
func (r *triggerRunner) tick(now time.Time) {
	r.drain()
	if !r.last.IsZero() && now.Sub(r.last) < triggerScanEvery {
		return
	}
	r.last = now
	if len(r.running) >= triggerMaxRunning {
		return
	}
	due, err := flowdb.DueTriggers(r.db, now)
	if err != nil {
		return
	}
	for _, t := range due {
		if len(r.running) >= triggerMaxRunning {
			return
		}
		if _, mine := r.running[t.ID]; mine {
			continue
		}
		if why := triggerRetireReason(r.db, t, now); why != "" {
			_ = flowdb.RetireTrigger(r.db, t.ID, why)
			continue
		}
		if !triggerLeaseFree(t, now) {
			continue
		}
		won, err := flowdb.ClaimTrigger(r.db, t, r.pid, now, now.Add(triggerTimeout+triggerLeaseSlack), triggerMaxRunning)
		if err != nil || !won {
			continue
		}
		r.start(t)
	}
}

// drain records every finished check without waiting.
func (r *triggerRunner) drain() {
	for {
		select {
		case res := <-r.results:
			r.finish(res)
		default:
			return
		}
	}
}

// waitIdle waits up to d for running checks to finish (tests, and the
// trigger-only waiter's last fire before it exits).
func (r *triggerRunner) waitIdle(d time.Duration) {
	deadline := time.After(d)
	for r.busy() {
		select {
		case res := <-r.results:
			r.finish(res)
		case <-deadline:
			return
		}
	}
}

// stop records checks that already finished, kills the still-running
// checks' process groups and drops this waiter's leases so another waiter
// picks them up at once.
func (r *triggerRunner) stop() {
	r.drain()
	for _, c := range r.running {
		killGroup(c)
	}
	r.running = map[int64]*exec.Cmd{}
	_ = flowdb.ReleaseTriggerLeases(r.db, r.pid)
}

// triggerRetireReason says why t must retire before it runs, or "".
func triggerRetireReason(db *sql.DB, t *flowdb.Trigger, now time.Time) string {
	if t.ExpiresAt != "" && flowdb.TriggerTime(now) >= t.ExpiresAt {
		return "retired: ttl expired"
	}
	task, err := flowdb.GetTask(db, t.TaskSlug)
	switch {
	case err == sql.ErrNoRows || (err == nil && task == nil):
		return "retired: task " + t.TaskSlug + " no longer exists"
	case err != nil:
		return ""
	case task.Status == "done":
		return "retired: task " + t.TaskSlug + " is done"
	case task.ArchivedAt.Valid:
		return "retired: task " + t.TaskSlug + " is archived"
	}
	return ""
}

// triggerLeaseFree: no lease, an expired one, or one whose waiter died.
func triggerLeaseFree(t *flowdb.Trigger, now time.Time) bool {
	if t.LeasePID == 0 || t.LeaseUntil == "" {
		return true
	}
	if flowdb.TriggerTime(now) >= t.LeaseUntil {
		return true
	}
	return !claude.ProcessAlive(t.LeasePID)
}

// start launches t's check; its result arrives on r.results.
func (r *triggerRunner) start(t *flowdb.Trigger) {
	ctx, cancel := context.WithTimeout(context.Background(), triggerTimeout)
	cmd, stdout, stderr := triggerCommand(ctx, t)
	if err := cmd.Start(); err != nil {
		cancel()
		r.finish(triggerResult{t: t, run: flowdb.TriggerRun{At: time.Now(), Exit: -1,
			Stderr: capText("start: "+err.Error(), triggerOutputCap)}})
		return
	}
	r.running[t.ID] = cmd
	go func() {
		defer cancel()
		err := cmd.Wait()
		killGroup(cmd) // background children the check left behind
		r.results <- triggerResult{t: t, run: triggerOutcome(ctx, err, stdout, stderr)}
	}()
}

// finish records one finished check: the fire (message + fingerprint) or
// just the run, then the next run time.
func (r *triggerRunner) finish(res triggerResult) {
	delete(r.running, res.t.ID)
	var msg *flowdb.BusMessage
	if res.run.Fired {
		msg = triggerMessage(res.t, res.run.Output)
	}
	_, _ = flowdb.FinishTriggerRun(r.db, res.t, res.run, msg)
}

// triggerCommand builds t's check: `sh -c <cmd>` in t's cwd, its own
// process group (killed whole on timeout), stdin /dev/null.
func triggerCommand(ctx context.Context, t *flowdb.Trigger) (*exec.Cmd, *capBuffer, *capBuffer) {
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", t.Cmd)
	cmd.Dir = t.Cwd
	cmd.Env = append(os.Environ(),
		"FLOW_TRIGGER_ID="+strconv.FormatInt(t.ID, 10),
		"FLOW_TRIGGER_TASK="+t.TaskSlug)
	stdout := &capBuffer{max: triggerCaptureCap}
	stderr := &capBuffer{max: triggerOutputCap}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { killGroup(cmd); return nil }
	// A grandchild still holding stdout must not stall Wait forever.
	cmd.WaitDelay = 2 * time.Second
	return cmd, stdout, stderr
}

// killGroup SIGKILLs cmd's process group (the check and anything it
// left running in the background). A check that setsid()s escapes it.
func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

// triggerOutcome applies the check contract: exit 0 with non-empty
// (trimmed) stdout fired; anything else is "not yet".
func triggerOutcome(ctx context.Context, err error, stdout, stderr *capBuffer) flowdb.TriggerRun {
	run := flowdb.TriggerRun{At: time.Now(), Stderr: capText(stderr.String(), triggerOutputCap)}
	out := strings.TrimSpace(stdout.String())
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		run.Exit = -1
		run.Stderr = capText(fmt.Sprintf("timed out after %s (process group killed)\n", triggerTimeout)+run.Stderr, triggerOutputCap)
	case errors.Is(err, exec.ErrWaitDelay):
		// The check exited 0 but a background child kept its stdout open;
		// the exit status counts (the child is killed by killGroup).
		run.Stderr = capText("note: a background child held stdout open past exit (killed)\n"+run.Stderr, triggerOutputCap)
	case err != nil:
		run.Exit = -1
		if ee, ok := err.(*exec.ExitError); ok {
			run.Exit = ee.ExitCode()
		}
	}
	run.Output = capText(out, triggerOutputCap)
	if run.Exit == 0 && out != "" {
		run.Fired = true
		sum := sha256.Sum256([]byte(out))
		run.FP = hex.EncodeToString(sum[:])
	}
	return run
}

// triggerMessage is the bus message a fire sends to the trigger's task.
func triggerMessage(t *flowdb.Trigger, output string) *flowdb.BusMessage {
	body := fmt.Sprintf("trigger %q (#%d) fired:\n%s\n\n(automated check, not a person: do not reply. "+
		"`flow trigger rm %d` stops it.)", t.Name, t.ID, output, t.ID)
	return &flowdb.BusMessage{
		ID: newBusID(), CreatedAt: flowdb.NowISO(), Kind: "message",
		FromAssignee: triggerSenderPrefix + t.Name,
		ToAssignee:   busUser, ToTaskSlug: t.TaskSlug,
		Body: body,
	}
}

// capText cuts s to at most max bytes on a rune boundary.
func capText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[:max]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + "…"
}

// capBuffer keeps the first max bytes written and drops the rest (still
// reporting them written, so the check never sees a broken pipe).
type capBuffer struct {
	buf bytes.Buffer
	max int
}

func (c *capBuffer) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room > 0 {
		if len(p) > room {
			c.buf.Write(p[:room])
		} else {
			c.buf.Write(p)
		}
	}
	return len(p), nil
}

func (c *capBuffer) String() string { return c.buf.String() }
