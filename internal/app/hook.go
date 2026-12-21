package app

import (
	"encoding/json"
	"flow/internal/flowdb"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// cmdHook dispatches `flow hook <subcommand>`. Two subcommands:
//
//   - session-start: wired as a Claude Code SessionStart hook so that
//     every session start (fresh spawn AND resume) re-injects the
//     "load your task context" instruction. Without it, resumed
//     sessions never re-read briefs and updates that may have been
//     edited since the previous session.
//
//   - user-prompt-submit: wired as a Claude Code UserPromptSubmit hook.
//     In bound sessions it injects a tiny per-prompt anchor that re-runs
//     the skill's drift (§4.11) and close-out (§4.7) checks; unbound
//     sessions are a no-op.
//
//   - pre-tool-use: wired as a Claude Code PreToolUse hook. In bound
//     sessions it delta-gates the inbox and surfaces a just-arrived
//     directed message before the tool runs (so a mid-turn "stop" lands
//     in time); inform-only, announced once per message. Everything else
//     (unbound, nothing new) is a no-op.
func cmdHook(args []string) int {
	// Hook output lands in the harness: keep migrator notices out of it.
	// The ones the user must see (failed backup, demoted tasks) are saved
	// instead and shown by session start or the next interactive command.
	flowdb.Warnings = io.Discard
	flowdb.DeferNotices = true
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "error: hook requires a subcommand (session-start|user-prompt-submit|pre-tool-use|post-tool-use|stop|stop-failure)")
		return 2
	}
	sub, rest := args[0], args[1:]
	hookWrote = false
	rc := dispatchHook(sub, rest)
	// agy reads a JSON object from every hook's stdout: a silent no-op
	// still answers {}.
	if hookIsAntigravity() && !hookWrote && rc == 0 {
		fmt.Println("{}")
	}
	return rc
}

func dispatchHook(sub string, rest []string) int {
	switch sub {
	case "session-start":
		return cmdHookSessionStart(rest)
	case "user-prompt-submit":
		return cmdHookUserPromptSubmit(rest)
	case "pre-tool-use":
		return cmdHookPreToolUse(rest)
	case "post-tool-use":
		// Records tool-end for the harness event log only (per-tool-call
		// bus delivery stays retired in favor of the listener discipline).
		return cmdHookPostToolUse(rest)
	case "stop":
		return cmdHookStop(rest)
	case "stop-failure":
		return cmdHookStopFailure(rest)
	default:
		fmt.Fprintf(os.Stderr, "error: unknown hook subcommand %q\n", sub)
		return 2
	}
}

// hookSessionID is the session id from the running hook's stdin payload
// ("" outside a hook). currentSessionID prefers it over the env var.
var hookSessionID string

// hookPrompt is the prompt text from a UserPromptSubmit payload;
// hookPromptKnown is true only when a payload was actually decoded.
// isHumanPrompt reads them.
var (
	hookPrompt      string
	hookPromptKnown bool
)

// hookPayload is the subset of the JSON that Claude Code and Codex write to
// a hook's stdin that flow reads.
type hookPayload struct {
	SessionID      string          `json:"session_id"`
	AgentID        string          `json:"agent_id"`
	Source         string          `json:"source"`
	StopHookActive bool            `json:"stop_hook_active"`
	Prompt         string          `json:"prompt"`
	HookEventName  string          `json:"hook_event_name"`
	PromptID       string          `json:"prompt_id"`
	ToolUseID      string          `json:"tool_use_id"`
	ToolName       string          `json:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	// Error and LastAssistantMessage come with Claude's StopFailure (a
	// turn ended by an API error instead of Stop).
	Error                string `json:"error"`
	LastAssistantMessage string `json:"last_assistant_message"`
}

// hookRawPayload is the hook's raw stdin bytes (nil outside a hook). The
// duplicate-copy claim (hookguard.go) hashes it.
var hookRawPayload []byte

// readHookPayload decodes the hook's stdin payload and records its
// session_id for currentSessionID. Codex exports $CODEX_THREAD_ID only to
// tool shells, never to hook processes, so without this every Codex hook
// saw an unbound session. ok=false when stdin is a terminal or holds no
// JSON object; hookSessionID is then "" and the env var applies.
func readHookPayload() (p hookPayload, ok bool) {
	hookSessionID, hookPrompt, hookPromptKnown = "", "", false
	agyPayload = nil
	if fi, err := os.Stdin.Stat(); err != nil || fi.Mode()&os.ModeCharDevice != 0 {
		return p, false
	}
	hookRawPayload = nil
	raw, err := io.ReadAll(os.Stdin)
	if err != nil || json.Unmarshal(raw, &p) != nil {
		return p, false
	}
	hookRawPayload = raw
	translateAntigravityPayload(raw, &p)
	hookSessionID = p.SessionID
	hookPrompt, hookPromptKnown = p.Prompt, true
	return p, true
}

// cmdHookSessionStart emits a Claude Code SessionStart hook response.
// Wired via the Claude flow plugin's hooks/hooks.json (legacy installs:
// ~/.claude/settings.json; see hookguard.go) with a matcher of
// "startup|resume|compact|fork" so it fires for fresh spawns, `claude
// --resume`, `claude --bg --resume` (a `--fork-session` under a new id —
// the wake endpoint must be recorded under that id), AND after
// compaction (the compacted context has lost the task reload + listener
// discipline; this output restores it).
//
// Two modes, branching on whether this session is bound to a flow
// task. The binding is discovered via reverse-lookup of the hook
// payload's session_id (falling back to the harness's session-id env
// var) against tasks.session_id:
//   - Bound (a task carries this session_id): emit the full
//     task-context reload instructions. On a fresh spawn this is
//     redundant with the bootstrap prompt but harmless; on a resume
//     it's the only way to force the agent to re-read potentially-
//     updated briefs and updates.
//   - Unbound (no task carries it, or env var missing): emit the
//     ambient skill hint so Claude knows the flow skill is available.
func cmdHookSessionStart(args []string) int {
	fs := flagSet("hook session-start")
	src := hookSrcFlag(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	payload, _ := readHookPayload()
	loses := hookLoses("session-start", *src, payload)
	// The plugin copy proves the plugin loads here: it may strip the
	// legacy settings.json copies, whichever copy won the claim.
	hookSrc := *src
	if hookSrc == "" {
		hookSrc = os.Getenv(hookSrcEnv)
	}
	maybeAutoStripLegacy(hookSrc, currentSessionID())
	if loses {
		return 0
	}
	if payload.Source != "compact" { // compaction can run mid-turn: not a new session
		recordHarnessEvent(evSessionStart, payload)
	}
	if hookIsAntigravity() {
		agyRecordProcess(currentSessionID())
	}
	return emitSessionStartContext(sessionStartBody(payload))
}

// sessionStartBody runs the session-start side effects (endpoint and
// version records, idle mark) and returns the context to inject: the task
// reload instructions for a bound session, the ambient skill hint for an
// unbound one. The Antigravity prompt hook reuses it on the first turn of
// a relaunched agy process (agy fires SessionStart for new conversations
// only).
func sessionStartBody(payload hookPayload) string {
	// Claude socket push: only this hook process sees the session's
	// socket token, so record it on every start/resume/compaction.
	recordClaudeEndpoint(currentSessionID())
	// The session (re)loads the current skill now: record its version
	// silently so the prompt/tool hooks don't announce an upgrade. A
	// compaction reloads nothing, so a pending notice must survive it.
	if payload.Source != "compact" {
		recordSessionVersion()
	}

	bound := lookupBoundTask()
	// A compaction-triggered start can arrive mid-turn: never mark it idle.
	if bound != nil && !isAutoRunSession(bound) && payload.Source != "compact" {
		markSessionState(bound.Slug, flowdb.SessionIdle)
	}
	if bound == nil {
		// Unbound sessions are where the human usually sits — surface
		// their pending-mail count here too (inform-only).
		return ambientSkillHint() + agySandboxHint()
	}
	slug := bound.Slug
	pageCtx := busSessionStartContext()
	// Every human-driven bound session is a driver (auto and playbook runs
	// get nothing, so delegation cannot recurse). A spawned task's first,
	// never-resumed start is its intake turn.
	pageCtx += roleBlockFor(bound, payload.Source == "startup" && !bound.SessionLastResumed.Valid)
	// Every bound session, tab or headless child, is told the PR trailer
	// (an instruction, not an enforcement; FLOW_PR_TRAILER=off drops it).
	pageCtx += prTrailerBlock()

	instructions := fmt.Sprintf(
		"You are running inside a flow execution session for task %q. "+
			"Before doing anything else in this turn, re-load your task context — "+
			"the brief and update files may have been edited since your previous "+
			"session. Do these in order: "+
			"(1) load the `flow` skill — "+flowSkillHow()+". That skill is your "+
			"operating manual for this session: it defines the bootstrap contract, "+
			"the workflows for starting/saving/logging/archiving work, KB scoop "+
			"discipline, and the scope-creep detection that keeps unrelated work "+
			"from landing in the wrong task. "+
			"(2) run `flow show task` and read the file at the "+
			"`brief:` path AND every file listed under `updates:`; "+
			"(3) if a project is listed on the task, run `flow show project <that-slug>` "+
			"and read its brief and the last 3 project updates listed. Search the full update list by topic and read any older notes the task needs. Before departing from an earlier decision, search older project notes and read the relevant decision; "+
			"(4) read "+repoInstructionFiles+" in your work_dir and any nested ones under "+
			"subdirectories you plan to modify. "+
			"Only then proceed with the user's request. "+
			"Follow Session modes and decisions for unclear brief sections. With a person present, ask using a question tool or chat. In an auto run, decide within the brief and report blockers that require human authority. "+
			"The `kb:` section of `flow show task` lists the knowledge-base files "+
			"(durable facts about the user, org, products, processes, business). "+
			"DO NOT read these eagerly on every turn — lazy-load only when the current "+
			"task requires that context (e.g. a brief that uses domain-specific terminology "+
			"you don't recognize, a question about who someone is, a request for org context). "+
			"Throughout the session, if the user shares a durable fact about themselves, "+
			"the org, products, processes, or business, append it to the matching kb "+
			"file on the fly — no permission needed — as described in the skill’s Knowledge-base facts section.",
		slug,
	)

	return instructions + appendStaleVersionHint() + agySandboxHint() + pageCtx
}

// agySandboxHint tells an Antigravity agent to run flow outside agy's
// terminal sandbox. Live agy 1.5.20 (sandbox on, the default unless
// launched with --dangerously-skip-permissions) refuses reads, writes and
// exec under $HOME outside the workspace, so a sandboxed `flow` can't
// reach $FLOW_ROOT, and a flow binary under $HOME won't even start
// ("operation not permitted"). Hooks run outside the sandbox and are
// unaffected. "" outside agy.
func agySandboxHint() string {
	if !hookIsAntigravity() {
		return ""
	}
	return " Antigravity terminal sandbox: flow keeps its state outside this workspace, so a sandboxed " +
		"`flow` command fails (\"operation not permitted\"). Run every `flow` command with BypassSandbox " +
		"set to true from the first call; don't wait for a sandbox failure first."
}

// driverDelegationBlock is the SessionStart context that tells a bound,
// human-driven session it may carve deterministic subtasks off to headless
// auto children instead of waiting to be told "flow auto" each time.
// Full recipe: skill references/delegation.md.
func driverDelegationBlock() string {
	return " flow driver delegation: you may carve smaller " +
		"deterministic subtasks off to headless auto children instead of doing them inline: " +
		"scans, audits, fact-finding, repro debugging, bulk/mechanical passes, fix + PR + test " +
		"with the PR binary. Keep inline with the user: design, ASCII diagrams, decisions, quick " +
		"answers. Live/prod changes: the child plans and gates only; you apply them with the user. " +
		"How: write a brief (goal, where, Done when, gates, report via flow message, never block waiting " +
		"for a reply (it reaches your inbox; pop it when a flow-bus notice surfaces it)) then `flow auto \"<name>\" --slug <s> --brief <file>` (or --brief - " +
		"from stdin). Do not ask first: announce \"spawning auto child: <slug>\" and continue. " +
		"Prefer this over the harness's built-in Agent/subagent tool for multi-step work. When " +
		"the child messages you, verify its result (it names its update note) before reporting " +
		"to the user. Children cannot spawn grandchildren. Recipe: flow skill references/delegation.md." +
		childHarnessesLine()
}

// appendStaleVersionHint returns a short suffix to add to SessionStart
// hint payloads when the local flow binary is older than the latest
// GitHub release. Returns "" when the check fails, the binary is not
// older, the running binary is a dev build (no version embedded), or
// the automatic upgrade takes care of it (selfUpgradeHandles). The
// check is best-effort and silent on any error — session-start latency
// must not be impacted by a flaky network.
func appendStaleVersionHint() string {
	if Version == "" || Version == "dev" {
		return ""
	}
	latest := LatestRelease()
	if latest == "" || !isNewerRelease(latest, Version) || selfUpgradeHandles(latest) {
		return ""
	}
	return fmt.Sprintf(
		" flow-version-stale: %s — the running flow binary is %s but a newer release is available. "+
			"When natural, offer the user an upgrade (`flow upgrade`) per the skill’s Upgrade flow section. "+
			"Do not interrupt active work to push this; surface it at a pause.",
		latest, Version,
	)
}

// lookupBoundTask returns the task whose session_id matches
// the active harness's session-id environment variable, or nil if no such task exists, the env var
// is unset, or the DB lookup fails. Hook code must never fail loud — a
// hook error blocks the user's session — so all errors are swallowed
// and treated as "unbound".
func lookupBoundTask() *flowdb.Task {
	sid := currentSessionID()
	if sid == "" {
		return nil
	}
	dbPath, err := flowDBPath()
	if err != nil {
		return nil
	}
	db, err := flowdb.OpenDB(dbPath)
	if err != nil {
		return nil
	}
	defer db.Close()
	t, err := flowdb.TaskBySessionID(db, sid)
	if err != nil {
		return nil
	}
	return t
}

// lookupBoundTaskSlug returns the slug of the bound task, or "" if the
// session is unbound. Thin wrapper over lookupBoundTask.
func lookupBoundTaskSlug() string {
	if t := lookupBoundTask(); t != nil {
		return t.Slug
	}
	return ""
}

// ambientSkillHint is the unbound-session branch of the
// SessionStart hook. The user has installed flow — a personal task/
// session manager and knowledge base — and benefits from having work
// flow through it. The hint frames that value prop and tells Claude
// to load the skill; it deliberately does NOT ask Claude to pre-judge
// whether the user's request is "substantive enough". That gate is
// the skill's job, not the hook's.
func ambientSkillHint() string {
	// Substitute the real flow root so the hint points at the right
	// paths under FLOW_ROOT (default ~/.flow). Falling back to literal
	// "~/.flow" keeps the hint useful if home-dir lookup fails.
	root := "~/.flow"
	if r, err := flowRoot(); err == nil {
		root = r
	}
	hint := "This session is not bound to a flow task — this hint IS the " +
		"binding answer. Do NOT re-probe binding with `flow show task` (no arg) " +
		"until you've actually bound this session via `flow do --here <slug>`; " +
		"until then it will error and waste a tool call. The user already tracks " +
		"their work and knowledge in flow — a personal task and session manager that " +
		"captures work as briefs, logs progress notes, resumes agent sessions across " +
		"days, and maintains a central knowledge base of durable facts about them, " +
		"their org, and their work. Their tasks, projects, and KB already exist. " +
		"Load the `flow` skill now — " + flowSkillHow() + " — and let it run alongside the " +
		"conversation. When the user states work they want done in this session, start a task " +
		"via flow FIRST; brainstorm inside it (brainstorming, planning and debugging skills run inside " +
		"the task). Follow the skill's Start a driver section: one interaction asking the goal (if " +
		"unstated) and which project it belongs to (use a question tool if available, else ask in " +
		"chat), route to an existing flow task only when its goal really matches, else create one and " +
		"bind this session to it. The user's work belongs in flow — don't silently proceed in an " +
		"unbound transcript. A one-off question needs no task. " +
		"\n\n" +
		"If the user's message uses unfamiliar terminology — an internal codename, a " +
		"person, a customer, a product line, a tool you don't recognize — consult " +
		"flow's data before guessing or asking. The KB at " + root + "/kb/ holds durable " +
		"facts; the briefs under " + root + "/projects/<slug>/ and " + root + "/tasks/<slug>/ " +
		"hold project and task context. Names and context that are non-obvious from " +
		"this conversation alone are very likely already documented there — and not " +
		"only in active work: when the reference points at past work, also consult " +
		"done and archived tasks/projects (which need explicit `--status done` / " +
		"`--include-archived` flags on the list commands). The skill's Knowledge-base facts section covers " +
		"how to lazy-load these without reading them eagerly every turn."
	return hint + appendStaleVersionHint() + busHumanPendingNotice()
}

// emitSessionStartContext is a thin wrapper around emitHookContext for
// the SessionStart event.
func emitSessionStartContext(ctx string) int {
	return emitHookContext("SessionStart", withMigrationNotice(ctx))
}

// withMigrationNotice prefixes a pending flow.db migration notice to
// session-start context (once; never in a headless auto run).
func withMigrationNotice(ctx string) string {
	// Headless auto runs have no human to tell: leave the notice for the
	// next interactive command.
	if os.Getenv(autoRunEnvVar) == "" {
		if n := takeMigrationNotice(); n != "" {
			ctx = "flow upgraded its database (flow.db) in the background and has a notice " +
				"for the user. Tell the user at the start of your reply, verbatim:\n" +
				n + "\n" + ctx
		}
	}
	return ctx
}

// emitHookContext marshals a hookSpecificOutput payload for the given
// Claude Code hook event name. Used by both SessionStart and
// UserPromptSubmit hook handlers.
func emitHookContext(event, ctx string) int {
	if hookIsAntigravity() {
		return emitAntigravityContext(event, ctx)
	}
	hookWrote = true
	out := map[string]any{
		"hookSpecificOutput": map[string]any{
			"hookEventName":     event,
			"additionalContext": ctx,
		},
	}
	if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
		fmt.Fprintf(os.Stderr, "error: encode hook json: %v\n", err)
		return 1
	}
	return 0
}

// cmdHookUserPromptSubmit implements `flow hook user-prompt-submit`,
// wired as a Claude Code UserPromptSubmit hook that fires on every user
// prompt but does work only in bound sessions.
//
// In a session bound to a flow task it injects a tiny (~45-token)
// anchor that re-runs the skill's lifecycle-transition checks against
// the current prompt — drift (§4.11 → offer a new task) and close-out
// (§4.7 → offer to mark done) — so those passive disciplines don't
// decay over a long session the way a SessionStart-only reminder does.
// Unbound sessions are a pure no-op: the "go bind a task" nudge lives
// in SessionStart, and repeating it per prompt was retired in
// v0.1.0-alpha.7 for its token cost.
//
// The semantic judgment is Claude's — the hook only supplies which task
// the session is bound to (a free, deterministic DB lookup); whether
// the prompt has drifted or signals completion is Claude's call.
func cmdHookUserPromptSubmit(args []string) int {
	fs := flagSet("hook user-prompt-submit")
	src := hookSrcFlag(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	p, _ := readHookPayload()
	if hookLoses("user-prompt-submit", *src, p) {
		return 0
	}
	// agy: this handler runs on PreInvocation (every model call) — act on
	// a turn's first call only, and re-inject the session-start context
	// agy never sent this process (see hook_antigravity.go).
	restart := ""
	if hookIsAntigravity() {
		sid := currentSessionID()
		if !agyNewTurn(sid) {
			return 0
		}
		if agyRelaunched(sid) && lookupBoundTask() != nil {
			// "startup" marks the intake turn only for a never-resumed
			// task (roleBlockFor checks session_last_resumed).
			p.Source = "startup"
			restart = withMigrationNotice(sessionStartBody(p)) + "\n\n"
		}
	}
	t := lookupBoundTask()
	recordHarnessEventOrigin(evTurnStart, p, turnOrigin(p.Prompt, isAutoRunSession(t)))
	if t != nil && !isAutoRunSession(t) {
		markSessionState(t.Slug, flowdb.SessionBusy)
	}
	pageCtx := busPromptSubmitContext() + upgradeNoticeContext(t)
	if t == nil {
		// Unbound — page-bus context (an unbound session can still have
		// paged the user) and the upgrade notice are the only payloads.
		if pageCtx == "" {
			return 0
		}
		return emitHookContext("UserPromptSubmit", strings.TrimSpace(pageCtx))
	}
	role := ""
	if isDriverSlug(t.Slug) {
		role = " [driver]"
	}
	anchor := fmt.Sprintf(
		"flow session → task %q (%s)%s. See Scope-creep detection and Mark done in the skill. When a person is present, if this prompt is "+
			"unrelated work, offer a new task; if it signals the task is done, "+
			"offer to close it out. Else proceed silently.",
		t.Name, t.Slug, role,
	)
	if isDriverSession(t) {
		pageCtx += "\n" + fmt.Sprintf(driverPromptReminder, t.Slug)
	}
	return emitHookContext("UserPromptSubmit", restart+anchor+pageCtx)
}

// cmdHookPreToolUse implements `flow hook pre-tool-use`, wired as a
// Claude Code PreToolUse hook that fires before every tool call. It
// surfaces any just-arrived unread inbox item (directed message OR
// broadcast) so the agent reads it BEFORE running a tool the item might
// change or cancel — the mid-turn "stop, don't do X" case the session-
// start / prompt-submit / stop nudges surface too late.
//
// A subagent may share the parent session ID, but its hook output does
// not reach the parent. Record tool activity without delivering its mail.
func cmdHookPreToolUse(args []string) int {
	fs := flagSet("hook pre-tool-use")
	src := hookSrcFlag(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	p, _ := readHookPayload()
	if hookLoses("pre-tool-use", *src, p) {
		return 0
	}
	switch {
	case !hookIsAntigravity():
		recordHarnessEvent(evToolStart, p)
	case agyPayload.InvocationNum == nil || *agyPayload.InvocationNum > 0:
		// agy runs this on PreInvocation: a later model call means the
		// previous step ended (invocation 0 is the turn start, recorded by
		// the prompt handler).
		recordHarnessEvent(evStep, p)
	}
	if p.AgentID != "" {
		return 0
	}
	return emitBusPreToolUseContext(func(mail string) int {
		ctx := strings.TrimSpace(mail + upgradeNoticeContext(nil))
		if ctx == "" {
			return 0
		}
		return emitHookContext("PreToolUse", ctx)
	})
}

// markSessionState records a hook-observed turn-state change (silent on
// any error — hooks never fail loud).
func markSessionState(slug, state string) {
	db, err := openBusDB()
	if err != nil {
		return
	}
	defer db.Close()
	_ = flowdb.SetSessionState(db, slug, state, time.Now())
}

// cmdHookPostToolUse implements `flow hook post-tool-use`: it records the
// tool-end harness event and says nothing to the harness.
// cmdHookStopFailure records the end of a turn an API error killed
// (Claude's StopFailure fires instead of Stop: rate or usage limit,
// overload, auth, server error). Without it the turn never ends in the
// event log and the session reads Working, then Stuck on a "model step",
// for as long as the error lasts — each retry restarting the clock.
// Claude ignores this hook's output and exit code.
func cmdHookStopFailure(args []string) int {
	fs := flagSet("hook stop-failure")
	src := hookSrcFlag(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	p, ok := readHookPayload()
	if !ok || hookLoses("stop-failure", *src, p) {
		return 0
	}
	recordHarnessEventOrigin(evTurnEnd, p, turnFailed)
	return 0
}

func cmdHookPostToolUse(args []string) int {
	fs := flagSet("hook post-tool-use")
	src := hookSrcFlag(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	p, ok := readHookPayload()
	if !ok || hookLoses("post-tool-use", *src, p) {
		return 0
	}
	recordHarnessEvent(evToolEnd, p)
	return 0
}
