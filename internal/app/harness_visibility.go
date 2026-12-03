package app

import "flow/internal/flowdb"

// A NULL harness on a bound legacy task denotes Claude. A task with no
// session has not selected a harness yet, so its harness is unknown.
func taskHarnessLabel(t *flowdb.Task) string {
	if t.Harness.Valid && t.Harness.String != "" {
		return t.Harness.String
	}
	if t.SessionID.Valid && t.SessionID.String != "" {
		return "claude"
	}
	return "unknown"
}
