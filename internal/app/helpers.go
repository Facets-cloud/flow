package app

import (
	"database/sql"
	"errors"
	"flag"
	"flow/internal/flowdb"
	"fmt"
	"os"
)

// flagSet creates a named flag.FlagSet that prints errors instead of exiting.
func flagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	return fs
}

// currentSessionID returns this process's harness session id, or ""
// if not running inside any known harness. Inside a hook the stdin
// payload's session_id wins; otherwise probes every implemented
// harness's session-id env var and returns the one that's set.
func currentSessionID() string {
	if hookSessionID != "" {
		return hookSessionID
	}
	if h := ambientHarness(); h != nil {
		return os.Getenv(h.SessionIDEnvVar())
	}
	return ""
}

// currentSessionTask returns the task bound to this Claude session
// via tasks.session_id. Returns sql.ErrNoRows if the current session
// is unbound (dispatch session) or the env var is missing. This is
// the canonical "what task am I on?" lookup — replaces the legacy
// $FLOW_TASK env var.
func currentSessionTask(db *sql.DB) (*flowdb.Task, error) {
	return flowdb.TaskBySessionID(db, currentSessionID())
}

// isNoBindingErr is a small predicate for the dispatch-session case.
// Callers use it to differentiate "no current binding" from real
// scan errors when reverse-looking-up by $CLAUDE_CODE_SESSION_ID.
func isNoBindingErr(err error) bool {
	return errors.Is(err, sql.ErrNoRows)
}

// rejectLeftoverArgs refuses arguments a command's flag parse left over:
// a stray positional, or anything after a `--` terminator. Commands that
// spawn a harness session forward nothing verbatim to it, so a dropped
// `-- --bg` would silently launch the wrong kind of session. Returns 0
// when nothing is left, else 2 (usage error) after printing why.
func rejectLeftoverArgs(cmd string, rest []string) int {
	if len(rest) == 0 {
		return 0
	}
	fmt.Fprintf(os.Stderr,
		"error: flow %s: unexpected argument(s) %q — flow forwards nothing to the harness after `--`; use flow's own flags (e.g. --bg for a background agent, --model/--effort, --dangerously-skip-permissions)\n",
		cmd, rest)
	return 2
}
