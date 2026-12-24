package app

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func driverTool(t *testing.T, id, name, command, agent string) string {
	t.Helper()
	payload, err := json.Marshal(hookPayload{
		SessionID: "sid-nudge", HookEventName: "PreToolUse", ToolUseID: id,
		ToolName: name, AgentID: agent,
		ToolInput: json.RawMessage(fmt.Sprintf(`{"command":%q}`, command)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return hookRun(t, string(payload), cmdHookPreToolUse)
}

func TestDriverNudgeTurnBoundaries(t *testing.T) {
	setupFlowRoot(t)
	mkBusTask(t, openFlowDB(t), "nudge", "sid-nudge")
	stubWaker(t, &fakeWaker{live: false})
	prompt := upsPayload("sid-nudge", "continue")
	read := func(i int) string { return driverTool(t, fmt.Sprint(i), "Read", "", "") }
	for _, reset := range []struct {
		payload string
		hook    func([]string) int
	}{
		{prompt, cmdHookUserPromptSubmit},
		{`{"session_id":"sid-nudge","hook_event_name":"Stop"}`, cmdHookStop},
		{prompt, cmdHookUserPromptSubmit},
	} {
		hookRun(t, reset.payload, reset.hook)
		for i := 1; i <= 9; i++ {
			want := ""
			if i == 8 {
				want = "You are a driver."
			}
			if got := read(i); got != want {
				t.Errorf("call %d got %q, want %q", i, got, want)
			}
			if i == 4 {
				sendTo(t, "nudge", "continue after this mail")
				out := stopHookPayload(t, `{"session_id":"sid-nudge","hook_event_name":"Stop"}`)
				if !strings.Contains(out, `"decision":"block"`) || !strings.Contains(out, "continue after this mail") {
					t.Fatalf("Stop did not continue the turn with mail: %s", out)
				}
				hookRun(t, `{"session_id":"sid-nudge","source":"compact"}`, cmdHookSessionStart)
				if got := read(i); got != "" {
					t.Errorf("duplicate tool call got %q", got)
				}
			}
		}
	}
}

func TestDriverNudgeCountsWorkAndSkipsHandoffs(t *testing.T) {
	setupFlowRoot(t)
	mkBusTask(t, openFlowDB(t), "nudge", "sid-nudge")
	for _, tc := range []struct {
		tool, command string
	}{
		{"Skill", ""}, {"AskUserQuestion", ""}, {"Bash", "flow inbox pop"},
		{"Bash", "flow status"}, {"Bash", "flow do --here nudge"},
		{"Bash", `flow do "--here" nudge`}, {"Bash", `flow do '--here' nudge`},
	} {
		if got := driverTool(t, tc.tool+tc.command, tc.tool, tc.command, ""); got != "" {
			t.Errorf("%s got %q", tc.tool, got)
		}
	}
	for i, name := range []string{"Read", "Grep", "Glob", "Edit", "Write", "Bash", "mcp__service__search", "WebFetch"} {
		want := ""
		if i == 7 {
			want = "You are a driver."
		}
		if got := driverTool(t, fmt.Sprint(i), name, "git status", ""); got != want {
			t.Errorf("%s got %q, want %q", name, got, want)
		}
	}
	// Parallel hooks still claim exactly one reminder slot, and retries
	// for the same IDs do not consume extra slots.
	path := filepath.Join(t.TempDir(), "parallel.turn")
	results := make(chan bool, 16)
	for i := range 16 {
		go func(id int) { results <- recordDriverWork(path, fmt.Sprint(id), false) }(i % 8)
	}
	reminders := 0
	for range 16 {
		if <-results {
			reminders++
		}
	}
	if reminders != 1 {
		t.Errorf("parallel hooks returned %d reminders, want 1", reminders)
	}
	for _, launch := range []struct{ tool, cmd string }{
		{"Bash", "cd /tmp && /usr/local/bin/flow auto child"}, {"Bash", "flow do --auto child"}, {"Agent", ""},
		{"Bash", `flow do --auto "--here" child`}, {"Bash", `flow do '--here' --auto child`},
	} {
		hookRun(t, upsPayload("sid-nudge", "continue"), cmdHookUserPromptSubmit)
		driverTool(t, "launch", launch.tool, launch.cmd, "")
		for i := range 9 {
			if got := driverTool(t, fmt.Sprint(i), "Read", "", ""); got != "" {
				t.Errorf("call %d after %v got %q", i, launch, got)
			}
		}
	}
}

func TestDriverNudgeSkipsUnattendedAndOtherHarnesses(t *testing.T) {
	for _, mode := range []string{"unbound", "auto", "playbook", "helper", "codex"} {
		t.Run(mode, func(t *testing.T) {
			setupFlowRoot(t)
			db := openFlowDB(t)
			if mode != "unbound" {
				mkBusTask(t, db, "nudge", "sid-nudge")
			}
			agent := ""
			switch mode {
			case "auto":
				t.Setenv(autoRunEnvVar, "nudge")
			case "playbook":
				if _, err := db.Exec(`UPDATE tasks SET kind='playbook_run' WHERE slug='nudge'`); err != nil {
					t.Fatal(err)
				}
			case "helper":
				agent = "subagent"
			case "codex":
				if _, err := db.Exec(`UPDATE tasks SET harness='codex' WHERE slug='nudge'`); err != nil {
					t.Fatal(err)
				}
			}
			for i := range 9 {
				if got := driverTool(t, fmt.Sprint(i), "Read", "", agent); got != "" {
					t.Errorf("call %d got %q", i, got)
				}
			}
		})
	}
}
