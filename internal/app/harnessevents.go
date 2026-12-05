package app

import (
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"flow/internal/harness"
)

// Harness event log: every flow hook appends one line per lifecycle event
// to $FLOW_ROOT/harness/events/<session_id>.jsonl, in one shape for every
// harness. `flow harness-status` replays it into a task STATE
// (harnessstatus.go). Keyed by session id so a hook never opens flow.db
// for it; the evaluator maps task → session id.
//
// Normalized kinds and where they come from:
//
//	session-start  SessionStart (all three harnesses)
//	turn-start     UserPromptSubmit (claude, codex); agy PreInvocation with invocationNum 0
//	tool-start     PreToolUse (claude, codex)
//	tool-end       PostToolUse (claude, codex)
//	step           agy PreInvocation after the first: the previous step (model or tool) ended
//	turn-end       Stop (all three); Claude StopFailure, with error set
//
// Recording never fails a hook: every error is swallowed.

const (
	evSessionStart = "session-start"
	evTurnStart    = "turn-start"
	evToolStart    = "tool-start"
	evToolEnd      = "tool-end"
	evStep         = "step"
	evTurnEnd      = "turn-end"
)

// harnessEvent is one line of the event log.
type harnessEvent struct {
	TS      string `json:"ts"`
	Kind    string `json:"kind"`
	Harness string `json:"harness,omitempty"`
	Tool    string `json:"tool,omitempty"`
	ToolID  string `json:"tool_id,omitempty"`
	PID     int    `json:"pid,omitempty"`
	// Origin (turn-start only): who started the turn — "user" (typed),
	// "wake" (a flow bus notice), "keepup" (a supervisor line) or "auto"
	// (an auto run). Idle after a user-typed turn waits on that user.
	Origin string `json:"origin,omitempty"`
	// Summary (tool-start only): a redacted, allowlisted gist of the call
	// (toolInputSummary) — never the raw tool input. It lets a supervisor
	// spare side-effecting calls. Logs written before this field existed
	// carried the raw input as "input"; that key is no longer decoded and
	// is dropped when the log is rewritten (scrubLegacyHarnessEvents).
	Summary string `json:"summary,omitempty"`
	// Error (turn-end only): the API error that ended the turn (Claude's
	// StopFailure: "rate_limit", "overloaded", "server_error", ...);
	// ErrorMsg is its one-line message ("You've hit your weekly limit ·
	// resets ..."). Empty for a turn that ended normally.
	Error    string `json:"error,omitempty"`
	ErrorMsg string `json:"error_msg,omitempty"`
	// Snap (snapshot only): the replayed state of the events a compaction
	// folded away (compactHarnessEvents).
	Snap *eventSnapshot `json:"snap,omitempty"`
}

// toolInputSummary is a short, safe gist of a tool call: for a shell
// command the program and up to two subcommand words per pipeline
// segment ("git push", "terraform apply"); for a file tool its path; for
// a URL its host. Flags, arguments, quoted strings and anything shaped
// like a secret are dropped, so a token in a command line never reaches
// the event log. ≤ 120 chars.
func toolInputSummary(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	s := ""
	for _, k := range []string{"command", "cmd"} {
		switch x := m[k].(type) {
		case string:
			s = commandSummary(x)
		case []any:
			var argv []string
			for _, e := range x {
				if es, ok := e.(string); ok {
					argv = append(argv, es)
				}
			}
			s = argvSummary(argv)
		}
		if s != "" {
			break
		}
	}
	if s == "" {
		for _, k := range []string{"file_path", "notebook_path", "path"} {
			if v, ok := m[k].(string); ok && v != "" {
				s = strings.Join(strings.Fields(v), " ")
				break
			}
		}
	}
	if s == "" {
		if v, ok := m["url"].(string); ok {
			if u, err := url.Parse(v); err == nil {
				s = u.Hostname()
			}
		}
	}
	s = scrubSecrets(s)
	if r := []rune(s); len(r) > 120 {
		s = string(r[:120])
	}
	return s
}

var (
	// shellSeparators splits a command line into pipeline / list segments.
	shellSeparators = regexp.MustCompile(`\s*(?:&&|\|\||;|\||\n)\s*`)
	// programWord is an allowlisted program name (basename).
	programWord = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,31}$`)
	// subcommandWord is an allowlisted subcommand ("push", "auth", "apply").
	subcommandWord = regexp.MustCompile(`^[a-z][a-z0-9-]{0,19}$`)
	// secretPatterns are token shapes scrubbed from whatever survives the
	// allowlist (file paths, mostly) as a second line of defence.
	secretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)bearer\s+\S+`),
		regexp.MustCompile(`(?i)(authorization|token|passw(or)?d|secret|api[_-]?key)\s*[=:]\s*\S+`),
		regexp.MustCompile(`xox[abposr]-[A-Za-z0-9-]+`),
		regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{8,}`),
		regexp.MustCompile(`github_pat_[A-Za-z0-9_]+`),
		regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{8,}`),
		regexp.MustCompile(`\bA[KS]IA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9._-]+`),
		regexp.MustCompile(`[A-Za-z0-9+_=-]{32,}`),
	}
)

// scrubSecrets replaces anything token-shaped in s with [redacted].
func scrubSecrets(s string) string {
	for _, re := range secretPatterns {
		s = re.ReplaceAllString(s, "[redacted]")
	}
	return s
}

func looksSecret(w string) bool { return scrubSecrets(w) != w }

// commandSummary summarizes a shell command line segment by segment.
func commandSummary(cmd string) string {
	var parts []string
	for _, seg := range shellSeparators.Split(cmd, -1) {
		var words []string
		for _, w := range strings.Fields(seg) {
			words = append(words, strings.Trim(w, `"'()`+"`"))
		}
		if p := argvSummary(words); p != "" {
			parts = append(parts, p)
		}
		if len(parts) == 4 {
			break
		}
	}
	return strings.Join(parts, " · ")
}

// argvSummary is the program (basename) plus up to two leading
// subcommand words of argv; env assignments and wrappers are skipped and
// `sh -c "<script>"` recurses into the script.
func argvSummary(argv []string) string {
	i := 0
	for i < len(argv) {
		w := argv[i]
		if strings.Contains(w, "=") && !strings.HasPrefix(w, "-") {
			i++ // FOO=bar prefix
			continue
		}
		switch w {
		case "sudo", "env", "time", "nohup", "exec", "command", "":
			i++
			continue
		}
		break
	}
	if i >= len(argv) {
		return ""
	}
	prog := filepath.Base(argv[i])
	if !programWord.MatchString(prog) || looksSecret(prog) {
		return ""
	}
	rest := argv[i+1:]
	switch prog {
	case "sh", "bash", "zsh", "dash":
		if len(rest) >= 2 && strings.HasPrefix(rest[0], "-") && strings.Contains(rest[0], "c") {
			return commandSummary(strings.Join(rest[1:], " "))
		}
	}
	out := []string{prog}
	for _, w := range rest {
		if len(out) == 3 || !subcommandWord.MatchString(w) || looksSecret(w) {
			break
		}
		out = append(out, w)
	}
	return strings.Join(out, " ")
}

// harnessEventsOff disables recording (tests of unrelated hooks, or a user
// opt-out).
const harnessEventsOffEnv = "FLOW_NO_HARNESS_EVENTS"

// harnessNow is the recorder clock (tests pin it).
var harnessNow = time.Now

// harnessPID resolves the harness process that ran the hook (tests pin it).
var harnessPID = findHarnessAncestor

func harnessEventsDir() string {
	root, err := flowRoot()
	if err != nil {
		return ""
	}
	return filepath.Join(root, "harness", "events")
}

// harnessEventsPath is the event log of session sid ("" when unknown).
func harnessEventsPath(sid string) string {
	d := harnessEventsDir()
	if d == "" || sid == "" || strings.ContainsAny(sid, `/\`) {
		return ""
	}
	return filepath.Join(d, sid+".jsonl")
}

// recordHarnessEvent appends kind for the hook's session. The harness pid
// is looked up only on session-start and turn-start (a ps call), keeping
// the per-tool hooks cheap.
func recordHarnessEvent(kind string, p hookPayload) {
	recordHarnessEventOrigin(kind, p, "")
}

// turnOrigin classifies who typed a turn's prompt.
func turnOrigin(prompt string, auto bool) string {
	switch {
	case auto:
		return "auto"
	case strings.Contains(prompt, harness.WakeMarker) || strings.Contains(prompt, "flow-bus:"):
		return "wake"
	case strings.HasPrefix(strings.TrimSpace(strings.ToLower(prompt)), "keepup") ||
		strings.Contains(strings.ToLower(prompt), "keepup here"):
		return "keepup"
	}
	return "user"
}

// turnFailed is recordHarnessEventOrigin's origin for a turn-end that an
// API error caused (stop-failure only): the payload's error is recorded.
const turnFailed = "failed"

func recordHarnessEventOrigin(kind string, p hookPayload, origin string) {
	if os.Getenv(harnessEventsOffEnv) != "" {
		return
	}
	path := harnessEventsPath(currentSessionID())
	if path == "" {
		return
	}
	ev := harnessEvent{TS: harnessNow().UTC().Format(time.RFC3339Nano), Kind: kind,
		Harness: hookHarnessName(p), Tool: p.ToolName, ToolID: p.ToolUseID}
	if kind == evTurnStart {
		ev.Origin = origin
	}
	if kind == evToolStart {
		ev.Summary = toolInputSummary(p.ToolInput)
	}
	if kind == evTurnEnd && origin == turnFailed {
		ev.Error, ev.ErrorMsg = hsOneLine(p.Error, 40), hsOneLine(p.LastAssistantMessage, 160)
		if ev.Error == "" {
			ev.Error = "unknown"
		}
	}
	if kind == evSessionStart || kind == evTurnStart {
		ev.PID = harnessPID()
	}
	appendHarnessEvent(path, ev)
}

// hookHarnessName names the harness that ran the hook when the payload
// tells ("" otherwise; the task row's harness column is authoritative).
func hookHarnessName(hookPayload) string {
	if hookIsAntigravity() {
		return "antigravity"
	}
	return ""
}

// findHarnessAncestor walks up from the hook's parent past shells (hooks
// run via `sh -c`, which may or may not exec) to the harness process.
func findHarnessAncestor() int {
	pid := os.Getppid()
	for i := 0; i < 4 && pid > 1; i++ {
		out, err := exec.Command("ps", "-o", "ppid=,comm=", "-p", strconv.Itoa(pid)).Output()
		if err != nil {
			return 0
		}
		f := strings.Fields(strings.TrimSpace(string(out)))
		if len(f) < 2 {
			return 0
		}
		comm := filepath.Base(strings.Join(f[1:], " "))
		switch strings.TrimPrefix(comm, "-") {
		case "sh", "bash", "zsh", "dash", "fish", "env":
			next, err := strconv.Atoi(f[0])
			if err != nil {
				return 0
			}
			pid = next
			continue
		}
		return pid
	}
	return 0
}
