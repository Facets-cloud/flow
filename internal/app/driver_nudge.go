package app

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"flow/internal/harness"
)

const driverNudgeAt = 8

func driverNudgePath(p hookPayload) string {
	sid := p.SessionID
	if hookIsAntigravity() || p.AgentID != "" || sid == "" || strings.ContainsAny(sid, `/\`) {
		return ""
	}
	if dir := hooksStateDir(); dir != "" {
		return filepath.Join(dir, "driver-nudge", sid+".turn")
	}
	return ""
}

func resetDriverNudge(p hookPayload) {
	if path := driverNudgePath(p); path != "" {
		_ = os.RemoveAll(path)
	}
}

func driverNudgeContext(p hookPayload) string {
	work, handoff := driverWorkCall(p)
	if !work && !handoff {
		return ""
	}
	path := driverNudgePath(p)
	if path == "" || headlessClaude() || isAutoRunSession(nil) {
		return ""
	}
	t := lookupBoundTask()
	// PR #268 treats every bound, attended session as a driver, including
	// older tasks without a driver tag. An empty harness is legacy Claude.
	if t == nil || t.Kind == "playbook_run" || isAutoRunSession(t) {
		return ""
	}
	if name := sessionHarness(t); name != "" && name != harness.NameClaude {
		return ""
	}
	if recordDriverWork(path, p.ToolUseID, handoff) {
		return "You are a driver."
	}
	return ""
}

// Claim one of eight slots atomically, without making parallel tool hooks
// wait on a lock. Each slot stores the tool ID as a symlink target (read
// with Readlink only), so a duplicate cannot claim another slot.
func recordDriverWork(path, toolID string, handoff bool) bool {
	if os.MkdirAll(path, 0o700) != nil {
		return false
	}
	handedOff := filepath.Join(path, "handoff")
	if handoff {
		_ = os.Symlink("1", handedOff)
		return false
	}
	if _, err := os.Lstat(handedOff); !os.IsNotExist(err) {
		return false
	}
	id := "tool-" + hex.EncodeToString([]byte(toolID))
	for i := 1; i <= driverNudgeAt; i++ {
		slot := filepath.Join(path, strconv.Itoa(i))
		err := os.Symlink(id, slot)
		if err == nil {
			if i != driverNudgeAt {
				return false
			}
			_, err = os.Lstat(handedOff)
			return os.IsNotExist(err)
		}
		if !os.IsExist(err) {
			return false
		}
		previous, err := os.Readlink(slot)
		if err != nil || (toolID != "" && previous == id) {
			return false
		}
	}
	return false
}

// PreToolUse sees the launch request before its result. Treat a handoff
// tool call as a handoff for the rest of this turn.
func driverWorkCall(p hookPayload) (work, handoff bool) {
	switch p.ToolName {
	case "Agent", "Task":
		return false, true
	case "Bash":
		var input struct{ Command string }
		if json.Unmarshal(p.ToolInput, &input) != nil {
			return false, false
		}
		return driverShellWork(input.Command)
	case "Read", "Glob", "Grep", "Edit", "MultiEdit", "Write", "NotebookEdit", "WebFetch", "WebSearch":
		return true, false
	}
	return strings.HasPrefix(p.ToolName, "mcp__"), false
}

func driverShellWork(command string) (work, handoff bool) {
	for _, segment := range shellSeparators.Split(command, -1) {
		for _, cmd := range strings.Split(commandSummary(segment), " · ") {
			words := strings.Fields(cmd)
			if len(words) == 0 {
				continue
			}
			if words[0] == "flow" && len(words) > 1 {
				switch words[1] {
				case "do":
					here := false
					for _, word := range strings.Fields(segment) {
						switch strings.Trim(word, `"'`) {
						case "--auto":
							return false, true
						case "--here":
							here = true
						}
					}
					if !here {
						return false, true
					}
					continue
				case "auto", "run":
					return false, true
				case "status", "harness-status", "inbox", "init", "skill", "hook", "show", "list", "watch":
					continue
				}
			}
			work = true
		}
	}
	return work, false
}
