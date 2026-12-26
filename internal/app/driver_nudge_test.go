package app

import (
	"fmt"
	"testing"
)

func TestDriverNudgeOnEveryToolCall(t *testing.T) {
	setupFlowRoot(t)
	mkBusTask(t, openFlowDB(t), "nudge", "sid-nudge")

	const want = "PS: You are a driver and you made a tool call."
	tools := []string{"Read", "Bash", "Skill", "AskUserQuestion", "Agent", "mcp__service__search", "Read"}
	for i, name := range tools {
		payload := fmt.Sprintf(`{"session_id":"sid-nudge","hook_event_name":"PreToolUse","tool_name":%q,"tool_use_id":"call-%d"}`, name, i)
		if got := hookRun(t, payload, cmdHookPreToolUse); got != want {
			t.Errorf("call %d (%s) got %q, want %q", i+1, name, got, want)
		}
	}
}

func TestDriverNudgeSkipsOtherSessions(t *testing.T) {
	for _, mode := range []string{"unbound", "auto", "headless", "playbook", "subagent", "codex"} {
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
			case "headless":
				t.Setenv("CLAUDE_CODE_ENTRYPOINT", "sdk-cli")
			case "playbook":
				if _, err := db.Exec(`UPDATE tasks SET kind='playbook_run' WHERE slug='nudge'`); err != nil {
					t.Fatal(err)
				}
			case "subagent":
				agent = "subagent"
			case "codex":
				if _, err := db.Exec(`UPDATE tasks SET harness='codex' WHERE slug='nudge'`); err != nil {
					t.Fatal(err)
				}
			}
			payload := fmt.Sprintf(`{"session_id":"sid-nudge","hook_event_name":"PreToolUse","tool_name":"Read","tool_use_id":"call-1","agent_id":%q}`, agent)
			if got := hookRun(t, payload, cmdHookPreToolUse); got != "" {
				t.Errorf("got unexpected context %q", got)
			}
		})
	}
}
