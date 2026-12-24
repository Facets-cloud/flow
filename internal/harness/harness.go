// Package harness abstracts the agent CLI (Claude Code, Codex, Gemini, …)
// that flow drives behind a per-task session.
//
// Design principles encoded in the interface:
//
//   - Flow never sets env vars on spawned harness processes. Flow only
//     reads env vars the harness itself exports (CLAUDE_CODE_SESSION_ID,
//     CODEX_THREAD_ID, GEMINI_SESSION_ID). Avoids polluting the spawned
//     environment and keeps `flow do --here`'s discovery path symmetric
//     with the first-spawn binding path.
//
//   - Every harness pre-allocates a session id from flow's perspective.
//     Claude generates locally; codex/gemini probe their CLI (e.g.
//     `codex exec` mints a session and prints the id, which the impl
//     captures). Either way NewSessionID returns a real id, so flow's
//     caller code has a single uniform spawn path — no deferred-bind
//     branches, no FLOW_TASK env injection, no pending-spawn DB column.
//
//   - Each harness owns its own transcript format end-to-end. Path
//     layout AND on-disk schema differ per harness (claude jsonl with
//     claude messages; codex jsonl with codex events; gemini single-
//     object json); the harness renders to a normalized text stream
//     so callers never decode harness-specific bytes.
package harness

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"
	"unicode"
)

// Name is the short identifier persisted on tasks.harness and used to
// look up an implementation.
type Name string

const (
	NameClaude   Name = "claude"
	NameCodex    Name = "codex"
	NamePrx      Name = "prx"
	NameOpencode Name = "opencode"
	// NameAntigravity is Google's Antigravity CLI (binary `agy`).
	NameAntigravity Name = "antigravity"
)

// InjectionMarker prefixes any first-user-message text injected via
// `flow do --with` so the receiving session can distinguish it from
// typed user input. Shared across harnesses — the receiver only needs
// to recognize the literal string.
const InjectionMarker = "[via flow do --with]"

// WithInjection appends a `flow do --with` instruction to prompt behind
// InjectionMarker. With no prompt the marked instruction stands alone;
// with no instruction prompt is returned unchanged.
func WithInjection(prompt, inject string) string {
	if inject == "" {
		return prompt
	}
	marked := InjectionMarker + "\n" + inject
	if prompt == "" {
		return marked
	}
	return prompt + "\n\n" + marked
}

// LaunchOpts are options forwarded into the spawn command builder.
// Harness adapters translate to per-CLI flags (Claude:
// --dangerously-skip-permissions, Codex: --dangerously-bypass-…, etc).
type LaunchOpts struct {
	// SkipPermissions asks the harness to run without per-tool
	// approval prompts. Each impl picks its own flag.
	SkipPermissions bool

	// Inject is the first-user-message text to wrap with
	// InjectionMarker and feed to the spawned session.
	Inject string

	// Resume marks a headless run on a session that already has a
	// transcript: the harness must continue it rather than create it
	// (claude: --resume instead of --session-id, which it rejects for an
	// existing session as "already in use").
	Resume bool

	// ResumeRegistered marks a background resume of a session that still
	// has a record in the harness's background registry (claude: listed by
	// `claude agents --json --all`, any state). Claude keeps such a
	// session's launch options ("saved options") and treats ANY flag on
	// `claude --bg --resume <id>` (even the same --name) as a request for a
	// COPY under a new id. With this set the harness passes no launch flags
	// — just the id and the prompt — so the SAME session wakes with its
	// saved name and permission mode.
	ResumeRegistered bool

	// LastMessagePath, when set on a headless run, asks the harness to
	// write the session's final message to this file (codex: -o). Impls
	// without an equivalent ignore it.
	LastMessagePath string

	// TrustDir, when set, is a flow-created work dir (never a user repo —
	// the caller decides, see internal/trust) that the harness should
	// treat as trusted for this launch. Codex: a per-launch
	// `-c projects."<dir>".trust_level="trusted"` override (nothing is
	// persisted to config.toml). Claude ignores it — its trust lives in
	// ~/.claude.json and is persisted via WorkspaceTruster instead.
	TrustDir string

	// Model and Effort pick the model and reasoning-effort level for this
	// launch (`flow do --model/--effort`). Empty adds no flag, so the
	// harness uses its own default. flow keeps no list of model names:
	// values pass through to the harness CLI as given, so new models work
	// without a flow release. Only harnesses that implement ModelSelector
	// receive them; CheckModelOpts gates everything else.
	Model  string
	Effort string
}

// ModelSelector is an OPTIONAL capability: honouring LaunchOpts.Model and
// LaunchOpts.Effort in every launch shape (tab, resume, auto run,
// background). A harness that does not implement it makes flow fail with
// a clear error when --model/--effort is given, never drop the values.
type ModelSelector interface {
	SelectsModel() bool
}

// CheckModelOpts rejects model/effort values h can't honour. Empty values
// always pass. A value must also be safe to hand to a harness CLI as one
// flag argument: no leading '-' (it would read as a flag), no whitespace or
// control characters, no '"' or '\' (codex embeds effort in a TOML string).
func CheckModelOpts(h Harness, model, effort string) error {
	if model == "" && effort == "" {
		return nil
	}
	if s, ok := h.(ModelSelector); !ok || !s.SelectsModel() {
		return fmt.Errorf("harness %s does not support --model/--effort", h.Name())
	}
	for _, v := range []struct{ flag, val string }{{"--model", model}, {"--effort", effort}} {
		if v.val != "" && !safeFlagValue(v.val) {
			return fmt.Errorf("invalid %s value %q: must not start with '-' or contain whitespace, quotes or backslashes", v.flag, v.val)
		}
	}
	return nil
}

func safeFlagValue(v string) bool {
	return !strings.HasPrefix(v, "-") && !strings.ContainsAny(v, "\"\\") &&
		strings.IndexFunc(v, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

// WorkspaceTruster is an OPTIONAL harness capability: persistently
// pre-accept the harness's workspace-trust gate for a flow-owned work
// dir, so headless/background launches (no TTY for the trust dialog)
// don't die with "Workspace not trusted". Implementations must refuse
// anything that is not flow-owned (internal/trust.FlowOwnedRoot) and
// return changed=false, err=nil for it.
type WorkspaceTruster interface {
	TrustWorkspace(flowRoot, workDir string) (changed bool, err error)
}

// BackgroundAgent is one entry from a harness's background-agent
// registry. For the claude adapter it is populated from
// `claude agents --json`. SessionID is the full session id flow records
// on the task; ShortID is the harness's display/handle id (claude: the
// 8-char prefix of SessionID, shown in the Agent View and accepted by
// `claude attach`/`logs`/`stop`).
type BackgroundAgent struct {
	ShortID   string
	SessionID string
	Name      string
	Cwd       string
	PID       int
	Status    string // coarse liveness, e.g. "busy" / "idle"
	State     string // finer state, e.g. "working" / "blocked" / "done"
	Detail    string // why it failed, when the harness knows (state "failed")
	// Activity is what a live session is doing between turns, when the
	// harness knows (claude: its job's state.json). nil = unknown.
	Activity *BackgroundActivity
}

// BackgroundActivity is a live background session's in-between-turns
// work. A coarse "idle" status does not rule either out: claude reports a
// session waiting on the user (a permission prompt or a question) as
// status "idle" / state "blocked", and background shells or monitors keep
// running while the session is idle.
type BackgroundActivity struct {
	NeedsInput bool // waiting on the user (pending ask / permission prompt)
	InFlight   int  // background tasks, queued tasks and monitors still running
}

// ProvablyIdle reports whether stopping this live session would lose
// nothing in progress: alive, idle, not waiting on the user, and with a
// known activity record showing no background work in flight. Anything
// less is not provably idle; the reason says why.
func (a BackgroundAgent) ProvablyIdle() (bool, string) {
	switch {
	case a.PID <= 0:
		return false, "not running"
	case a.Status != "idle":
		return false, "busy"
	case a.State == "blocked":
		return false, "waiting on you"
	case a.Activity == nil:
		return false, "its background work can't be checked"
	case a.Activity.NeedsInput:
		return false, "waiting on you"
	case a.Activity.InFlight > 0:
		return false, fmt.Sprintf("%d background task(s) in flight", a.Activity.InFlight)
	}
	return true, ""
}

// BackgroundStopper is an OPTIONAL BackgroundLauncher extension: stop a
// live background session (claude: `claude stop <shortId>`). flow uses it
// on a session that is idle and never took a turn (it holds no
// conversation, so stopping it loses nothing), on a provably idle session
// (BackgroundAgent.ProvablyIdle) that has work to deliver and no wake
// channel — it is resumed under the same id right after — and on the
// original of a last-resort copy.
type BackgroundStopper interface {
	StopBackground(shortID string) error
}

// BackgroundForkSourcer is an OPTIONAL BackgroundLauncher extension: name
// the session a live background agent was forked from (claude: the
// process's `--fork-session --resume <source>` arguments). It recovers the
// history source of forks recorded before flow kept session lineage.
type BackgroundForkSourcer interface {
	BackgroundForkSource(a BackgroundAgent) (string, bool)
}

// BackgroundLauncher is an OPTIONAL harness capability: hosting
// terminal-free background sessions (claude's Agent View, via
// `claude --bg`). flow selects this path when spawner.IsBackground() is
// true ($FLOW_TERM=bg). A harness that does NOT implement it makes
// `$FLOW_TERM=bg flow do <task>` fail cleanly — flow never silently
// falls back to a terminal tab.
//
// Unlike the interactive path, flow does NOT pre-allocate the session id
// here: a backgrounding harness mints (and manages) its own id. flow
// captures the REAL id after spawn by querying the registry, so the
// DB-authoritative binding contract holds without fighting the harness.
type BackgroundLauncher interface {
	// SpawnBackground starts a fresh background session in workDir,
	// running prompt, displayed as name. workDir is where the agent
	// begins (and what its transcript/CLAUDE.md context is keyed to) —
	// it must be the task's work_dir, not the cwd flow happened to run
	// from. It blocks only until the session is registered (no polling),
	// then resolves and returns the full session id (plus current
	// status) by querying the agent registry. The returned
	// BackgroundAgent.SessionID is what flow records on the task.
	SpawnBackground(workDir, name, prompt string, opts LaunchOpts) (BackgroundAgent, error)

	// ResumeBackground brings a background session that is NOT running
	// back as a background agent, seeded from its transcript. Claude
	// (2.1.325) keeps the SAME session id when the session is not alive
	// and either has no background record or gets no launch flags (see
	// LaunchOpts.ResumeRegistered); it starts a COPY under a new id when
	// the session is still alive or a registered session gets flags. The
	// returned BackgroundAgent carries whichever id actually came up, and
	// flow records it (and the lineage, if it is a copy). workDir is where
	// the resumed agent begins (the task's work_dir). name is the display
	// name, the same one SpawnBackground got (ignored when the registry
	// already holds it). prompt is the first message after resume (flow's
	// resume kickoff): without one a resumed background session never
	// takes a turn. opts.Inject, if set, is appended behind
	// InjectionMarker, exactly as SpawnBackground appends it.
	ResumeBackground(workDir, name, sessionID, prompt string, opts LaunchOpts) (BackgroundAgent, error)

	// BackgroundAgents returns the current background-agent registry
	// (claude: `claude agents --json --all`, so exited / failed /
	// completed sessions are included, not just live ones). Used to
	// decide spawn-vs-attach-vs-resume and to surface status in
	// `flow show` / `flow list`. A registry entry with a zero PID is
	// not currently running (its process exited) but is still
	// recoverable by attaching in the Agent View.
	BackgroundAgents() ([]BackgroundAgent, error)
}

// Harness is the contract every agent-CLI adapter implements.
type Harness interface {
	// Identity ---------------------------------------------------------

	// Name returns the canonical short id (stored on tasks.harness).
	Name() Name

	// Binary returns the executable name (e.g. "claude", "codex").
	// Exposed so flow's process-table scan can filter to lines that
	// mention the right binary.
	Binary() string

	// SessionIDEnvVar returns the env var the harness exports inside
	// each running session so flow can reverse-lookup the bound task
	// (e.g. "CLAUDE_CODE_SESSION_ID"). Flow reads this; it never sets
	// it.
	SessionIDEnvVar() string

	// Session allocation -----------------------------------------------

	// NewSessionID returns the session id flow should claim before
	// spawning. Implementations either generate locally (claude
	// synthesizes a v4 UUID) or probe the harness (codex/gemini exec
	// a one-shot to mint and capture an id). Always returns a real
	// id on success — flow's caller has a single uniform spawn path.
	// workDir is the task's work_dir; probing impls run there.
	// opts.Model/Effort, when set, are the session's model and effort:
	// a probing impl runs its probe on them too, so minting a session
	// never falls back to the harness default model. Other fields are
	// ignored.
	NewSessionID(workDir string, opts LaunchOpts) (string, error)

	// ValidateSessionID rejects strings that can't be a session id for
	// this harness. Used by `flow do --here` to gate the env-var-
	// supplied id before writing it to the DB.
	ValidateSessionID(s string) error

	// ValidateSession verifies that the on-disk state for
	// (workDir, sessionID) is consistent with what a future
	// `flow do <slug>` resume would expect — for cwd-keyed
	// harnesses (claude, gemini) this means stat'ing the
	// transcript at the path the harness would write it. Returns
	// nil if the layout checks out, an error describing the
	// mismatch otherwise.
	//
	// Used to enforce the "any task with a session_id has work_dir
	// == the cwd that session was created at" invariant — gates
	// `flow do --here` binds and `flow update task --work-dir`
	// changes. Comparing os.Getwd() to work_dir is unreliable
	// (chained `cd && flow do --here` from inside a harness Bash
	// invocation fools it); this method does the honest check.
	//
	// Harnesses whose transcripts are sid-only (e.g. codex)
	// should return nil unconditionally.
	ValidateSession(workDir, sessionID string) error

	// Launching --------------------------------------------------------

	// LaunchCmd builds the shell command to start a fresh session
	// with the given session id. For claude this is `--session-id
	// <id>`; for codex/gemini it's a resume of the id minted during
	// NewSessionID. The returned string is fed verbatim to
	// spawner.SpawnTab.
	LaunchCmd(sessionID, prompt string, opts LaunchOpts) string

	// ResumeCmd builds the shell command to continue an existing
	// session by id. opts.Inject (if any) is appended as the first
	// turn after resume.
	ResumeCmd(sessionID string, opts LaunchOpts) string

	// SkipPermissionsRun executes a non-interactive prompt against
	// the harness with per-tool approvals auto-allowed (used by
	// `flow done`'s close-out sweep and headless owner ticks).
	// Stdout/stderr are discarded; only the exit code matters.
	// opts.Model/Effort map to the harness's flags as in every other
	// launch shape; empty values leave the argv unchanged. Other fields
	// are ignored.
	SkipPermissionsRun(prompt string, opts LaunchOpts) error

	// AutoRunArgv builds the argv for a headless, self-completing
	// autonomous run (`flow do --auto`) pinned to sessionID. This is a
	// third execution shape distinct from the two above:
	//
	//   - LaunchCmd/ResumeCmd build a SHELL STRING for an interactive
	//     terminal tab (a human drives it).
	//   - SkipPermissionsRun is sessionless and discards output (the
	//     fire-and-forget close-out sweep).
	//   - AutoRunArgv is headless like the sweep BUT pins the session
	//     id — so a transcript exists for the run's own `flow done`
	//     close-out sweep and for `flow transcript` — and returns argv
	//     (not a shell string) so the detached supervisor can set the
	//     process cwd and redirect stdout/stderr to the run log itself.
	//
	// opts.Inject (if any) is appended to the prompt behind
	// InjectionMarker, exactly as LaunchCmd does. opts.SkipPermissions
	// is honored via the harness's own flag (auto runs always set it —
	// there is no human to approve tool calls). argv[0] is the binary
	// name; the supervisor execs it via PATH lookup.
	AutoRunArgv(sessionID, prompt string, opts LaunchOpts) []string

	// Live-session detection -------------------------------------------

	// LiveSessionIDs returns the count of running processes per
	// session id. Used both for the "[live]" marker (count > 0) and
	// the duplicate-detection warning (count > 1) in `flow do`.
	// Implementations scan the process table (or equivalent) and key
	// by lowercase id. ps failures return (nil, error); empty map +
	// no error means "nothing running."
	LiveSessionIDs() (map[string]int, error)

	// Transcripts ------------------------------------------------------

	// RenderTranscript reads the harness's on-disk transcript for
	// (cwd, sessionID) and writes a normalized human-readable form
	// to w. Each impl owns both path resolution AND format decoding
	// — claude's jsonl, codex's event log, gemini's single-object
	// json all converge to the same text shape on w.
	//
	// cwd is the directory the harness session was started in (NOT
	// necessarily the task's work_dir — see tasks.session_cwd; for
	// legacy NULL rows callers fall back to work_dir). compact omits
	// tool results and thinking blocks. The whole transcript is
	// rendered — there is no time cutoff. (An earlier design scoped
	// output to entries after tasks.session_started, but that elided
	// all real work on retrospective `flow do --here` binds, where
	// session_started is stamped at bind time AFTER the conversation.)
	// Returns an error if the transcript can't be found or decoded.
	RenderTranscript(cwd, sessionID string, compact bool, w io.Writer) error

	// Skill / rules file -----------------------------------------------

	// SkillInstallPath returns where flow's skill markdown lives for
	// this harness (e.g. ~/.claude/skills/flow/SKILL.md).
	SkillInstallPath() (string, error)

	// SkillVersionPath returns the sidecar file recording which
	// flow binary version wrote the current skill content. Used by
	// the auto-upgrade gate.
	SkillVersionPath() (string, error)

	// InstallSkill writes the skill tree rooted at SkillInstallPath's
	// directory. The passed fs.FS is walked and every file is written
	// preserving its relative path — so "SKILL.md" lands next to
	// "references/<x>.md". Creates parent dirs as needed. Idempotent —
	// callers gate "already installed" themselves.
	InstallSkill(files fs.FS) error

	// UninstallSkill removes the skill directory for this harness.
	UninstallSkill() error

	// Hooks ------------------------------------------------------------

	// InstallSessionStartHook idempotently registers `command` as a
	// SessionStart hook (matcher: startup|resume, plus compact where the
	// harness has a compaction event). Returns
	// (added=true) iff the on-disk hook config was actually modified.
	InstallSessionStartHook(command string) (added bool, err error)

	// UninstallSessionStartHook removes any SessionStart entry whose
	// inner command matches `command`.
	UninstallSessionStartHook(command string) (removed bool, err error)

	// InstallUserPromptSubmitHook idempotently registers `command` as a
	// UserPromptSubmit hook (no matcher). Fires on every user prompt;
	// the command itself no-ops in unbound sessions and injects a tiny
	// drift/close-out anchor in bound ones. Returns (added=true) iff the
	// on-disk hook config was actually modified.
	InstallUserPromptSubmitHook(command string) (added bool, err error)

	// UninstallUserPromptSubmitHook removes any UserPromptSubmit entry
	// matching `command`. Used by `flow skill uninstall`.
	UninstallUserPromptSubmitHook(command string) (removed bool, err error)

	// InstallPostToolUseHook idempotently registers `command` as a
	// PostToolUse hook (matcher: every tool). Drains the paging-bus
	// inbox mid-turn and keeps page escalation alive. Harnesses without
	// per-tool hooks no-op with (false, nil).
	InstallPostToolUseHook(command string) (added bool, err error)

	// UninstallPostToolUseHook removes any PostToolUse entry matching
	// `command`.
	UninstallPostToolUseHook(command string) (removed bool, err error)

	// InstallPreToolUseHook idempotently registers `command` as a
	// PreToolUse hook (matcher: every tool). Fires before each tool call
	// so a just-arrived directed message can reach the agent before the
	// action it might cancel; the command delta-gates and no-ops when
	// there's nothing new. Harnesses without per-tool hooks no-op with
	// (false, nil).
	InstallPreToolUseHook(command string) (added bool, err error)

	// UninstallPreToolUseHook removes any PreToolUse entry matching
	// `command`.
	UninstallPreToolUseHook(command string) (removed bool, err error)

	// InstallStopHook idempotently registers `command` as a Stop
	// (turn-end) hook. Nudges the agent to broadcast a one-liner post
	// when its task has watchers. Harnesses without turn-end hooks
	// no-op with (false, nil).
	InstallStopHook(command string) (added bool, err error)

	// UninstallStopHook removes any Stop entry matching `command`.
	UninstallStopHook(command string) (removed bool, err error)
}

// CloseoutDeferrer is an optional capability. A harness that implements it
// with DefersCloseoutInAutoRun() == true cannot host the close-out sweep
// (a second headless run) while its own auto run is still alive. Codex is
// the case: its shell tool yields a long command to a background session
// after ~10s, so the agent sees `flow done` "return" mid-sweep, ends its
// turn, and the exiting `codex exec resume` kills the still-running sweep;
// the orphaned command's late output then hits the closed thread ("failed
// to record rollout items: thread <id> not found"). Isolating the nested
// run (--ephemeral etc.) doesn't help — it's a lifecycle problem, not
// shared state. For such harnesses an auto run's own `flow done` skips the
// inline sweep and the `flow __auto-exec` supervisor runs it after the
// harness process exits.
type CloseoutDeferrer interface {
	DefersCloseoutInAutoRun() bool
}

// DefersCloseoutInAutoRun reports whether h opts into the deferred sweep.
// Harnesses that don't implement CloseoutDeferrer keep the inline sweep.
func DefersCloseoutInAutoRun(h Harness) bool {
	d, ok := h.(CloseoutDeferrer)
	return ok && d.DefersCloseoutInAutoRun()
}

// WakeMarker tags every wake notice flow pushes into a session. A notice
// can arrive as an ordinary user prompt (Codex queue; Claude socket mail
// is framed as a teammate message), so flow's UserPromptSubmit handling
// keys on this marker to never treat a wake as the human typing.
const WakeMarker = "[flow-bus wake]"

// ErrWakeUnavailable means the session has no live wake channel right now
// (closed, never recorded an endpoint, process gone). Not a failure: the
// caller just skips the push (and a fallback path may still deliver).
var ErrWakeUnavailable = errors.New("no live wake channel")

// WakeRequest asks a harness to push Notice into the live session
// SessionID. StateDir ($FLOW_ROOT/wake) is where harnesses keep per-session
// endpoint records; Timeout bounds the whole push.
type WakeRequest struct {
	SessionID string
	Notice    string
	StateDir  string
	Timeout   time.Duration
}

// Waker is an OPTIONAL capability: pushing a short notice into a live
// session so it starts a turn without any listener armed. A harness
// without a push channel does not implement it.
type Waker interface {
	// WakeLive reports whether the session has a live push channel now
	// (cheap: no model cost, no message sent).
	WakeLive(req WakeRequest) bool
	// Wake pushes req.Notice. detail carries a non-fatal note worth
	// reporting (e.g. Codex's "queued but not resumed" warning).
	Wake(req WakeRequest) (detail string, err error)
}

// TurnStateChecker is an OPTIONAL cross-check of a session's turn state
// from the harness itself (Claude: `claude agents --json`). known=false
// when the harness cannot tell.
type TurnStateChecker interface {
	SessionBusy(sessionID string, timeout time.Duration) (busy, known bool)
}

// RewakeHookInstaller is an OPTIONAL capability for harnesses with async
// hooks that can wake an idle session on exit (Claude's asyncRewake). The
// hook runs `command` on SessionStart and Stop; it blocks until mail lands,
// then exits 2 and the harness starts a turn prefixed with rewakeMessage.
// Used as the fallback when the primary Waker push is unavailable.
type RewakeHookInstaller interface {
	InstallRewakeHook(command, rewakeMessage string) (added bool, err error)
	UninstallRewakeHook(command string) (removed bool, err error)
	RewakeHookInstalled(command string) bool
}

// SessionLocator is an optional capability for harnesses that key a
// session's on-disk transcript by the directory the session was started
// in (claude). ValidateSession answers "is the transcript where workDir
// says it should be"; LocateSession answers the question a resume has
// when that check fails: does the session exist at all, and if so where
// was it started.
//
// A task can end up with a session that is not keyed under its work_dir
// (GH #59: a `flow do --here` bind made before the bind-time gate
// existed). Every resume path consults this before deciding the session
// has no history.
type SessionLocator interface {
	// LocateSession reports whether a transcript for sessionID exists
	// anywhere on disk (found), and the directory that session was
	// started in (cwd). cwd is "" when the session is found but its
	// start directory can't be established from the transcript.
	LocateSession(sessionID string) (cwd string, found bool)
}

// PluginHook is one hook delivered through a harness plugin's own hook
// file instead of the user's settings. Rewake marks Claude's asyncRewake
// form (background, wakes an idle session when it exits 2).
type PluginHook struct {
	Event         string
	Command       string
	Rewake        bool
	RewakeMessage string
}

// PluginHookInstaller is an OPTIONAL capability for harnesses that can
// load flow's hooks from a flow-owned plugin directory (Claude Code: a
// skills-dir plugin at ~/.claude/skills/flow/ with .claude-plugin/
// plugin.json + hooks/hooks.json). A harness that implements it gets its
// hooks this way and flow never writes hooks into the harness's user
// settings; the Install*Hook methods remain only to clean up (strip)
// entries written by older flow versions.
type PluginHookInstaller interface {
	// InstallPluginHooks writes (or refreshes) the plugin manifest at
	// version and the hook file holding exactly hooks. changed reports
	// whether any file content changed.
	InstallPluginHooks(version string, hooks []PluginHook) (changed bool, err error)
	// UninstallPluginHooks removes the manifest and hook file.
	UninstallPluginHooks() (removed bool, err error)
	// PluginInstalled reports whether the plugin manifest + hook file
	// are on disk.
	PluginInstalled() bool
	// PluginDisabled reports whether the user turned the plugin off in
	// the harness's own settings. flow reads it, never writes it.
	PluginDisabled() bool
	// RemoveSkillKeepPlugin deletes the skill content but leaves the
	// plugin manifest + hook file (`flow skill uninstall --keep-hook`).
	RemoveSkillKeepPlugin() error
	// LegacyHooksPresent reports whether the harness's user settings
	// still hold any of hooks (entries an older flow wrote there). It
	// parses the settings and applies exactly the command matching the
	// Uninstall*Hook methods use, so "present" and "removable" can never
	// disagree. A missing file is (false, nil); an unreadable or
	// unparsable one is an error.
	LegacyHooksPresent(hooks []LegacyHook) (bool, error)
}

// LegacyHook names one settings-file hook entry an older flow wrote: the
// event it sits under and its bare command.
type LegacyHook struct {
	Event   string
	Command string
}
