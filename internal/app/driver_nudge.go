package app

import "flow/internal/harness"

const driverToolReminder = "PS: You are a driver and you made a tool call."

// The caller has already excluded subagents. Every attended bound session
// is a driver, including older tasks without a driver tag.
func driverNudgeContext(p hookPayload) string {
	if p.SessionID == "" || hookIsAntigravity() || headlessClaude() || isAutoRunSession(nil) {
		return ""
	}
	task := lookupBoundTask()
	if task == nil || task.Kind == "playbook_run" || isAutoRunSession(task) {
		return ""
	}
	// Older Claude tasks can have no harness pin.
	if name := sessionHarness(task); name != "" && name != harness.NameClaude {
		return ""
	}
	return driverToolReminder
}
