package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDriverRulesInjectedForTaggedSessionStartAndDoHere(t *testing.T) {
	setupFlowRoot(t)
	t.Setenv("FLOW_AUTO_RUN", "")
	seedTask(t, "tagged")
	tagTask(t, "tagged", "driver")
	bindSession(t, "tagged", "sid-tagged")

	ctx := hookRun(t, `{"session_id":"sid-tagged","source":"compact"}`, cmdHookSessionStart)
	if !strings.Contains(ctx, "You own this task's outcome end to end.") {
		t.Fatalf("compact SessionStart must inject driver.md body, got:\n%s", ctx)
	}
	if strings.Contains(ctx, "Loaded on demand") {
		t.Fatalf("injected driver rules must omit the leading load-on-demand blockquote, got:\n%s", ctx)
	}

	// A normal task keeps the existing lightweight pointer without receiving
	// the driver reference body.
	seedTask(t, "plain")
	bindSession(t, "plain", "sid-plain")
	ctx = hookRun(t, `{"session_id":"sid-plain","source":"compact"}`, cmdHookSessionStart)
	if strings.Contains(ctx, "You own this task's outcome end to end.") {
		t.Fatalf("non-driver SessionStart must not inject driver.md body, got:\n%s", ctx)
	}

	// The bind-in-place path must provide the same body for a tagged driver.
	seedTaskAtCwd(t, "here-tagged")
	tagTask(t, "here-tagged", "driver")
	stubClaudeStatOK(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "f00ba111-2222-4333-8444-555555555555")
	stubITerm(t)
	var rc int
	out := captureStdout(t, func() { rc = cmdDo([]string{"here-tagged", "--here"}) })
	if rc != 0 {
		t.Fatalf("do --here rc=%d: %s", rc, out)
	}
	if !strings.Contains(out, "You own this task's outcome end to end.") {
		t.Fatalf("do --here must inject driver.md body, got:\n%s", out)
	}
}

// driverLine returns the one prompt-context line that addresses the driver;
// it fails when the driver is addressed more than once (duplicate reminders).
func driverLine(t *testing.T, ctx, slug string) string {
	t.Helper()
	marker := "You are the DRIVER for " + slug + "."
	if n := strings.Count(ctx, marker); n != 1 {
		t.Fatalf("want exactly one driver line, got %d:\n%s", n, ctx)
	}
	for _, line := range strings.Split(ctx, "\n") {
		if strings.Contains(line, marker) {
			return line
		}
	}
	return ""
}

func TestDriverFormatReminderEscalatesResetsAndReadsTranscript(t *testing.T) {
	setupFlowRoot(t)
	t.Setenv("FLOW_AUTO_RUN", "")
	seedTask(t, "format-driver")
	tagTask(t, "format-driver", "driver")
	bindSession(t, "format-driver", "sid-format")
	transcript := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(transcript, []byte(`{"type":"user","message":{"role":"user","content":"hello"}}`+"\n"+
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"No headings here"}]}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stop := func(payload string) {
		t.Helper()
		withHookStdin(t, payload, func() {
			if rc := cmdHookStop(nil); rc != 0 {
				t.Errorf("Stop rc=%d", rc)
			}
		})
		hookSessionID, hookPrompt, hookPromptKnown = "", "", false
	}
	for i := 1; i <= 4; i++ {
		payload, _ := json.Marshal(map[string]string{"session_id": "sid-format", "transcript_path": transcript})
		stop(string(payload))
		ctx := hookRun(t, upsPayload("sid-format", "continue"), cmdHookUserPromptSubmit)
		if i <= 3 && !strings.Contains(driverLine(t, ctx, "format-driver"), "Needs from you:") {
			t.Fatalf("miss %d should remind on next prompt, got:\n%s", i, ctx)
		}
		if i > 3 && strings.Contains(ctx, "end every reply") {
			t.Fatalf("miss %d should stop nagging, got:\n%s", i, ctx)
		}
	}

	// A compliant last assistant message resets the consecutive-miss count.
	stop(`{"session_id":"sid-format","last_assistant_message":"Needs from you: none\\nCurrently running: none"}`)
	stop(`{"session_id":"sid-format","last_assistant_message":"still missing headings"}`)
	ctx := hookRun(t, upsPayload("sid-format", "continue"), cmdHookUserPromptSubmit)
	if !strings.Contains(ctx, "Needs from you:") {
		t.Fatalf("a compliant reply must reset the counter so the next miss reminds, got:\n%s", ctx)
	}
}

func TestDriverPromptShowsAutoChildren(t *testing.T) {
	setupFlowRoot(t)
	t.Setenv("FLOW_AUTO_RUN", "")
	seedTask(t, "driver-parent")
	tagTask(t, "driver-parent", "driver")
	bindSession(t, "driver-parent", "sid-parent")
	seedTask(t, "live-child")
	started := time.Now().Add(-7 * time.Minute).Format(time.RFC3339)
	db := openFlowDB(t)
	if _, err := db.Exec(`UPDATE tasks SET parent_slug='driver-parent', harness='codex', auto_run_status='running', auto_run_pid=?, auto_run_started=? WHERE slug='live-child'`, os.Getpid(), started); err != nil {
		t.Fatal(err)
	}
	seedTask(t, "completed-child")
	if _, err := db.Exec(`UPDATE tasks SET parent_slug='driver-parent', harness='claude', auto_run_status='completed', auto_run_started=? WHERE slug='completed-child'`, started); err != nil {
		t.Fatal(err)
	}
	ctx := hookRun(t, upsPayload("sid-parent", "status"), cmdHookUserPromptSubmit)
	line := driverLine(t, ctx, "driver-parent")
	if strings.Count(ctx, "Currently running:") != 1 {
		t.Errorf("children must be listed once, on the driver line:\n%s", ctx)
	}
	for _, want := range []string{"Stay available", "Currently running:", "live-child", "codex", "running"} {
		if !strings.Contains(line, want) {
			t.Errorf("driver prompt context missing %q, got:\n%s", want, ctx)
		}
	}
	if strings.Contains(ctx, "completed-child") {
		t.Errorf("completed children should not stay in the running-status line:\n%s", ctx)
	}
}
