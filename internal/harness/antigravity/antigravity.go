// Package antigravity implements harness.Harness for Google's Antigravity
// CLI (the `agy` binary).
//
// What agy offers flow (agy 1.5.x):
//
//   - No caller-chosen session id. `agy -p` (headless) creates a
//     conversation and `--conversation <id>` resumes one, so flow mints the
//     id the way it does for Codex: a one-shot `agy -p` probe whose JSON
//     result names the conversation. If the result carries no id, the probe
//     falls back to the conversation file that appeared on disk.
//   - Shells the agent runs get ANTIGRAVITY_CONVERSATION_ID; hook processes
//     get `conversationId` in their stdin payload instead.
//   - State lives under ~/.gemini: the CLI's data in antigravity-cli/
//     (conversations/<id>.db, brain/<id>/.system_generated/logs/
//     transcript.jsonl) and user customizations in config/ (skills/,
//     plugins/<name>/{plugin.json,hooks.json}).
//   - Hooks use agy's own hooks.json schema and payloads (camelCase input,
//     injectSteps output), not Claude's. flow ships them as a flow-owned
//     plugin and never edits the user's own hooks.json; see hooks.go for the
//     event mapping and internal/app/hook_antigravity.go for the payload
//     translation.
package antigravity

import (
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

var (
	// ProbeRunner runs the session-minting `agy -p` and returns its stdout.
	// Tests replace it to avoid invoking the CLI.
	ProbeRunner = runProbe
	// PSRunner lists the process table. Tests replace it.
	PSRunner = runPS
	// SkipPermissionsRunner runs the headless close-out sweep. Tests
	// replace it to avoid invoking the CLI.
	SkipPermissionsRunner = runSkipPermissions
)

// New returns the Antigravity adapter.
func New() harness.Harness { return &agy{} }

type agy struct{}

func (a *agy) Name() harness.Name { return harness.NameAntigravity }
func (a *agy) Binary() string     { return "agy" }

// SessionIDEnvVar: agy exports the conversation id to the agent's shells.
func (a *agy) SessionIDEnvVar() string { return "ANTIGRAVITY_CONVERSATION_ID" }

// Conversation ids are lowercase RFC-4122 UUIDs.
var sessionIDRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func (a *agy) ValidateSessionID(s string) error {
	if !sessionIDRe.MatchString(s) {
		return fmt.Errorf("not a valid lowercase Antigravity conversation UUID: %q", s)
	}
	return nil
}

// geminiHome is the root agy keeps its state under (~/.gemini).
func geminiHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("no home dir: %w", err)
	}
	return filepath.Join(home, ".gemini"), nil
}

// appDataDir is the CLI's data dir (~/.gemini/antigravity-cli).
func appDataDir() (string, error) {
	g, err := geminiHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(g, "antigravity-cli"), nil
}

// configDir is the global customization root (~/.gemini/config).
func configDir() (string, error) {
	g, err := geminiHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(g, "config"), nil
}

// conversationsDir holds one <id>.db per saved conversation.
func conversationsDir() (string, error) {
	d, err := appDataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "conversations"), nil
}

// NewSessionID mints a conversation with a one-shot headless probe in
// workDir. The id comes from the probe's JSON result; when the result
// names none, it is the one conversation file that appeared during the
// probe.
func (a *agy) NewSessionID(workDir string, opts harness.LaunchOpts) (string, error) {
	before := conversationIDs()
	out, err := ProbeRunner(workDir, opts)
	if err != nil {
		return "", fmt.Errorf("mint Antigravity conversation: %w", err)
	}
	if id := parseConversationID(out); id != "" {
		return id, nil
	}
	var fresh []string
	for id := range conversationIDs() {
		if !before[id] {
			fresh = append(fresh, id)
		}
	}
	if len(fresh) == 1 {
		return fresh[0], nil
	}
	return "", fmt.Errorf("mint Antigravity conversation: the probe's output named no conversation id and %d new conversations appeared on disk", len(fresh))
}

// conversationIDs is the set of saved conversation ids on disk.
func conversationIDs() map[string]bool {
	ids := map[string]bool{}
	dir, err := conversationsDir()
	if err != nil {
		return ids
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ids
	}
	for _, e := range entries {
		id := strings.TrimSuffix(e.Name(), ".db")
		if id != e.Name() && sessionIDRe.MatchString(id) {
			ids[id] = true
		}
	}
	return ids
}

// conversationIDKeys are the result fields that may carry the id.
var conversationIDKeys = []string{"conversation_id", "conversationId", "session_id", "sessionId"}

// parseConversationID returns the conversation id named in the probe's
// JSON output ("" when none). It accepts a single JSON object or
// stream-json lines, and looks for the id at any depth.
func parseConversationID(out []byte) string {
	dec := json.NewDecoder(strings.NewReader(string(out)))
	for {
		var v any
		if err := dec.Decode(&v); err != nil {
			return ""
		}
		if id := findID(v); id != "" {
			return id
		}
	}
}

func findID(v any) string {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range conversationIDKeys {
			if s, ok := t[k].(string); ok {
				if s = strings.ToLower(strings.TrimSpace(s)); sessionIDRe.MatchString(s) {
					return s
				}
			}
		}
		for _, x := range t {
			if id := findID(x); id != "" {
				return id
			}
		}
	case []any:
		for _, x := range t {
			if id := findID(x); id != "" {
				return id
			}
		}
	}
	return ""
}

// probePrompt is the minting turn: cheap, and it changes nothing.
const probePrompt = "Reply exactly with OK. Do not make any changes."

// probeArgv is the session-minting run (args after "agy"). No
// --dangerously-skip-permissions: the probe needs no tools, and a headless
// run without it refuses any that would ask.
func probeArgv(opts harness.LaunchOpts) []string {
	argv := append([]string{"-p", probePrompt, "--output-format", "json"}, modelArgv(opts)...)
	return argv
}

func runProbe(workDir string, opts harness.LaunchOpts) ([]byte, error) {
	cmd := exec.Command("agy", probeArgv(opts)...)
	cmd.Dir = workDir // "" keeps the caller's cwd
	return cmd.Output()
}

// ValidateSession checks the conversation exists on disk. agy keys
// conversations by id, not cwd, so workDir is not consulted.
func (a *agy) ValidateSession(_ string, sessionID string) error {
	if conversationIDs()[sessionID] {
		return nil
	}
	if _, err := transcriptPath(sessionID); err == nil {
		return nil
	}
	dir, _ := conversationsDir()
	return fmt.Errorf("Antigravity conversation %s not found under %s", sessionID, dir)
}

// SelectsModel: agy honours --model and --effort in every launch shape
// (harness.ModelSelector).
func (a *agy) SelectsModel() bool { return true }

// modelArgv maps LaunchOpts.Model/Effort to agy's --model/--effort.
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

// interactive is the head of every interactive launch and resume.
func interactive(sessionID string, opts harness.LaunchOpts) string {
	cmd := "agy"
	if opts.SkipPermissions {
		cmd += " --dangerously-skip-permissions"
	}
	a := modelArgv(opts)
	for i := 0; i+1 < len(a); i += 2 {
		cmd += " " + a[i] + " " + spawner.ShellQuote(a[i+1])
	}
	return cmd + " --conversation " + sessionID
}

// LaunchCmd resumes the minted conversation with the bootstrap prompt as
// its first interactive turn (-i).
func (a *agy) LaunchCmd(sessionID, prompt string, opts harness.LaunchOpts) string {
	prompt = harness.WithInjection(prompt, opts.Inject)
	return interactive(sessionID, opts) + " -i " + spawner.ShellQuote(prompt)
}

func (a *agy) ResumeCmd(sessionID string, opts harness.LaunchOpts) string {
	cmd := interactive(sessionID, opts)
	if opts.Inject != "" {
		cmd += " -i " + spawner.ShellQuote(harness.WithInjection("", opts.Inject))
	}
	return cmd
}

func skipPermissionsArgv(prompt string, opts harness.LaunchOpts) []string {
	return append([]string{"-p", prompt, "--dangerously-skip-permissions"}, modelArgv(opts)...)
}

func (a *agy) SkipPermissionsRun(prompt string, opts harness.LaunchOpts) error {
	return SkipPermissionsRunner(prompt, opts)
}

func runSkipPermissions(prompt string, opts harness.LaunchOpts) error {
	cmd := exec.Command("agy", skipPermissionsArgv(prompt, opts)...)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Run()
}

// DefersCloseoutInAutoRun: agy's run_command can move a long command to
// the background and the headless run can end its turn on it, which would
// cut an inline `flow done` sweep short. The supervisor sweeps after the
// run exits instead (see harness.CloseoutDeferrer), as for Codex and prx.
func (a *agy) DefersCloseoutInAutoRun() bool { return true }

// AutoRunArgv continues the minted conversation headlessly. agy prints the
// final response to stdout, which the supervisor already captures in the
// run log, so LastMessagePath has no equivalent and is ignored.
func (a *agy) AutoRunArgv(sessionID, prompt string, opts harness.LaunchOpts) []string {
	prompt = harness.WithInjection(prompt, opts.Inject)
	argv := []string{"agy", "--conversation", sessionID}
	if opts.SkipPermissions {
		argv = append(argv, "--dangerously-skip-permissions")
	}
	argv = append(argv, modelArgv(opts)...)
	return append(argv, "-p", prompt)
}

// runningSessionRe matches a resumed conversation on an agy command line
// (`--conversation <id>`, `--resume <id>`, `-r <id>`, or the `=` forms).
var runningSessionRe = regexp.MustCompile(`(?:^|\s)(?:--conversation|--resume|-r)[=\s]+([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})\b`)

// agyCommandRe requires the agy binary itself as the command's program.
var agyCommandRe = regexp.MustCompile(`(?:^|[\s/])agy(?:\s|$)`)

func (a *agy) LiveSessionIDs() (map[string]int, error) {
	out, err := PSRunner()
	if err != nil {
		return nil, err
	}
	live := map[string]int{}
	for _, line := range strings.Split(string(out), "\n") {
		if !agyCommandRe.MatchString(line) {
			continue
		}
		seen := map[string]bool{}
		for _, m := range runningSessionRe.FindAllStringSubmatch(line, -1) {
			id := strings.ToLower(m[1])
			if !seen[id] {
				live[id]++
				seen[id] = true
			}
		}
	}
	return live, nil
}

func runPS() ([]byte, error) { return exec.Command("ps", "-axo", "pid,command").Output() }

// SkillInstallPath: agy discovers global skills under
// ~/.gemini/config/skills/<name>/SKILL.md.
func (a *agy) SkillInstallPath() (string, error) {
	d, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "skills", "flow", "SKILL.md"), nil
}

func (a *agy) SkillVersionPath() (string, error) {
	p, err := a.SkillInstallPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "VERSION"), nil
}

func (a *agy) InstallSkill(files fs.FS) error {
	p, err := a.SkillInstallPath()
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
		return os.WriteFile(target, content, 0o644)
	})
}

// UninstallSkill removes the skill dir. The hook plugin is removed by the
// Uninstall*Hook methods (flow skill uninstall runs them for every
// non-plugin harness).
func (a *agy) UninstallSkill() error {
	p, err := a.SkillInstallPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Dir(p)); os.IsNotExist(err) {
		return nil
	}
	return os.RemoveAll(filepath.Dir(p))
}
