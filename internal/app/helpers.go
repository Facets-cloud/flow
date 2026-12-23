package app

import (
	"database/sql"
	"errors"
	"flag"
	"flow/internal/flowdb"
	"flow/internal/harness"
	"fmt"
	"os"
	"strings"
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

// unboundAgentChat distinguishes a chat from terminal and Flow-owned runs.
func unboundAgentChat(bound *flowdb.Task) bool {
	if bound != nil || isAutoRunSession(bound) || os.Getenv(ownerTickEnvVar) != "" {
		return false
	}
	h := ambientHarness()
	if h == nil {
		return false
	}
	switch h.Name() {
	case harness.NameClaude, harness.NameCodex, harness.NameAntigravity:
		return true
	default:
		return false
	}
}

const bindChatHint = `Connect this chat first: run flow add task "Current chat", then flow do --here <slug> using the slug it prints. Then retry.`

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

func isHelpFlag(arg string) bool {
	switch arg {
	case "-h", "--h", "-help", "--help":
		return true
	}
	return false
}

// hasHelpFlag is used only to skip command housekeeping. Each command's
// parser still decides whether a token is help or a flag value.
func hasHelpFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if isHelpFlag(arg) {
			return true
		}
	}
	return false
}

func startsWithHelp(args []string) bool {
	return len(args) > 0 && isHelpFlag(args[0])
}

// parseFlagsAfterName lets a required name or ref be followed by flags.
// A leading help flag goes straight to the flag set to print usage.
func parseFlagsAfterName(fs *flag.FlagSet, args []string) error {
	if args[0] == "--" {
		fmt.Fprintf(os.Stderr, "usage: flow %s <name or ref> [flags] (put the name or ref first)\n", fs.Name())
		return flag.ErrHelp
	}
	if startsWithHelp(args) {
		return fs.Parse(args)
	}
	return fs.Parse(args[1:])
}

// parseFlagsWithRefHelp preserves the initial parse for commands that take
// an optional leading set of flags and a ref. Also recognize help after
// the ref, without changing the meaning of other trailing arguments.
func parseFlagsWithRefHelp(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 && isHelpFlag(fs.Arg(1)) &&
		!consumedFlagTerminator(fs, args[:len(args)-fs.NArg()]) {
		fs.Usage()
		return flag.ErrHelp
	}
	return nil
}

// consumedFlagTerminator walks only the prefix parsed by flag.FlagSet, so a
// literal "--" used as a flag value does not count as a terminator.
func consumedFlagTerminator(fs *flag.FlagSet, prefix []string) bool {
	return flagTerminatorIndex(fs, prefix) < len(prefix)
}

func flagTerminatorIndex(fs *flag.FlagSet, prefix []string) int {
	for i := 0; i < len(prefix); i++ {
		arg := prefix[i]
		if arg == "--" {
			return i
		}
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		name := strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")
		if strings.Contains(name, "=") {
			continue
		}
		f := fs.Lookup(name)
		if f != nil {
			if value, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !value.IsBoolFlag() {
				i++
			}
		}
	}
	return len(prefix)
}

// Reject surplus literal arguments before a second flag parse can apply them.
func rejectMutationTail(fs *flag.FlagSet, args []string) bool {
	if fs.NArg() > 1 && consumedFlagTerminator(fs, args[:len(args)-fs.NArg()]) {
		fmt.Fprintf(os.Stderr, "usage: flow %s [flags] <ref> (put flags before --)\n", fs.Name())
		return true
	}
	return false
}
