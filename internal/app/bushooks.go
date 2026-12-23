package app

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"flow/internal/flowdb"
	"flow/internal/harness"
)

// Message-bus hook handlers. PreToolUse and Stop deliver inline task
// mail, using the hook record to avoid repeat surfaces. UserPromptSubmit
// confirms inline pushes that reach the session as a prompt. Human mail
// retains its separate seen-on-human-input handling.
//
// Hook code must never fail loud — errors degrade to silence.

// inboxMonitorLoop is THE listener recipe: it backs off 5s when pop fails
// (a binary swap, a locked DB) instead of respawning flow in a hot loop,
// and exits when pop reports the bound task closed (exit 3).
const inboxMonitorLoop = "while true; do flow inbox pop --wait --timeout 300 --json; rc=$?; " +
	"[ $rc -eq 3 ] && break; [ $rc -ne 0 ] && sleep 5; done"

const inlineMailRule = "Act on inline mail directly. If a flow-bus notice asks you to pop, run " +
	"`flow inbox pop` in the foreground (one-shot, never --wait) until empty and act on each message. "

// Auto runs cannot read a background listener's output before it acks mail.
const autoRunNoListenerRule = " flow-bus, auto run: do NOT arm an inbox listener — no Monitor, " +
	"no background `flow inbox pop --wait`, no `flow watch`; flow refuses `pop --wait` here. " +
	"Report with `flow message` and never wait for a reply. " + inlineMailRule

const codexNoListenerRule = " flow-bus, Codex session: do NOT arm an inbox listener — Codex has no " +
	"Monitor and kills background shell jobs when the command returns, so a background " +
	"`flow inbox pop --wait` would ack your mail unseen (flow refuses `pop --wait` here). Mail " +
	"reaches you as flow-bus notices before your tool calls, at turn end, or as a queued prompt. " +
	inlineMailRule + "Subscribe to what this task depends on: `flow watch <task-or-project-slug>` " +
	"(tasks you create from this session are watched automatically)."

// codexSandboxRule rides along with codexNoListenerRule. A regular Codex
// session runs in the workspace-write sandbox, where flow.db is read-only
// and local sockets are blocked. flow skill install writes an exec-policy
// allow-list ($CODEX_HOME/rules/flow.rules) for flow's bus and read
// commands, but Codex only matches a bare top-level command against it.
const codexSandboxRule = " flow in Codex's sandbox: run flow commands BARE — no `VAR=… flow`, no " +
	"`cd … && flow`, no wrapper scripts — or they stay sandboxed and fail with \"readonly database\". " +
	"flow message/inbox/broadcast/watch/show/list/transcript run without a prompt; other flow " +
	"commands need approval: run them with escalated permissions so the user gets Codex's prompt."

// wakeNoListenerRule replaces the Monitor discipline in an interactive
// Claude session while harness wake is on: flow pushes a notice into the
// session itself (socket, or the asyncRewake fallback), so a listener
// would only re-arm every 30 minutes for nothing.
const wakeNoListenerRule = " flow-bus: mail reaches you automatically — don't arm a listener (no Monitor, " +
	"no background `flow inbox pop --wait`). " + inlineMailRule + "Subscribe to what this task depends on: " +
	"`flow watch <task-or-project-slug>` (tasks you create from this session are watched automatically)."

// prx and Antigravity cannot stream the output of background listeners.
const prxNoListenerRule = " flow-bus, prx session: do NOT arm an inbox listener (no `monitor`, no " +
	"background `flow inbox pop --wait`; flow refuses `pop --wait` here). Mail reaches you as flow-bus " +
	"notices before your tool calls. " + inlineMailRule + "Subscribe to what this task depends on: " +
	"`flow watch <task-or-project-slug>` (tasks you create from this session are watched automatically)."

const agyNoListenerRule = " flow-bus, Antigravity session: do NOT arm an inbox listener (no background " +
	"`flow inbox pop --wait`; flow refuses `pop --wait` here). Mail reaches you as flow-bus notices between " +
	"your steps and at turn end. " + inlineMailRule + "Subscribe to what this task depends on: " +
	"`flow watch <task-or-project-slug>` (tasks you create from this session are watched automatically)."

// sessionHarness names the harness the current session runs under: the
// bound task's pin, else the ambient harness of this process (a tool
// shell exports its session env var). Hooks see only the pin: Codex and
// prx export their session id to tool shells, never to hook processes.
// "" when neither is known.
func sessionHarness(bound *flowdb.Task) harness.Name {
	if bound != nil && bound.Harness.Valid && bound.Harness.String != "" {
		return harness.Name(bound.Harness.String)
	}
	if h := ambientHarness(); h != nil {
		return h.Name()
	}
	return ""
}

// foregroundInboxHarness reports whether the session's harness can't host
// flow's streaming inbox listener (Codex, prx), so mail is popped in the
// foreground on flow-bus notices.
func foregroundInboxHarness(bound *flowdb.Task) bool {
	switch sessionHarness(bound) {
	case harness.NameCodex, harness.NamePrx, harness.NameAntigravity:
		return true
	}
	return false
}

// isCodexSession reports whether the current session runs under Codex
// (the bound task's pin, else this process's ambient harness).
func isCodexSession(bound *flowdb.Task) bool {
	return sessionHarness(bound) == harness.NameCodex
}

// noListenerSession reports whether the session must pop its inbox in
// the foreground instead of relying on a listener: a headless auto run,
// any Codex, prx or Antigravity session, or any session while harness wake is on.
func noListenerSession(bound *flowdb.Task) bool {
	return isAutoRunSession(bound) || foregroundInboxHarness(bound) || wakeActive()
}

// busSessionStartContext returns extra SessionStart context (may be "").
func busSessionStartContext() string {
	db, err := openBusDB()
	if err != nil {
		return ""
	}
	defer db.Close()
	s := currentBusSender()

	var b strings.Builder
	b.WriteString(surfaceHumanMail(db, s.SessionID))
	if s.TaskSlug != "" {
		if suppressesAutoWake(db, s.TaskSlug) {
			b.WriteString(" flow-bus: automatic wake is disabled for this task. Its mail stays unread until consumed explicitly. Do not arm an inbox listener.")
			if t, _ := flowdb.GetTask(db, s.TaskSlug); sessionHarness(t) == harness.NameCodex {
				b.WriteString(codexSandboxRule)
			}
			return b.String()
		}
		if !inlineWakeEnabled() {
			b.WriteString(pendingTaskNotice(db, s.TaskSlug))
		}
		t, _ := flowdb.GetTask(db, s.TaskSlug)
		if isAutoRunSession(t) {
			b.WriteString(autoRunNoListenerRule)
			return b.String()
		}
		switch sessionHarness(t) {
		case harness.NameCodex:
			b.WriteString(codexNoListenerRule)
			b.WriteString(codexSandboxRule)
			return b.String()
		case harness.NamePrx:
			b.WriteString(prxNoListenerRule)
			return b.String()
		case harness.NameAntigravity:
			b.WriteString(agyNoListenerRule)
			return b.String()
		}
		if wakeActive() {
			b.WriteString(wakeNoListenerRule)
			return b.String()
		}
		b.WriteString(" flow-bus listener discipline: arm ONE inbox Monitor NOW (Monitor may be a " +
			"deferred tool: load it first with ToolSearch \"select:Monitor\"). The loop is " +
			"required (Monitor streams stdout lines as events): " +
			"Monitor(description: \"flow inbox\", timeout_ms: 1800000, command: '" + inboxMonitorLoop +
			"'). Every message then " +
			"wakes you as an event (--json is silent on timeouts). timeout_ms is required and " +
			"capped at 1800000: when the Monitor expires you get a notice, re-arm it immediately " +
			"with the same call. Only if Monitor is unavailable, fall back to a background Bash " +
			"`flow inbox pop --wait` and re-arm it after every wake. Also subscribe to what this " +
			"task depends on: `flow watch <task-or-project-slug>` for anything you are waiting on, " +
			"or coordinating with (tasks you create from this session are watched automatically). " +
			"Children you spawn report via flow message, and only an armed Monitor hears them.")
	}
	return b.String()
}

// busPromptSubmitContext returns extra UserPromptSubmit context (may be "").
func busPromptSubmitContext() string {
	db, err := openBusDB()
	if err != nil {
		return ""
	}
	defer db.Close()
	s := currentBusSender()

	var b strings.Builder
	// Only a prompt the human actually typed counts: it marks the human
	// mail a hook previously surfaced in this session seen, and answers
	// this session's own outbound asks. Injected prompts (--with, auto
	// runs, owner ticks, /loop, wakeups, flow bootstraps) do neither.
	if s.SessionID != "" && currentPromptIsHuman() {
		if ids, err := flowdb.TakeHumanSurfaced(db, s.SessionID); err == nil {
			_, _ = flowdb.MarkSeen(db, ids, s.consumer("prompt"))
		}
		acked, _ := flowdb.AckHumanMessagesFromSession(db, s.SessionID, busUser, s.consumer("prompt"))
		for _, m := range acked {
			b.WriteString(fmt.Sprintf(
				" flow-bus: the user has just returned — your message [%s] (%q) was answered after %s. "+
					"Factor the elapsed time in; re-verify stale state after long waits.",
				m.ID, m.Body, fmtBusWait(m.WaitedS)))
		}
	}
	_, wakeKind, isWake := strings.Cut(hookPrompt, harness.WakeMarker)
	if s.TaskSlug != "" && !strings.HasPrefix(wakeKind, explicitWakeKind) && !suppressesAutoWake(db, s.TaskSlug) {
		switch {
		case strings.HasPrefix(wakeKind, wakeInlineKind):
			ackWakePrompt(db, s.TaskSlug, s.SessionID, hookPrompt)
		case !inlineWakeEnabled() && isWake:
			_, _ = flowdb.ClaimUnsurfaced(db, s.TaskSlug)
		case !inlineWakeEnabled():
			b.WriteString(pendingTaskNotice(db, s.TaskSlug))
		}
	}
	return b.String()
}

// emitBusPreToolUseContext delivers unread mail in the next tool context.
// It surfaces UNREAD inbox mail of any kind — directed messages AND
// broadcasts — that arrived since it last announced, so a mid-turn item
// ("stop, don't do X") reaches the agent BEFORE it runs the tool that
// item might change or cancel.
func emitBusPreToolUseContext(emit func(string) int) int {
	db, err := openBusDB()
	if err != nil {
		return emit("")
	}
	defer db.Close()
	s := currentBusSender()
	if s.TaskSlug == "" {
		return emit("")
	}
	// A tool is about to run: the session is mid-turn (busy). This also
	// covers turns that start without a UserPromptSubmit (a pushed wake).
	_ = flowdb.TouchSessionActivity(db, s.TaskSlug, time.Now())
	if suppressesAutoWake(db, s.TaskSlug) {
		return emit("")
	}
	if inlineWakeEnabled() {
		batch := claimHookWake(db, s.TaskSlug)
		if len(batch.rows) == 0 {
			return emit("")
		}
		rc := emit(batch.notice())
		if rc == 0 {
			batch.ack(db, s.TaskSlug, s.SessionID)
		}
		return rc
	}
	// Atomic claim in the HOOK record: rows no hook path showed yet. A
	// wake push does not count — it may have been swallowed.
	msgs, err := flowdb.ClaimUnsurfaced(db, s.TaskSlug)
	if err != nil || len(msgs) == 0 {
		return emit("")
	}
	// Prefer urgent: stable-partition urgent to the front (queryBusMsgs
	// already ordered oldest-first within each group) so the lead excerpt
	// and count lead with the blocking message.
	sort.SliceStable(msgs, func(i, j int) bool {
		return msgs[i].Urgent && !msgs[j].Urgent
	})
	urgent := 0
	for _, m := range msgs {
		if m.Urgent {
			urgent++
		}
	}

	// A session without a Monitor (auto run, Codex, harness wake on) pops
	// in the foreground itself, so don't point it at a Monitor.
	how := " (or your armed Monitor loop delivers it)"
	if t, _ := flowdb.GetTask(db, s.TaskSlug); noListenerSession(t) {
		how = " in the foreground now (one-shot, not --wait) and act on it"
	}
	lead := msgs[0]
	subject := "A new message"
	if len(msgs) > 1 {
		subject = fmt.Sprintf("%d new messages", len(msgs))
	}
	urgentNote := ""
	if urgent > 0 {
		urgentNote = fmt.Sprintf(" (%d URGENT)", urgent)
	}
	return emit(fmt.Sprintf(
		" flow-bus: %s%s just landed in this session's inbox — it may change or cancel the "+
			"action you're about to take. Top: [%s] %q. Read it BEFORE proceeding: "+
			"`flow inbox pop`%s. Inform-only — you have "+
			"NOT consumed it; this notice will not repeat for these message(s).",
		subject, urgentNote, lead.ID, busSnippet(lead.Body), how))
}

// humanSurfaceMax caps how many human-mail items a notice shows inline.
const humanSurfaceMax = 3

// humanPendingNotice renders the inform-only "the USER has mail" line
// ("" when their queue is empty), plus the ids it showed inline.
func humanPendingNotice(db *sql.DB) string {
	n, _ := humanMailNotice(db)
	return n
}

func humanMailNotice(db *sql.DB) (string, []string) {
	asks, fyi, err := flowdb.HumanUnreadCounts(db, busUser)
	if err != nil || asks+fyi == 0 {
		return "", nil
	}
	rows, _ := flowdb.UnreadForHuman(db, busUser)
	sort.SliceStable(rows, func(i, j int) bool { // asks before FYI
		return rows[i].Kind == "message" && rows[j].Kind != "message"
	})
	var items, ids []string
	for _, m := range rows {
		if len(items) == humanSurfaceMax {
			break
		}
		items = append(items, fmt.Sprintf("[%s] from %s: %s", m.ID, busFrom(m), busSnippet(m.Body)))
		ids = append(ids, m.ID)
	}
	return fmt.Sprintf(
		" flow-bus: unread mail for the USER: %d ask(s) await you · %d FYI — tell them at the "+
			"start of your reply: %s. They read them with `flow inbox --as user` (never consume these yourself).",
		asks, fyi, strings.Join(items, "; ")), ids
}

// surfaceHumanMail renders the human-mail notice for a SessionStart and,
// in an interactive session, records the ids it showed so the NEXT
// human-typed prompt in that session marks them seen. Recording (not
// marking) here keeps the surfacing invocation itself from counting.
func surfaceHumanMail(db *sql.DB, sessionID string) string {
	notice, ids := humanMailNotice(db)
	if interactiveSession() {
		_ = flowdb.RecordHumanSurfaced(db, sessionID, ids)
	}
	return notice
}

// busHumanPendingNotice is the standalone variant for the unbound
// SessionStart path (opens its own DB handle; silent on any error).
func busHumanPendingNotice() string {
	db, err := openBusDB()
	if err != nil {
		return ""
	}
	defer db.Close()
	return surfaceHumanMail(db, currentSessionID())
}

// pendingTaskNotice renders an inform-only pending-count line for a
// task's inbox ("" when empty). It reads counts only — never delivers.
func pendingTaskNotice(db *sql.DB, slug string) string {
	n, err := flowdb.PendingCountForTask(db, slug)
	if err != nil || n == 0 {
		return ""
	}
	// This notice announces the whole pending set: record it so
	// PreToolUse and the Stop check do not announce the same rows again.
	_, _ = flowdb.ClaimUnsurfaced(db, slug)
	how := " now (or your armed Monitor loop will deliver them)."
	if t, _ := flowdb.GetTask(db, slug); noListenerSession(t) {
		how = " in the foreground now (one-shot, not --wait), repeat until empty, and act on them."
	}
	return fmt.Sprintf(" flow-bus: %d pending message(s) in this session's inbox — consume with "+
		"`flow inbox pop`%s", n, how)
}

// nudgeBackoffFor returns the cooldown before the next broadcast-nudge
// is allowed, given how many consecutive nudges went unanswered: 30m,
// 1h, 2h, capped at 4h. A broadcast resets the counter.
func nudgeBackoffFor(attempts int) time.Duration {
	d := 30 * time.Minute
	for i := 1; i < attempts && d < 4*time.Hour; i++ {
		d *= 2
	}
	if d > 4*time.Hour {
		d = 4 * time.Hour
	}
	return d
}

// cmdHookStop fires when a turn ends. Two jobs, in order:
//
//  1. Record the session idle (every session, auto runs included). Wake
//     catch (harness wake on, not an auto run): THEN claim (HOOK record) any mail no hook showed — mail that
//     landed after the turn's last tool call, when a sender's wake saw
//     the session busy, or whose push was swallowed. If the claim wins anything,
//     block the stop with the notice so the turn continues and pops it
//     (the session stays busy). Setting idle before claiming closes the
//     race with a concurrent sender, which inserts before reading the
//     state: one of the two always sees the row, and the atomic claim
//     lets only one announce it. The claim also bounds the loop, so it
//     runs even on a hook-driven continuation (stop_hook_active): every
//     block needs mail nobody announced yet.
//  2. Broadcast nudge: watchers exist, no broadcast in 30m, backoff
//     elapsed. Never on a continuation — Claude Code and Codex re-invoke
//     the hook with stop_hook_active=true and force-end after too many
//     blocks, so a nudge there would loop.
func cmdHookStop(args []string) int {
	fs := flagSet("hook stop")
	src := hookSrcFlag(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	// A missing or malformed payload: when in doubt, don't block.
	p, ok := readHookPayload()
	if !ok || p.AgentID != "" || hookLoses("stop", *src, p) {
		return 0
	}
	// The turn ends only if this hook lets it: a block (stop block / agy
	// continue) keeps the turn running, so turn-end is recorded on every
	// other path and never on a block.
	blocked := false
	defer func() {
		if !blocked {
			recordHarnessEvent(evTurnEnd, p)
		}
	}()
	db, err := openBusDB()
	if err != nil {
		return 0
	}
	defer db.Close()
	t := lookupBoundTask()
	if t == nil {
		return 0
	}
	slug := t.Slug
	// The turn is over for every session, auto runs included: an auto run
	// left "busy" (PreToolUse marks it) stays busy forever, because nothing
	// else ever ends its turn. The wake catch below stays interactive-only.
	_ = flowdb.SetSessionState(db, slug, flowdb.SessionIdle, time.Now())
	if !isAutoRunSession(t) {
		autoWake := wakeActive() && !suppressesAutoWake(db, slug)
		if autoWake && inlineWakeEnabled() {
			batch := claimHookWake(db, slug)
			if len(batch.rows) > 0 {
				rc := emitStopBlock(batch.notice())
				if rc == 0 {
					batch.ack(db, slug, t.SessionID.String)
					_ = flowdb.SetSessionState(db, slug, flowdb.SessionBusy, time.Now())
					blocked = true
				}
				return rc
			}
		} else if autoWake {
			if won, _ := flowdb.ClaimUnsurfaced(db, slug); len(won) > 0 {
				_ = flowdb.SetSessionState(db, slug, flowdb.SessionBusy, time.Now())
				n, _ := flowdb.PendingCountForTask(db, slug)
				if n < len(won) {
					n = len(won)
				}
				blocked = true
				return emitStopBlock(wakeNotice(n))
			}
		}
	}
	if p.StopHookActive {
		return 0
	}
	// A headless auto run reports through its prompt's one reporting rule
	// (parent inbox / human at done-blocked); a broadcast nudge on top
	// would deliver its progress to the parent twice (it auto-watches).
	if os.Getenv(autoRunEnvVar) != "" {
		return 0
	}
	nudge := stopBroadcastNudge(db, slug)
	if nudge == "" {
		return 0
	}
	if t.Harness.Valid && t.Harness.String == string(harness.NameCodex) {
		blocked = true
		return emitStopBlock(strings.TrimSpace(nudge))
	}
	return emitHookContext("Stop", strings.TrimSpace(nudge))
}

// emitStopBlock continues the turn with reason as the next prompt:
// {"decision":"block","reason":...} (agy: "continue"). Both Claude and
// Codex accept it; for Codex
// it is the only way Stop text reaches the agent (its Stop output schema
// is closed and has no hookSpecificOutput).
func emitStopBlock(reason string) int {
	if hookIsAntigravity() {
		// agy's word for "keep going" is continue; reason is injected.
		return writeHookJSON(map[string]any{"decision": "continue", "reason": reason})
	}
	hookWrote = true
	out := map[string]any{"decision": "block", "reason": reason}
	if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
		fmt.Fprintf(os.Stderr, "error: encode hook json: %v\n", err)
		return 1
	}
	return 0
}

// stopBroadcastNudge returns the watcher broadcast-nudge context (""
// when any gate says stay quiet): watchers exist, no broadcast in 30m,
// and the declined-nudge backoff has elapsed.
func stopBroadcastNudge(db *sql.DB, slug string) string {
	t, err := flowdb.GetTask(db, slug)
	if err != nil || t == nil {
		return ""
	}
	watchers, err := flowdb.WatchersOf(db, taskTopics(t))
	if err != nil || len(watchers) == 0 {
		return "" // no audience — a nudge would be noise
	}
	last, _ := flowdb.LastBroadcastAt(db, slug)
	if last != "" {
		if ts, err := time.Parse(time.RFC3339, last); err == nil && time.Since(ts) < 30*time.Minute {
			return "" // broadcast recently — stay quiet
		}
	}
	// Declined-nudge backoff: ask again only after 30m·2^(declines-1),
	// capped at 4h. The agent's judgment stands in between; a broadcast
	// resets the cycle.
	if nudgedAt, attempts, _ := flowdb.GetNudgeState(db, slug); nudgedAt != "" {
		if ts, err := time.Parse(time.RFC3339, nudgedAt); err == nil &&
			time.Since(ts) < nudgeBackoffFor(attempts) {
			return ""
		}
	}
	_ = flowdb.RecordNudge(db, slug)
	return fmt.Sprintf(
		"flow-bus: %d watcher(s) follow this task and your last broadcast is %s. If this turn "+
			"completed meaningful work, broadcast a one-liner now: flow broadcast \"<what changed>\". "+
			"Skip if nothing notable happened. End the turn without telling the user whether you sent or skipped a broadcast.",
		len(watchers), lastPostDesc(last))
}

func lastPostDesc(last string) string {
	if last == "" {
		return "(none yet)"
	}
	return busAge(last, time.Now()) + " old"
}
