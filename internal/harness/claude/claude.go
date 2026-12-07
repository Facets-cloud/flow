// Package claude implements harness.Harness for Anthropic's Claude
// Code CLI. It pre-allocates session UUIDs (claude accepts
// --session-id), runs `claude -p` for headless sweeps, and wires
// its hooks through a skills-dir plugin (plugin.go): ~/.claude/skills/flow/
// carries .claude-plugin/plugin.json + hooks/hooks.json, so flow never
// writes hooks into ~/.claude/settings.json. The settings.json hook code
// below is kept only to strip entries older flow versions wrote.
package claude

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"flow/internal/harness"
	"flow/internal/spawner"
)

// Package-level seams. Tests in other packages swap these to avoid
// spawning real subprocesses.
//
//	NewUUID                — session UUID minted by NewSessionID.
//	SkipPermissionsRunner  — invocation of `claude -p` for the
//	                         close-out sweep.
//	PSRunner               — `ps -axo pid,command` output used by
//	                         LiveSessionIDs.
//
// Use t.Cleanup to restore after stubbing, exactly as iterm.Runner is
// stubbed in the existing tests.
var (
	NewUUID               = newUUID
	SkipPermissionsRunner = runSkipPermissions
	PSRunner              = runPS
)

const (
	// SessionStart matcher for ~/.claude/settings.json. "compact" makes
	// the hook re-fire after compaction, which is what restores the
	// listener discipline the compacted context lost. "fork" covers
	// `claude --bg --resume`, which runs `--fork-session` under a NEW id:
	// without it the hook never runs there, so the resumed session gets
	// no wake endpoint, no asyncRewake waiter and no task reload. installHook keys
	// on the command, not the matcher, and migrates an older matcher
	// (e.g. "startup|resume") in place, so changing it is safe.
	hookMatcher = "startup|resume|compact|fork"

	// toolMatcher is the Pre/PostToolUse matcher: the tools after which a
	// just-arrived message should surface.
	// Every tool: the harness event log (app/harnessevents.go) must see
	// each tool's start and end, MCP and question tools included, or a
	// long call reads as a stalled model step.
	toolMatcher = "*"
)

// New returns a fresh claude harness. The struct is stateless; we
// expose it through the harness.Harness interface.
func New() harness.Harness {
	return &claude{}
}

type claude struct{}

// ---------- identity ----------

func (c *claude) Name() harness.Name      { return harness.NameClaude }
func (c *claude) Binary() string          { return "claude" }
func (c *claude) SessionIDEnvVar() string { return "CLAUDE_CODE_SESSION_ID" }

// ---------- session allocation ----------

// sessionIDRe mirrors `claude --session-id`'s contract: standard v4
// UUID, lowercase hex, with version/variant bits enforced.
var sessionIDRe = regexp.MustCompile(
	`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`,
)

// NewSessionID generates a v4 UUID locally. flow's caller writes it
// to tasks.session_id before spawning so `claude --session-id <uuid>`
// produces a transcript at a deterministic path. (Codex/Gemini will
// implement this by probing the harness CLI to mint and capture an
// id; claude doesn't need that — it accepts an externally-supplied
// UUID via --session-id.)
func (c *claude) NewSessionID(workDir string, _ harness.LaunchOpts) (string, error) {
	return NewUUID()
}

func (c *claude) ValidateSessionID(s string) error {
	if !sessionIDRe.MatchString(s) {
		return fmt.Errorf("not a valid claude v4 UUID: %q", s)
	}
	return nil
}

// ValidateSession verifies that ~/.claude/projects/<encode(workDir)>/
// <sessionID>.jsonl exists on disk. Claude keys its transcript path
// by (cwd, sid), so this is the honest check for "would a future
// `flow do <slug>` resume find the right conversation": comparing
// os.Getwd() to work_dir is fooled by chained `cd && flow do --here`
// from inside a claude Bash invocation, but the filesystem cannot lie
// about where the jsonl actually lives. workDir is tried as given and
// with symlinks resolved (see transcriptCwds).
//
// StatFn is the indirection point so tests can stub the on-disk
// check without materializing fake jsonl files under a temp $HOME.
var StatFn = func(path string) error {
	_, err := os.Stat(path)
	return err
}

func (c *claude) ValidateSession(workDir, sessionID string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("read home dir: %w", err)
	}
	var firstErr error
	for _, cwd := range transcriptCwds(workDir) {
		expected := filepath.Join(home, ".claude", "projects", EncodeCwd(cwd), sessionID+".jsonl")
		err := StatFn(expected)
		if err == nil {
			return nil
		}
		if firstErr == nil {
			if os.IsNotExist(err) {
				firstErr = fmt.Errorf("transcript not found at %s", expected)
			} else {
				firstErr = fmt.Errorf("stat %s: %w", expected, err)
			}
		}
	}
	return firstErr
}

// newUUID generates a v4 UUID in the 8-4-4-4-12 hex format that
// `claude --session-id` accepts.
func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("rand read: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40 // v4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// ---------- launching ----------

// LaunchCmd builds `claude --session-id <uuid> <quoted-prompt> [--dangerously-skip-permissions] [--model <m>] [--effort <e>]`.
// Injection text (opts.Inject) is appended to the prompt with the
// shared harness.InjectionMarker so the receiving session can
// distinguish it from typed user input.
func (c *claude) LaunchCmd(sessionID, prompt string, opts harness.LaunchOpts) string {
	if opts.Inject != "" {
		prompt = prompt + "\n\n" + harness.InjectionMarker + "\n" + opts.Inject
	}
	cmd := fmt.Sprintf("claude --session-id %s %s", sessionID, spawner.ShellQuote(prompt))
	if opts.SkipPermissions {
		cmd += " --dangerously-skip-permissions"
	}
	return cmd + modelShell(opts)
}

// ResumeCmd builds `claude --resume <uuid> [<quoted-injection>] [--dangerously-skip-permissions] [--model <m>] [--effort <e>]`.
func (c *claude) ResumeCmd(sessionID string, opts harness.LaunchOpts) string {
	cmd := "claude --resume " + sessionID
	if opts.Inject != "" {
		cmd += " " + spawner.ShellQuote(harness.InjectionMarker+"\n"+opts.Inject)
	}
	if opts.SkipPermissions {
		cmd += " --dangerously-skip-permissions"
	}
	return cmd + modelShell(opts)
}

// SelectsModel: claude honours --model and --effort in every launch shape
// (harness.ModelSelector).
func (c *claude) SelectsModel() bool { return true }

// modelArgv maps LaunchOpts.Model/Effort to `--model <m> --effort <e>`;
// nil when both are empty, so a launch without them is unchanged.
func modelArgv(opts harness.LaunchOpts) []string {
	var a []string
	if opts.Model != "" {
		a = append(a, "--model", opts.Model)
	}
	if opts.Effort != "" {
		a = append(a, "--effort", opts.Effort)
	}
	return a
}

// modelShell is modelArgv rendered for a shell command string.
func modelShell(opts harness.LaunchOpts) string {
	a := modelArgv(opts)
	var b strings.Builder
	for i := 0; i+1 < len(a); i += 2 {
		b.WriteString(" " + a[i] + " " + spawner.ShellQuote(a[i+1]))
	}
	return b.String()
}

// ---------- headless ----------

func (c *claude) SkipPermissionsRun(prompt string, opts harness.LaunchOpts) error {
	return SkipPermissionsRunner(prompt, opts)
}

// AutoRunArgv builds `claude --session-id <uuid> -p <prompt>
// [--dangerously-skip-permissions]` as argv (not a shell string) so the
// `flow do --auto` supervisor can set cwd + redirect stdout/stderr to
// the run log. Pinning --session-id (unlike SkipPermissionsRun) makes
// claude write its transcript at the deterministic (cwd, sid) path, so
// the run's own `flow done` sweep and `flow transcript` can find it.
// opts.Inject is appended behind InjectionMarker, mirroring LaunchCmd.
func (c *claude) AutoRunArgv(sessionID, prompt string, opts harness.LaunchOpts) []string {
	if opts.Inject != "" {
		prompt = prompt + "\n\n" + harness.InjectionMarker + "\n" + opts.Inject
	}
	idFlag := "--session-id"
	if opts.Resume {
		idFlag = "--resume"
	}
	argv := []string{"claude", idFlag, sessionID, "-p", prompt}
	if opts.SkipPermissions {
		argv = append(argv, "--dangerously-skip-permissions")
	}
	return append(argv, modelArgv(opts)...)
}

// skipPermissionsArgv is `claude -p <prompt> --dangerously-skip-permissions
// [--model <m>] [--effort <e>]`.
func skipPermissionsArgv(prompt string, opts harness.LaunchOpts) []string {
	return append([]string{"claude", "-p", prompt, "--dangerously-skip-permissions"}, modelArgv(opts)...)
}

// runSkipPermissions is the default SkipPermissionsRunner — execs
// skipPermissionsArgv. Stdout/stderr are discarded because the sweep
// prompt instructs claude to write files silently with no chat output.
func runSkipPermissions(prompt string, opts harness.LaunchOpts) error {
	argv := skipPermissionsArgv(prompt, opts)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Run()
}

// ---------- live-session detection ----------

// runningArgRe matches `--session-id <uuid>` or `--resume <uuid>` in a
// process command line. Uppercase-tolerant for paranoia (some tools
// normalize differently).
var runningArgRe = regexp.MustCompile(
	`(?:--session-id|--resume)[ =]([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-4[0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12})`,
)

// LiveSessionIDs scans the process table for claude invocations
// carrying --session-id or --resume and returns counts per UUID
// (lowercased). A count > 1 means the same session is being driven
// by multiple processes — both write to the same jsonl and can race;
// `flow do` warns the user when this happens.
//
// Bare `claude` invocations without a UUID flag are not detectable.
// `flow do --here` is the supported path for binding such sessions.
func (c *claude) LiveSessionIDs() (map[string]int, error) {
	out, err := PSRunner()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	live := make(map[string]int)
	for _, line := range strings.Split(string(out), "\n") {
		// Heuristic: the row must mention claude. Bare `claude` and
		// fully-qualified paths like `/Users/rohit/.bun/bin/claude`
		// both appear in practice. We match the literal token
		// "claude" to avoid catching unrelated processes.
		if !strings.Contains(line, "claude") {
			continue
		}
		// Each row counts once even if argv mentions a UUID twice
		// (some shells echo the command). Dedupe per row.
		seen := map[string]bool{}
		for _, m := range runningArgRe.FindAllStringSubmatch(line, -1) {
			if len(m) < 2 {
				continue
			}
			id := strings.ToLower(m[1])
			if seen[id] {
				continue
			}
			seen[id] = true
			live[id]++
		}
	}
	return live, nil
}

func runPS() ([]byte, error) {
	return exec.Command("ps", "-axo", "pid,command").Output()
}

// ---------- transcript ----------
//
// RenderTranscript and the jsonl decoder it uses live in transcript.go
// in this package.

// EncodeCwd encodes an absolute cwd path for Claude Code's
// ~/.claude/projects/<dir> directory naming. Empirically: the
// characters `/`, `.`, `_`, and ` ` (space) are each replaced by `-`.
// Other characters pass through unchanged.
//
// Samples:
//
//	/Users/alice/code/myapp                      → -Users-alice-code-myapp
//	/Users/alice/.flow/tasks/foo/workspace       → -Users-alice--flow-tasks-foo-workspace
//	/Users/alice/.cache/work/_default            → -Users-alice--cache-work--default
//	/Users/bob/Library/Application Support/Claude/forks
//	                                            → -Users-bob-Library-Application-Support-Claude-forks
//
// A space maps to `-` too: Claude Code names the project directory
// from the cwd with spaces squashed, so a work_dir containing one
// (every Claude desktop-app scratch workspace lives under
// `~/Library/Application Support/Claude/...`) must encode the same
// way or the transcript is looked up in a directory that does not
// exist (#223).
//
// If CC introduces a new substitution in a future version, add the
// char here and add a sample case to claude_test.go.
//
// Exported because some test code in the app package pre-creates
// fake transcript files at the encoded path; internal callers
// (RenderTranscript) use this same function.
func EncodeCwd(cwd string) string {
	r := strings.NewReplacer("/", "-", ".", "-", "_", "-", " ", "-")
	return r.Replace(cwd)
}

// ---------- skill install ----------

// SkillInstallPath returns ~/.claude/skills/flow/SKILL.md.
func (c *claude) SkillInstallPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("no home dir: %w", err)
	}
	return filepath.Join(home, ".claude", "skills", "flow", "SKILL.md"), nil
}

// SkillVersionPath returns the sidecar VERSION file alongside SKILL.md.
func (c *claude) SkillVersionPath() (string, error) {
	skill, err := c.SkillInstallPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(skill), "VERSION"), nil
}

// InstallSkill writes the skill tree (SKILL.md + references/*.md) into
// the directory that holds SkillInstallPath, preserving each file's
// relative path. Creates parent dirs as needed. Files already on disk
// that aren't in the tree (e.g. the VERSION sidecar) are left untouched.
func (c *claude) InstallSkill(files fs.FS) error {
	p, err := c.SkillInstallPath()
	if err != nil {
		return err
	}
	base := filepath.Dir(p)
	return fs.WalkDir(files, ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		content, err := fs.ReadFile(files, rel)
		if err != nil {
			return fmt.Errorf("read embedded %s: %w", rel, err)
		}
		target := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("create %s: %w", filepath.Dir(target), err)
		}
		if err := os.WriteFile(target, content, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", target, err)
		}
		return nil
	})
}

// UninstallSkill removes the skill directory entirely (SKILL.md plus
// VERSION sidecar plus anything else dropped alongside).
func (c *claude) UninstallSkill() error {
	p, err := c.SkillInstallPath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(p)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil
	}
	return os.RemoveAll(dir)
}

// ---------- hooks ----------

// settingsPath returns ~/.claude/settings.json.
func settingsPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("no home dir: %w", err)
	}
	return filepath.Join(home, ".claude", "settings.json"), nil
}

func (c *claude) InstallSessionStartHook(command string) (bool, error) {
	return installHook("SessionStart", hookMatcher, command)
}

func (c *claude) UninstallSessionStartHook(command string) (bool, error) {
	return uninstallHook("SessionStart", command)
}

func (c *claude) InstallUserPromptSubmitHook(command string) (bool, error) {
	// UserPromptSubmit takes no matcher — the event fires on every prompt.
	return installHook("UserPromptSubmit", "", command)
}

func (c *claude) UninstallUserPromptSubmitHook(command string) (bool, error) {
	return uninstallHook("UserPromptSubmit", command)
}

func (c *claude) InstallPostToolUseHook(command string) (bool, error) {
	// Aggressive by design: fires on every tool call. The handler's
	// fast path (no bound task / empty inbox) exits without output.
	return installHook("PostToolUse", toolMatcher, command)
}

func (c *claude) UninstallPostToolUseHook(command string) (bool, error) {
	return uninstallHook("PostToolUse", command)
}

func (c *claude) InstallPreToolUseHook(command string) (bool, error) {
	// Fires before every tool call. The handler delta-gates the inbox and
	// exits without output on the fast path (no bound task / nothing new),
	// so a given message is surfaced at most once despite the frequency.
	return installHook("PreToolUse", toolMatcher, command)
}

func (c *claude) UninstallPreToolUseHook(command string) (bool, error) {
	return uninstallHook("PreToolUse", command)
}

func (c *claude) InstallStopHook(command string) (bool, error) {
	// Stop takes no matcher — fires when each assistant turn ends.
	return installHook("Stop", "", command)
}

func (c *claude) UninstallStopHook(command string) (bool, error) {
	return uninstallHook("Stop", command)
}

// installHook idempotently adds a hook entry for `event` to
// ~/.claude/settings.json. matcher may be empty — some events don't
// use one and the field is omitted. command is both the literal
// command Claude Code will execute AND the marker used to detect
// whether the hook is already installed.
//
// If an entry already runs command but carries a different non-empty
// matcher, the matcher is updated in place (migration for installs made
// before the matcher changed) instead of adding a duplicate entry.
//
// Returns (added=true) iff the file was actually modified. Preserves
// all other settings, all other events, and all sibling entries
// under the same event.
func installHook(event, matcher, command string) (bool, error) {
	path, err := settingsPath()
	if err != nil {
		return false, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return false, fmt.Errorf("read %s: %w", path, err)
		}
		raw = []byte("{}")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return false, fmt.Errorf("mkdir %s: %w", filepath.Dir(path), err)
		}
	}
	var settings map[string]any
	if err := json.Unmarshal(raw, &settings); err != nil {
		return false, fmt.Errorf("parse %s: %w", path, err)
	}
	if settings == nil {
		settings = map[string]any{}
	}

	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	entries, _ := hooks[event].([]any)

	found, migrated := false, false
	for _, entry := range entries {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		inner, _ := m["hooks"].([]any)
		for _, h := range inner {
			hm, ok := h.(map[string]any)
			if !ok {
				continue
			}
			if cmd, _ := hm["command"].(string); hookCommandMatches(cmd, command) {
				found = true
				if old, _ := m["matcher"].(string); matcher != "" && old != matcher {
					m["matcher"] = matcher
					migrated = true
				}
			}
		}
	}
	if found {
		if !migrated {
			return false, nil
		}
		settings["hooks"] = hooks
		if err := writeSettings(path, settings); err != nil {
			return false, err
		}
		return true, nil
	}

	newEntry := map[string]any{
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": command,
			},
		},
	}
	if matcher != "" {
		newEntry["matcher"] = matcher
	}
	entries = append(entries, newEntry)
	hooks[event] = entries
	settings["hooks"] = hooks
	if err := writeSettings(path, settings); err != nil {
		return false, err
	}
	return true, nil
}

// writeSettings marshals settings back to path (indented, trailing newline).
func writeSettings(path string, settings map[string]any) error {
	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal settings: %w", err)
	}
	out = append(out, '\n')
	return writeFileAtomic(path, out, 0o644)
}

// hookCommandMatches is the ONE rule flow uses to recognise its own
// command in a settings hook entry: equality after collapsing every run of
// whitespace (and trimming the ends), so a hand-edited but equivalent
// command ("flow  hook stop ", a JSON \u0020 escape) still counts. Both
// detection (LegacyHooksPresent) and removal (uninstallHook) go through
// filterHookEntries, which uses it.
func hookCommandMatches(got, want string) bool {
	return normalizeHookCommand(got) == normalizeHookCommand(want)
}

func normalizeHookCommand(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// readSettingsDoc loads settings.json in order-preserving form. exists is
// false (and err nil) when the file is missing.
func readSettingsDoc() (path string, settings *ordObj, exists bool, err error) {
	path, err = settingsPath()
	if err != nil {
		return "", nil, false, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return path, nil, false, nil
		}
		return path, nil, false, fmt.Errorf("read %s: %w", path, err)
	}
	doc, err := decodeOrdered(raw)
	if err != nil {
		return path, nil, true, fmt.Errorf("parse %s: %w", path, err)
	}
	settings, ok := doc.(*ordObj)
	if !ok {
		return path, nil, true, fmt.Errorf("parse %s: top level is not a JSON object", path)
	}
	return path, settings, true, nil
}

// filterHookEntries drops every inner hook whose command matches command
// (hookCommandMatches) from one event's entry list, and any entry left
// with no inner hooks. changed reports whether anything matched.
func filterHookEntries(entries []any, command string) (kept []any, changed bool) {
	kept = make([]any, 0, len(entries))
	for _, entry := range entries {
		m, ok := entry.(*ordObj)
		if !ok {
			kept = append(kept, entry)
			continue
		}
		iv, _ := m.get("hooks")
		inner, _ := iv.([]any)
		filteredInner := make([]any, 0, len(inner))
		removedHere := false
		for _, h := range inner {
			hm, ok := h.(*ordObj)
			if !ok {
				filteredInner = append(filteredInner, h)
				continue
			}
			cv, _ := hm.get("command")
			cmd, _ := cv.(string)
			if hookCommandMatches(cmd, command) {
				removedHere = true
				continue
			}
			filteredInner = append(filteredInner, h)
		}
		if !removedHere {
			kept = append(kept, m)
			continue
		}
		changed = true
		if len(filteredInner) == 0 {
			continue // the entry held only flow's command
		}
		m.set("hooks", filteredInner)
		kept = append(kept, m)
	}
	return kept, changed
}

// eventEntries returns settings.hooks.<event> (nil when absent).
func eventEntries(settings *ordObj, event string) (*ordObj, []any) {
	hv, _ := settings.get("hooks")
	hooks, _ := hv.(*ordObj)
	if hooks == nil {
		return nil, nil
	}
	ev, _ := hooks.get(event)
	entries, _ := ev.([]any)
	return hooks, entries
}

// LegacyHooksPresent implements harness.PluginHookInstaller: a dry run of
// the removal filter over each (event, command).
func (c *claude) LegacyHooksPresent(want []harness.LegacyHook) (bool, error) {
	_, settings, exists, err := readSettingsDoc()
	if err != nil || !exists {
		return false, err
	}
	for _, lh := range want {
		if _, entries := eventEntries(settings, lh.Event); len(entries) > 0 {
			if _, changed := filterHookEntries(entries, lh.Command); changed {
				return true, nil
			}
		}
	}
	return false, nil
}

// uninstallHook removes any entry under hooks.<event> whose inner
// hook list contains a command matching `command` (hookCommandMatches).
// Returns (removed=true) iff the file changed. The rewrite keeps the
// user's key order and number literals (settingsio.go) and is atomic.
func uninstallHook(event, command string) (bool, error) {
	path, settings, exists, err := readSettingsDoc()
	if err != nil || !exists {
		return false, err
	}
	hooks, entries := eventEntries(settings, event)
	if len(entries) == 0 {
		return false, nil
	}
	kept, changed := filterHookEntries(entries, command)
	if !changed {
		return false, nil
	}
	if len(kept) == 0 {
		hooks.del(event)
	} else {
		hooks.set(event, kept)
	}
	if hooks.len() == 0 {
		settings.del("hooks")
	}

	out, err := encodeOrdered(settings)
	if err != nil {
		return false, fmt.Errorf("marshal settings: %w", err)
	}
	if err := writeFileAtomic(path, out, 0o644); err != nil {
		return false, err
	}
	return true, nil
}
