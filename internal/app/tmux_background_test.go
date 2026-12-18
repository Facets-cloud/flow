package app

import (
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"flow/internal/flowdb"
	"flow/internal/harness"
	"flow/internal/harness/antigravity"
	"flow/internal/harness/codex"
	"flow/internal/tmux"
)

func TestTmuxBackgroundLifecycle(t *testing.T) {
	const sid = "11111111-1111-4111-8111-111111111111"
	for _, tc := range []struct{ name, resume string }{
		{"codex", "resume " + sid},
		{"antigravity", "--conversation " + sid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupFlowRoot(t)
			t.Setenv("FLOW_TMUX_SOCKET", "flow-test")
			seedTask(t, "hosted")
			db := openFlowDB(t)
			origCodex, origAgy := codex.ProbeRunner, antigravity.ProbeRunner
			codex.ProbeRunner = func(string, harness.LaunchOpts) ([]byte, error) {
				return []byte(`{"type":"thread.started","thread_id":"` + sid + `"}`), nil
			}
			antigravity.ProbeRunner = func(cwd string, _ harness.LaunchOpts) ([]byte, error) {
				if err := antigravity.CheckBackgroundTrust(cwd); err != nil {
					t.Fatalf("workspace not trusted before mint: %v", err)
				}
				return []byte(`{"conversation_id":"` + sid + `"}`), nil
			}
			oldRun, oldTrust, oldWrite := runHostTmux, checkCodexBgTrust, tmux.WriteScript
			var scriptBody string
			tmux.WriteScript = func(body string) (string, error) { scriptBody = body; return "/fake/script", nil }
			t.Cleanup(func() {
				codex.ProbeRunner, antigravity.ProbeRunner = origCodex, origAgy
				runHostTmux, checkCodexBgTrust, tmux.WriteScript = oldRun, oldTrust, oldWrite
			})
			checkCodexBgTrust = func(string, harness.LaunchOpts) error { return nil }
			alive, starts := false, 0
			runHostTmux = func(socket string, args ...string) (string, error) {
				if socket != "flow-test" {
					t.Fatalf("socket = %q", socket)
				}
				switch args[0] {
				case "list-sessions":
					return "", nil
				case "new-session":
					starts++
					if !slices.Contains(args, "hosted") || !strings.Contains(scriptBody, tc.resume) {
						t.Fatalf("tmux launch = %q", args)
					}
					alive = true
				case "display-message":
					if !alive {
						return "", errors.New("pane missing")
					}
				default:
					t.Fatalf("unexpected tmux args = %q", args)
				}
				return "$0 %0 1234 0 100", nil
			}
			if rc := cmdDo([]string{"hosted", "--bg", "--harness", tc.name}); rc != 0 {
				t.Fatalf("first --bg exited %d", rc)
			}
			if rc := cmdDo([]string{"hosted", "--bg"}); rc != 0 || starts != 1 {
				t.Fatalf("second --bg exited %d, starts=%d", rc, starts)
			}
			task, err := flowdb.GetTask(db, "hosted")
			if err != nil || task.SessionID.String != sid {
				t.Fatalf("task = %+v, err = %v", task, err)
			}
			_, script := stubITerm(t)
			if rc := cmdDo([]string{"hosted"}); rc != 0 || !strings.Contains(script(), "attach-session") || strings.Contains(script(), tc.resume) {
				t.Fatalf("attach exited %d, script=%q", rc, script())
			}
			alive = false
			if state := evalTaskHarnessState(db, task, time.Now()); state.State != StateDown {
				t.Fatalf("dead pane reported %s", state.State)
			}
			if tc.name == "antigravity" {
				oldPS := antigravity.PSRunner
				t.Cleanup(func() { antigravity.PSRunner = oldPS })
				checks := 0
				antigravity.PSRunner = func() ([]byte, error) {
					checks++
					if checks == 1 {
						return []byte("1234 agy --conversation " + sid + "\n"), nil
					}
					return nil, nil
				}
				if rc := cmdDo([]string{"hosted", "--bg"}); rc != 0 || starts != 2 {
					t.Fatalf("resume during pane teardown exited %d, starts=%d", rc, starts)
				}
			}
		})
	}
}

func TestTmuxBackgroundMissingBinary(t *testing.T) {
	setupFlowRoot(t)
	seedTask(t, "hosted")
	old := runHostTmux
	t.Cleanup(func() { runHostTmux = old })
	runHostTmux = func(string, ...string) (string, error) { return "", exec.ErrNotFound }
	stderr := captureStderr(t)
	rc := cmdDo([]string{"hosted", "--bg", "--harness", "codex"})
	if output := stderr(); rc == 0 || !strings.Contains(output, "tmux is not installed") {
		t.Fatalf("exit = %d, stderr = %q", rc, output)
	}
}

func TestTmuxBackgroundAntigravityUntrusted(t *testing.T) {
	setupFlowRoot(t)
	if rc := cmdAdd([]string{"task", "hosted", "--work-dir", t.TempDir()}); rc != 0 {
		t.Fatalf("add rc=%d", rc)
	}
	oldRun, oldProbe := runHostTmux, antigravity.ProbeRunner
	t.Cleanup(func() { runHostTmux, antigravity.ProbeRunner = oldRun, oldProbe })
	runHostTmux = func(_ string, args ...string) (string, error) {
		if args[0] == "new-session" {
			t.Fatal("created a tmux pane for an untrusted workspace")
		}
		return "", nil
	}
	antigravity.ProbeRunner = func(string, harness.LaunchOpts) ([]byte, error) {
		t.Fatal("minted a conversation for an untrusted workspace")
		return nil, nil
	}
	stderr := captureStderr(t)
	rc := cmdDo([]string{"hosted", "--bg", "--harness", "antigravity"})
	if output := stderr(); rc == 0 || !strings.Contains(output, "workspace is not trusted") {
		t.Fatalf("exit = %d, stderr = %q", rc, output)
	}
}
