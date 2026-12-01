package app

import (
	"strings"
	"testing"

	"flow/internal/flowdb"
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

// TestCmdDoBgFlagConflicts: --bg spawns its own background session, so it
// can't combine with --auto (a different detached shape) or --here (binds
// the current session).
func TestCmdDoBgFlagConflicts(t *testing.T) {
	for _, args := range [][]string{
		{"bgc", "--bg", "--auto"},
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
