package app

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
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
//	turn-end       Stop (all three)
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
	// Input (tool-start only): the tool's command / path, ≤ 200 chars —
	// lets a supervisor spare side-effecting calls.
	Input string `json:"input,omitempty"`
}

// toolInputSummary is a tool call's command or path, ≤ 200 chars.
func toolInputSummary(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	for _, k := range []string{"command", "cmd", "file_path", "path", "url", "pattern", "description", "prompt"} {
		if v, ok := m[k]; ok {
			s := ""
			switch x := v.(type) {
			case string:
				s = x
			case []any:
				for _, e := range x {
					if es, ok := e.(string); ok {
						s += es + " "
					}
				}
			}
			s = strings.Join(strings.Fields(s), " ")
			if len([]rune(s)) > 200 {
				s = string([]rune(s)[:200])
			}
			if s != "" {
				return s
			}
		}
	}
	return ""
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

func recordHarnessEventOrigin(kind string, p hookPayload, origin string) {
	if os.Getenv(harnessEventsOffEnv) != "" {
		return
	}
	path := harnessEventsPath(currentSessionID())
	if path == "" {
		return
	}
	ev := harnessEvent{TS: harnessNow().UTC().Format(time.RFC3339Nano), Kind: kind,
		Harness: hookHarnessName(p), Tool: p.ToolName, ToolID: p.ToolUseID, Origin: origin}
	if kind == evToolStart {
		ev.Input = toolInputSummary(p.ToolInput)
	}
	if kind == evSessionStart || kind == evTurnStart {
		ev.PID = harnessPID()
	}
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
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

// readHarnessEvents loads session sid's event log (nil when none).
func readHarnessEvents(sid string) []harnessEvent {
	path := harnessEventsPath(sid)
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []harnessEvent
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		var ev harnessEvent
		if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Kind != "" {
			out = append(out, ev)
		}
	}
	return out
}
