package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Antigravity (agy) hooks speak their own protocol. flow's handlers are
// written against Claude Code's payloads and outputs, so this file
// translates at both ends:
//
//   - in: readHookPayload decodes agy's camelCase payload (conversationId,
//     lastUserInput, continuationActive, toolCall.id) into hookPayload.
//   - out: emitHookContext writes {"injectSteps":[{"systemMessage":…}]}
//     and a Stop "block" becomes {"decision":"continue","reason":…}; a
//     handler that says nothing still answers {} (cmdHook).
//
// agy has no UserPromptSubmit event. flow installs its prompt handler on
// PreInvocation (before every model call) and acts once per turn, on
// invocationNum 0 (agyNewTurn). agy fires SessionStart for new
// conversations only, so the prompt handler also re-injects the session-start context on the first
// turn of a relaunched agy process (`flow do` resume, or the first turn of
// a `flow do` spawn, whose conversation was minted by a probe that saw
// SessionStart while still unbound).

// agyHookPayload is the subset of agy's hook input flow reads.
type agyHookPayload struct {
	ConversationID     string `json:"conversationId"`
	HookEventName      string `json:"hookEventName"`
	LastUserInput      string `json:"lastUserInput"`
	InvocationNum      *int   `json:"invocationNum"`
	ContinuationActive bool   `json:"continuationActive"`
	ToolCall           struct {
		ID string `json:"id"`
	} `json:"toolCall"`
}

// agyPayload is the decoded agy payload of the running hook (nil when the
// hook was not invoked by agy).
var agyPayload *agyHookPayload

// hookWrote records that the running hook handler wrote its JSON answer.
var hookWrote bool

// hookIsAntigravity reports whether the running hook was invoked by agy.
func hookIsAntigravity() bool { return agyPayload != nil }

// translateAntigravityPayload fills p from an agy payload. A payload is
// agy's when it carries conversationId and no Claude/Codex session_id.
// HookEventName stays empty: it marks a Claude hook for the duplicate-copy
// guard, which never applies to agy.
func translateAntigravityPayload(raw []byte, p *hookPayload) {
	if p.SessionID != "" {
		return
	}
	var a agyHookPayload
	if json.Unmarshal(raw, &a) != nil || a.ConversationID == "" {
		return
	}
	agyPayload = &a
	p.SessionID = strings.ToLower(a.ConversationID)
	p.Prompt = a.LastUserInput
	p.StopHookActive = a.ContinuationActive
	p.ToolUseID = a.ToolCall.ID
	if a.HookEventName == "SessionStart" {
		p.Source = "startup"
	}
}

// emitAntigravityContext writes ctx in agy's output shape for event.
func emitAntigravityContext(event, ctx string) int {
	if event == "Stop" {
		// agy's Stop output has no context field: text reaches the agent
		// only by continuing the loop (same as Codex).
		return emitStopBlock(ctx)
	}
	return writeHookJSON(map[string]any{
		"injectSteps": []any{map[string]any{"systemMessage": map[string]any{"systemMessage": ctx}}},
	})
}

func writeHookJSON(out map[string]any) int {
	hookWrote = true
	if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
		fmt.Fprintf(os.Stderr, "error: encode hook json: %v\n", err)
		return 1
	}
	return 0
}

// agyStateDir keeps per-conversation hook state: the agy process last seen
// and the last turn the prompt handler acted on.
func agyStateDir() (string, error) {
	root, err := flowRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "hooks", "antigravity"), nil
}

type agyState struct {
	PID  int    `json:"pid,omitempty"`
	Turn string `json:"turn,omitempty"`
}

func agyStatePath(sid string) (string, error) {
	if sid == "" || strings.ContainsAny(sid, `/\`) || strings.Contains(sid, "..") {
		return "", fmt.Errorf("bad session id %q", sid)
	}
	dir, err := agyStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, sid+".json"), nil
}

// readAgyState returns the conversation's state; known=false when flow
// has never recorded it.
func readAgyState(sid string) (s agyState, known bool) {
	p, err := agyStatePath(sid)
	if err != nil {
		return s, false
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return s, false
	}
	return s, json.Unmarshal(raw, &s) == nil
}

func writeAgyState(sid string, s agyState) {
	p, err := agyStatePath(sid)
	if err != nil {
		return
	}
	if os.MkdirAll(filepath.Dir(p), 0o755) != nil {
		return
	}
	raw, _ := json.Marshal(s)
	tmp := p + ".tmp"
	if os.WriteFile(tmp, raw, 0o644) == nil {
		_ = os.Rename(tmp, p)
	}
}

// agyProcessID returns the pid of the agy process running this hook (0
// when unknown). Tests replace it.
var agyProcessID = findAgyAncestor

// findAgyAncestor walks up from the hook's parent (agy runs hooks via
// `sh -c`, which may or may not exec) to the first process named agy.
func findAgyAncestor() int {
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
		if filepath.Base(strings.Join(f[1:], " ")) == "agy" {
			return pid
		}
		ppid, err := strconv.Atoi(f[0])
		if err != nil {
			return 0
		}
		pid = ppid
	}
	return 0
}

// agyRecordProcess records the agy process now hosting conversation sid,
// so the prompt handler doesn't treat its next turn as a relaunch.
func agyRecordProcess(sid string) {
	pid := agyProcessID()
	if sid == "" || pid == 0 {
		return
	}
	s, _ := readAgyState(sid)
	s.PID = pid
	writeAgyState(sid, s)
}

// agyNewTurn reports whether this PreInvocation call is the first model
// call of a turn, i.e. whether the prompt handler should act. agy numbers
// a turn's model calls from 0 (invocationNum). initialNumSteps is NOT a
// turn key: live agy (1.5.20) sends the step count before each model
// call, so it grows within a turn. A payload without invocationNum falls
// back to recording the latest user input and acting when it changes.
func agyNewTurn(sid string) bool {
	if agyPayload == nil || sid == "" {
		return true
	}
	if agyPayload.InvocationNum != nil {
		return *agyPayload.InvocationNum == 0
	}
	sum := sha256.Sum256([]byte(agyPayload.LastUserInput))
	turn := hex.EncodeToString(sum[:8])
	s, _ := readAgyState(sid)
	if s.Turn == turn {
		return false
	}
	s.Turn = turn
	writeAgyState(sid, s)
	return true
}

// agyRelaunched reports whether conversation sid is now hosted by an agy
// process flow hasn't seen it in (the first turn of a `flow do` spawn,
// whose conversation a probe minted, or of a resume), and records the
// process. false when the process can't be identified.
func agyRelaunched(sid string) bool {
	pid := agyProcessID()
	if sid == "" || pid == 0 {
		return false
	}
	s, _ := readAgyState(sid)
	if s.PID == pid {
		return false
	}
	s.PID = pid
	writeAgyState(sid, s)
	return true
}
