package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"flow/internal/flowdb"
	"flow/internal/harness"
	"flow/internal/harness/claude"
)

func stopFixture(t *testing.T, argv0 string) int {
	t.Helper()
	cmd := exec.Command("sleep", "20")
	cmd.Args[0] = argv0
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-done })
	return cmd.Process.Pid
}

func recordStopFixture(t *testing.T, task *flowdb.Task, pid int, ts time.Time) {
	t.Helper()
	appendHarnessEvent(harnessEventsPath(task.SessionID.String), harnessEvent{
		Kind: evSessionStart, PID: pid, TS: ts.Format(time.RFC3339Nano),
	})
}

func TestStopInteractive(t *testing.T) {
	setupFlowRoot(t)
	seedHarnessTask(t, "stop-tab", "codex")
	task := taskStatus(t, "stop-tab")
	pid := stopFixture(t, "codex")
	recordStopFixture(t, task, pid, time.Now().Add(-time.Minute))
	if rc := Run([]string{"stop", task.Slug}); rc != 1 || !processAlive(pid) {
		t.Fatalf("stale receipt: rc=%d alive=%v", rc, processAlive(pid))
	}
	time.Sleep(time.Second) // Linux ps start time is rounded down to seconds.
	recordStopFixture(t, task, pid, time.Now())
	if rc := Run([]string{"stop", task.Slug}); rc != 0 || processAlive(pid) {
		t.Fatalf("verified receipt: rc=%d alive=%v", rc, processAlive(pid))
	}
	if got := taskStatus(t, task.Slug); got.SessionID != task.SessionID || got.Status != task.Status {
		t.Fatalf("stop changed the binding or status: %+v", got)
	}
}

func TestStopTmuxPane(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	setupFlowRoot(t)
	t.Setenv("FLOW_TMUX_SOCKET", fmt.Sprintf("flow-stop-test-%d", os.Getpid()))
	t.Cleanup(func() { _, _ = runHostTmux(tmuxSocket(), "kill-server") })
	seedHarnessTask(t, "stop-pane", "codex")
	seedHarnessTask(t, "keep-pane", "codex")
	task := taskStatus(t, "stop-pane")
	kept := taskStatus(t, "keep-pane")
	host := seedStopHost(t, task, `sh -c 'trap "" HUP; exec sleep 30'`)
	other := seedStopHost(t, kept, "sleep 30")
	mismatch := *host
	mismatch.PID = other.PID
	storeStopHost(t, task, &mismatch)
	if rc := Run([]string{"stop", task.Slug}); rc != 1 || !host.alive() || !other.alive() {
		t.Fatalf("mismatched host: rc=%d target alive=%v sibling alive=%v", rc, host.alive(), other.alive())
	}
	storeStopHost(t, task, host)
	if rc := Run([]string{"stop", task.Slug}); rc != 0 || processAlive(host.PID) || !other.alive() {
		t.Fatalf("rc=%d target alive=%v sibling alive=%v", rc, processAlive(host.PID), other.alive())
	}
	out := captureStdout(t, func() { Run([]string{"status", task.Slug}) })
	if !strings.Contains(out, "Down") || taskStatus(t, task.Slug).SessionID != task.SessionID {
		t.Fatalf("expected same binding, Down: %s", out)
	}
}

func TestStopClaudeBackground(t *testing.T) {
	setupFlowRoot(t)
	seedHarnessTask(t, "stop-bg", "claude")
	task := taskStatus(t, "stop-bg")
	pid := stopFixture(t, "claude")
	short := task.SessionID.String[:8]
	old := claude.BGCommandRunner
	t.Cleanup(func() { claude.BGCommandRunner = old })
	stops := 0
	claude.BGCommandRunner = func(_ string, args []string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "agents --json --all":
			bgPID := 0
			if processAlive(pid) {
				bgPID = pid
			}
			return []byte(fmt.Sprintf(`[{"kind":"background","id":%q,"sessionId":%q,"pid":%d}]`, short, task.SessionID.String, bgPID)), nil
		case "stop " + short:
			stops++
			return nil, exec.Command("kill", "-TERM", fmt.Sprint(pid)).Run()
		default:
			return nil, fmt.Errorf("unexpected Claude args: %v", args)
		}
	}
	if rc := Run([]string{"stop", task.Slug}); rc != 0 || stops != 1 || processAlive(pid) {
		t.Fatalf("rc=%d stops=%d alive=%v", rc, stops, processAlive(pid))
	}
}

func TestStopSelfAndDoneQueuesAfterReturn(t *testing.T) {
	setupFlowRoot(t)
	seedHarnessTask(t, "stop-self", "claude")
	task := taskStatus(t, "stop-self")
	t.Setenv("CLAUDE_CODE_SESSION_ID", task.SessionID.String)
	pid := stopFixture(t, "claude")
	time.Sleep(time.Second)
	recordStopFixture(t, task, pid, time.Now())
	stubClaudeRunner(t, nil)
	old := claude.BGCommandRunner
	t.Cleanup(func() { claude.BGCommandRunner = old })
	claude.BGCommandRunner = func(string, []string) ([]byte, error) { return []byte("[]"), nil }
	if rc := Run([]string{"stop", task.Slug}); rc != 1 || !processAlive(pid) {
		t.Fatalf("self stop: rc=%d alive=%v", rc, processAlive(pid))
	}
	queued := false
	oldQueue := queueSessionStop
	t.Cleanup(func() { queueSessionStop = oldQueue })
	queueSessionStop = func(task *flowdb.Task, target sessionStopTarget) error {
		queued = target.ID.PID == pid && task.Status == "done" && processAlive(pid)
		return nil
	}
	if rc := cmdDone([]string{"--stop", task.Slug}); rc != 0 || !processAlive(pid) || !queued {
		t.Fatalf("self done: rc=%d alive=%v queued=%v", rc, processAlive(pid), queued)
	}
}

func TestDoneStopRunsAfterSweep(t *testing.T) {
	setupFlowRoot(t)
	stubClaudeRunner(t, nil)
	old := claude.BGCommandRunner
	t.Cleanup(func() { claude.BGCommandRunner = old })
	claude.BGCommandRunner = func(string, []string) ([]byte, error) { return []byte("[]"), nil }
	for _, tc := range []struct {
		name  string
		stop  bool
		valid bool
	}{
		{"plain", false, true},
		{"verified", true, true},
		{"missing-identity", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slug := "done-stop-" + tc.name
			seedHarnessTask(t, slug, "claude")
			task := taskStatus(t, slug)
			pid := stopFixture(t, "claude")
			if tc.valid {
				time.Sleep(time.Second)
				recordStopFixture(t, task, pid, time.Now())
			}
			swept := false
			claude.SkipPermissionsRunner = func(string, harness.LaunchOpts) error {
				swept = processAlive(pid)
				if !swept {
					return errors.New("process stopped before sweep")
				}
				return nil
			}
			stderr := captureStderr(t)
			args := []string{slug}
			if tc.stop {
				args = append(args, "--stop")
			}
			rc := cmdDone(args)
			warning := stderr()
			if rc != 0 || !swept || taskStatus(t, slug).Status != "done" || processAlive(pid) == (tc.stop && tc.valid) ||
				(tc.stop && !tc.valid && !strings.Contains(warning, "identity")) {
				t.Fatalf("rc=%d swept=%v alive=%v stderr=%s", rc, swept, processAlive(pid), warning)
			}
		})
	}
}

func seedStopHost(t *testing.T, task *flowdb.Task, command string) *tmuxHost {
	t.Helper()
	host, err := startTmuxHost(task, task.WorkDir, command)
	if err != nil {
		t.Fatal(err)
	}
	start, err := stopProcessStart(host.PID)
	if err != nil || start.IsZero() {
		t.Fatalf("read fixture PID %d: %v", host.PID, err)
	}
	t.Cleanup(func() { _ = signalStopProcess(stopIdentity{host.PID, start}) })
	storeStopHost(t, task, host)
	return host
}

func storeStopHost(t *testing.T, task *flowdb.Task, host *tmuxHost) {
	t.Helper()
	raw, err := json.Marshal(host)
	if err != nil {
		t.Fatal(err)
	}
	db := openFlowDB(t)
	defer db.Close()
	if _, err := db.Exec("UPDATE tasks SET session_host=? WHERE slug=?", string(raw), task.Slug); err != nil {
		t.Fatal(err)
	}
}
