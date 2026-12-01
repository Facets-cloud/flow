package app

import (
	"encoding/json"
	"strings"
	"testing"

	"flow/internal/flowdb"
	"flow/internal/harness"
	"flow/internal/harness/antigravity"
)

// Antigravity (agy) sessions: harness registry, the hook protocol
// translation (camelCase payload in, injectSteps / continue out), the
// once-per-turn PreInvocation gate, the relaunch re-injection of the
// session-start context, and the foreground-inbox path.

const agySID = "39a7c242-acba-4090-a8a3-0ebf47071c8f"

func agyPayloadJSON(t *testing.T, fields map[string]any) string {
	t.Helper()
	m := map[string]any{"conversationId": agySID, "workspacePaths": []string{"/w"}, "cwd": "/w", "modelName": "auto"}
	for k, v := range fields {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// agyHookRun runs `flow hook <args>` with payload on stdin and returns
// its raw stdout.
func agyHookRun(t *testing.T, payload string, args ...string) (int, string) {
	t.Helper()
	var rc int
	var out string
	withHookStdin(t, payload, func() {
		out = captureStdout(t, func() { rc = cmdHook(args) })
	})
	hookSessionID, hookPrompt, hookPromptKnown = "", "", false
	agyPayload = nil
	return rc, out
}

// injected returns the systemMessage texts of an agy injectSteps answer.
func injected(t *testing.T, out string) string {
	t.Helper()
	var resp struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
		HookSpecificOutput any `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("hook output is not one JSON object: %q (%v)", out, err)
	}
	if resp.HookSpecificOutput != nil {
		t.Errorf("agy hook answered in Claude's shape: %s", out)
	}
	var parts []string
	for _, s := range resp.InjectSteps {
		parts = append(parts, s.SystemMessage.SystemMessage)
	}
	return strings.Join(parts, "\n")
}

func stubAgyPID(t *testing.T, pid int) {
	t.Helper()
	old := agyProcessID
	agyProcessID = func() int { return pid }
	t.Cleanup(func() { agyProcessID = old })
}

func seedAgyTask(t *testing.T, slug string) {
	t.Helper()
	db := openFlowDB(t)
	defer db.Close()
	mkBusTask(t, db, slug, agySID)
	if _, err := db.Exec(`UPDATE tasks SET harness='antigravity' WHERE slug=?`, slug); err != nil {
		t.Fatal(err)
	}
}

func TestHarnessByNameAntigravity(t *testing.T) {
	h, err := harnessByName("antigravity")
	if err != nil || h.Name() != harness.NameAntigravity {
		t.Fatalf("harnessByName(antigravity)=%v, %v", h, err)
	}
	if !strings.Contains(registeredHarnessNames(), "antigravity") {
		t.Errorf("registered names missing antigravity: %s", registeredHarnessNames())
	}
	if !harness.DefersCloseoutInAutoRun(h) {
		t.Error("antigravity must defer the close-out sweep in auto runs")
	}
}

func TestHarnessForSpawnPrefersAntigravityAmbient(t *testing.T) {
	setupFlowRoot(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", agySID)
	h, err := harnessForSpawn(nil)
	if err != nil || h.Name() != harness.NameAntigravity {
		t.Fatalf("harnessForSpawn=%v, %v; want antigravity", h, err)
	}
	if currentSessionID() != agySID {
		t.Errorf("currentSessionID=%q", currentSessionID())
	}
}

func TestAgySessionStartBoundInjectsSystemMessage(t *testing.T) {
	setupFlowRoot(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	seedAgyTask(t, "ag")
	stubAgyPID(t, 4242)
	rc, out := agyHookRun(t, agyPayloadJSON(t, map[string]any{"hookEventName": "SessionStart"}), "session-start")
	if rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	ctx := injected(t, out)
	for _, want := range []string{`flow execution session for task "ag"`, "Antigravity session", "do NOT arm an inbox listener", "BypassSandbox"} {
		if !strings.Contains(ctx, want) {
			t.Errorf("SessionStart missing %q:\n%s", want, ctx)
		}
	}
	if strings.Contains(ctx, "arm ONE inbox Monitor") {
		t.Errorf("agy SessionStart carries Monitor wording:\n%s", ctx)
	}
	// The SessionStart's process is recorded: that process's next prompt
	// is not a relaunch.
	if s, ok := readAgyState(agySID); !ok || s.PID != 4242 {
		t.Errorf("agy state after SessionStart = %+v, %v", s, ok)
	}
}

func TestAgySessionStartUnboundAmbientHint(t *testing.T) {
	setupFlowRoot(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	stubAgyPID(t, 0)
	_, out := agyHookRun(t, agyPayloadJSON(t, map[string]any{"hookEventName": "SessionStart"}), "session-start")
	if ctx := injected(t, out); !strings.Contains(ctx, "not bound to a flow task") || !strings.Contains(ctx, "BypassSandbox") {
		t.Errorf("unbound SessionStart:\n%s", ctx)
	}
}

func TestAgyPromptHookOncePerTurnAndRelaunchReload(t *testing.T) {
	setupFlowRoot(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	seedAgyTask(t, "ag")
	stubAgyPID(t, 100)
	turn := func(steps int, input string) map[string]any {
		return map[string]any{"hookEventName": "PreInvocation", "invocationNum": 0, "initialNumSteps": steps, "lastUserInput": input}
	}

	// First turn in a process flow never saw (a `flow do` spawn): the
	// anchor plus the session-start reload agy never sent.
	_, out := agyHookRun(t, agyPayloadJSON(t, turn(3, "hello")), "user-prompt-submit")
	ctx := injected(t, out)
	if !strings.Contains(ctx, `flow session → task "ag"`) || !strings.Contains(ctx, "re-load your task context") {
		t.Errorf("first turn:\n%s", ctx)
	}
	// Later model calls of the same turn: silent {}. Live agy (1.5.20)
	// reports initialNumSteps as the step count before EACH model call, so
	// it grows within a turn; invocationNum is what restarts at 0.
	for i, steps := range []int{6, 9, 12} {
		m := turn(steps, "hello")
		m["invocationNum"] = i + 1
		_, out = agyHookRun(t, agyPayloadJSON(t, m), "user-prompt-submit")
		if strings.TrimSpace(out) != "{}" {
			t.Errorf("same turn, invocation %d answered %q, want {}", i+1, out)
		}
	}
	// Next turn, same process: the anchor only.
	_, out = agyHookRun(t, agyPayloadJSON(t, turn(9, "next")), "user-prompt-submit")
	ctx = injected(t, out)
	if !strings.Contains(ctx, `flow session → task "ag"`) || strings.Contains(ctx, "re-load your task context") {
		t.Errorf("second turn:\n%s", ctx)
	}
	// Resumed in a new agy process: the reload comes back.
	stubAgyPID(t, 200)
	_, out = agyHookRun(t, agyPayloadJSON(t, turn(15, "resumed")), "user-prompt-submit")
	if ctx = injected(t, out); !strings.Contains(ctx, "re-load your task context") {
		t.Errorf("relaunch turn:\n%s", ctx)
	}
	db := openFlowDB(t)
	defer db.Close()
	st, _ := flowdb.GetSessionState(db, "ag")
	if st.State != flowdb.SessionBusy {
		t.Errorf("session state after a prompt = %q, want busy", st.State)
	}
}

func TestAgyPromptHookUnboundIsEmptyObject(t *testing.T) {
	setupFlowRoot(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	stubAgyPID(t, 7)
	rc, out := agyHookRun(t, agyPayloadJSON(t, map[string]any{"hookEventName": "PreInvocation", "lastUserInput": "hi"}), "user-prompt-submit")
	if rc != 0 || strings.TrimSpace(out) != "{}" {
		t.Errorf("unbound prompt hook rc=%d out=%q, want {}", rc, out)
	}
	rc, out = agyHookRun(t, agyPayloadJSON(t, map[string]any{"hookEventName": "PreInvocation"}), "pre-tool-use")
	if rc != 0 || strings.TrimSpace(out) != "{}" {
		t.Errorf("unbound pre-tool-use rc=%d out=%q, want {}", rc, out)
	}
}

func TestAgyStopTranslatesBlockToContinue(t *testing.T) {
	setupFlowRoot(t)
	// No hook running: Claude's shape.
	out := captureStdout(t, func() { emitStopBlock("go on") })
	if !strings.Contains(out, `"decision":"block"`) {
		t.Errorf("claude stop block = %q", out)
	}
	agyPayload = &agyHookPayload{ConversationID: agySID}
	t.Cleanup(func() { agyPayload = nil })
	out = captureStdout(t, func() { emitStopBlock("go on") })
	var resp map[string]string
	if err := json.Unmarshal([]byte(out), &resp); err != nil || resp["decision"] != "continue" || resp["reason"] != "go on" {
		t.Errorf("agy stop block = %q", out)
	}
	out = captureStdout(t, func() { emitHookContext("Stop", "nudge") })
	if err := json.Unmarshal([]byte(out), &resp); err != nil || resp["decision"] != "continue" || resp["reason"] != "nudge" {
		t.Errorf("agy stop context = %q", out)
	}
}

func TestAgyStopHookReadsContinuationAndAnswersJSON(t *testing.T) {
	setupFlowRoot(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	seedAgyTask(t, "ag")
	rc, out := agyHookRun(t, agyPayloadJSON(t, map[string]any{"hookEventName": "Stop", "continuationActive": true, "terminationReason": "NO_TOOL_CALL"}), "stop")
	if rc != 0 || strings.TrimSpace(out) != "{}" {
		t.Errorf("stop rc=%d out=%q, want {}", rc, out)
	}
	db := openFlowDB(t)
	defer db.Close()
	st, _ := flowdb.GetSessionState(db, "ag")
	if st.State != flowdb.SessionIdle {
		t.Errorf("session state after Stop = %q, want idle", st.State)
	}
}

func TestClaudePayloadIsNotTranslated(t *testing.T) {
	setupFlowRoot(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	t.Cleanup(func() {
		hookSessionID, hookPrompt, hookPromptKnown = "", "", false
		hookRawPayload, agyPayload = nil, nil
	})
	var p hookPayload
	withHookStdin(t, `{"session_id":"abc","conversationId":"`+agySID+`","hook_event_name":"Stop"}`, func() {
		p, _ = readHookPayload()
	})
	if hookIsAntigravity() || p.SessionID != "abc" {
		t.Errorf("a Claude payload was read as agy: %+v", p)
	}
	withHookStdin(t, agyPayloadJSON(t, map[string]any{"hookEventName": "Stop", "toolCall": map[string]string{"id": "t1"}, "lastUserInput": "x"}), func() {
		p, _ = readHookPayload()
	})
	if !hookIsAntigravity() || p.SessionID != agySID || p.ToolUseID != "t1" || p.Prompt != "x" || p.HookEventName != "" {
		t.Errorf("agy payload translated to %+v", p)
	}
	if mayHaveTwoCopies(p.SessionID, p) {
		t.Error("an agy hook must never take a duplicate-copy claim")
	}
	agyPayload = nil
}

func TestInboxPopWaitRefusedInAntigravity(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	mkBusTask(t, db, "ag", agySID)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", agySID)
	var rc int
	out := captureStdout(t, func() { rc = inboxPop([]string{"--wait", "--timeout", "1", "--json"}) })
	if rc != popExitNoListener || !strings.Contains(out, "Antigravity") {
		t.Fatalf("pop --wait in agy rc=%d out=%s", rc, out)
	}
	if !strings.Contains(parentListenerReminder(), "Antigravity parent") {
		t.Errorf("parent reminder: %s", parentListenerReminder())
	}
}

func TestAgySkillInstallWritesPluginHooks(t *testing.T) {
	setupFlowRoot(t)
	h := antigravity.New()
	installHooks(h, true)
	for ev, cmd := range map[string]string{
		"SessionStart":  hookCommand,
		"PreInvocation": userPromptSubmitHookCommand,
		"Stop":          stopHookCommand,
	} {
		if !antigravity.HookInstalled(ev, cmd) {
			t.Errorf("%s hook %q not installed", ev, cmd)
		}
	}
	if !antigravity.HookInstalled("PreInvocation", preToolUseHookCommand) {
		t.Error("pre-tool-use not on PreInvocation")
	}
	if n := migrateLegacyHooks(h, true); n == 0 {
		t.Error("uninstall removed nothing")
	}
	if antigravity.HookInstalled("Stop", stopHookCommand) {
		t.Error("stop hook survived uninstall")
	}
}

func TestFlowSkillHowNamesAntigravityPath(t *testing.T) {
	setupFlowRoot(t)
	if s := flowSkillHow(); !strings.Contains(s, "Antigravity: ") || !strings.Contains(s, ".gemini/config/skills/flow/SKILL.md") {
		t.Errorf("flowSkillHow = %q", s)
	}
}
