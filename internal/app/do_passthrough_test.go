package app

import (
	"strings"
	"testing"

	"flow/internal/flowdb"
	"flow/internal/spawner"
)

// TestCmdDoRejectsTrailingPassthrough reproduces the silent drop: `flow do
// <slug> --dangerously-skip-permissions -- --bg` used to swallow `-- --bg`
// (the flag package stops at `--` and nothing checked the leftovers) and
// open an interactive foreground tab. Any argument left after the slug and
// flags must be a usage error, before anything spawns or binds.
func TestCmdDoRejectsTrailingPassthrough(t *testing.T) {
	cases := [][]string{
		{"pt", "--dangerously-skip-permissions", "--", "--bg"},
		{"pt", "--", "--bg"},
		{"--dangerously-skip-permissions", "pt", "--", "--model", "x"},
		{"pt", "extra"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			setupFlowRoot(t)
			seedTask(t, "pt")
			itermCount, _ := stubITerm(t)
			reg := "[]"
			c := stubBGCommand(t, &reg)

			if rc := cmdDo(args); rc != 2 {
				t.Fatalf("cmdDo(%q) rc=%d, want 2 (usage error)", args, rc)
			}
			if *itermCount != 0 {
				t.Errorf("terminal spawn count = %d, want 0", *itermCount)
			}
			if c.spawn != 0 || c.resume != 0 {
				t.Errorf("bg spawn/resume = %d/%d, want 0/0", c.spawn, c.resume)
			}
			task, err := flowdb.GetTask(openFlowDB(t), "pt")
			if err != nil {
				t.Fatal(err)
			}
			if task.SessionID.Valid && task.SessionID.String != "" {
				t.Errorf("session_id = %q, want none (nothing may be bound on a usage error)", task.SessionID.String)
			}
		})
	}
}

// TestCmdDoBgFlagSpawnsBackground: `flow do <slug> --bg` is the explicit
// form of $FLOW_TERM=bg — a terminal-free background agent, no tab —
// wherever the flag sits relative to the slug.
func TestCmdDoBgFlagSpawnsBackground(t *testing.T) {
	for _, args := range [][]string{
		{"bgf", "--bg"},
		{"--bg", "bgf", "--dangerously-skip-permissions"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			setupFlowRoot(t)
			seedTask(t, "bgf")
			// TestMain pins BackgroundOverride=false: only the flag can
			// select bg mode here.
			itermCount, _ := stubITerm(t)
			reg := bgAgentsJSON(bgFullSID)
			c := stubBGCommand(t, &reg)

			if rc := cmdDo(args); rc != 0 {
				t.Fatalf("cmdDo(%q) rc=%d, want 0", args, rc)
			}
			if *itermCount != 0 {
				t.Errorf("terminal spawn count = %d, want 0 (--bg opens no tab)", *itermCount)
			}
			if c.spawn != 1 || !containsArg(c.lastSpawn, "--bg") {
				t.Fatalf("bg spawn calls = %d argv=%v, want 1 claude --bg spawn", c.spawn, c.lastSpawn)
			}
			task, err := flowdb.GetTask(openFlowDB(t), "bgf")
			if err != nil {
				t.Fatal(err)
			}
			if task.SessionID.String != bgFullSID {
				t.Errorf("session_id = %q, want captured %q", task.SessionID.String, bgFullSID)
			}
		})
	}
}

// TestCmdDoBgFlagConflicts: --here binds the current session without spawning.
func TestCmdDoBgFlagConflicts(t *testing.T) {
	for _, args := range [][]string{
		{"bgc", "--bg", "--here"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			setupFlowRoot(t)
			seedTask(t, "bgc")
			itermCount, _ := stubITerm(t)
			reg := "[]"
			c := stubBGCommand(t, &reg)
			if rc := cmdDo(args); rc != 2 {
				t.Fatalf("cmdDo(%q) rc=%d, want 2", args, rc)
			}
			if *itermCount != 0 || c.spawn != 0 {
				t.Errorf("spawned (tabs=%d bg=%d), want nothing", *itermCount, c.spawn)
			}
		})
	}
}

// TestCmdRunPlaybookRejectsTrailingArgs: `flow run playbook` delegates to
// flow do and had the same silent drop; leftovers are a usage error raised
// before the run-task row is created.
func TestCmdRunPlaybookRejectsTrailingArgs(t *testing.T) {
	setupFlowRoot(t)
	itermCount, _ := stubITerm(t)
	if rc := cmdRunPlaybook([]string{"nope", "--", "--bg"}); rc != 2 {
		t.Fatalf("rc=%d, want 2", rc)
	}
	if *itermCount != 0 {
		t.Errorf("terminal spawn count = %d, want 0", *itermCount)
	}
}

func TestAutoTakesPrecedenceOverBackground(t *testing.T) {
	for _, tc := range []struct {
		name string
		term string
		args []string
	}{
		{"ambient", "bg", []string{"bg-auto", "--auto"}},
		{"explicit", "", []string{"bg-auto", "--auto", "--bg"}},
		{"here", "", []string{"bg-auto", "--auto", "--here"}},
		{"here and bg", "", []string{"bg-auto", "--auto", "--here", "--bg"}},
		{"here and harness", "", []string{"--auto", "--harness", "codex", "bg-auto", "--here"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupFlowRoot(t)
			stubCodexProbe(t, "019ff4b1-6162-7263-974f-f5f1866ad0ff")
			t.Setenv("FLOW_TERM", tc.term)
			oldBG := spawner.BackgroundOverride
			spawner.BackgroundOverride = nil
			t.Cleanup(func() { spawner.BackgroundOverride = oldBG })
			seedTask(t, "bg-auto")
			tabs, _ := stubITerm(t)
			reg := "[]"
			bg := stubBGCommand(t, &reg)
			calls, slug, _, _, _ := stubAutoLauncher(t, 77)
			if rc := cmdDo(tc.args); rc != 0 {
				t.Fatalf("cmdDo(%q) rc=%d, want 0", tc.args, rc)
			}
			if *calls != 1 || *slug != "bg-auto" || *tabs != 0 || bg.spawn+bg.resume != 0 {
				t.Fatalf("auto=%d slug=%q tabs=%d bg=%d/%d", *calls, *slug, *tabs, bg.spawn, bg.resume)
			}
		})
	}
}
