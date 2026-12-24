package app

import (
	"errors"
	"flag"
	"flow/internal/flowdb"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode"
)

const progressUsage = `usage: flow progress <percentage> ["<short description>"]`

// cmdProgress implements `flow progress <percentage> ["<short description>"]`
// to report milestone progress on the task bound to the current session.
func cmdProgress(args []string) int {
	fs := flagSet("progress")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Println(progressUsage)
			return 0
		}
		return 2
	}
	rest := fs.Args()
	if len(rest) < 1 || len(rest) > 2 {
		fmt.Fprintln(os.Stderr, progressUsage)
		return 2
	}

	pct, err := strconv.Atoi(rest[0])
	if err != nil || pct < 0 || pct > 100 {
		fmt.Fprintf(os.Stderr, "error: percentage must be an integer between 0 and 100 (got %q)\n", rest[0])
		return 2
	}

	var note any
	var noteStr string
	if len(rest) == 2 {
		noteStr = strings.TrimSpace(rest[1])

		if noteStr == "" {
			fmt.Fprintln(os.Stderr, "error: progress note cannot be empty or whitespace-only")
			return 2
		}

		if strings.IndexFunc(noteStr, func(r rune) bool {
			return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
		}) >= 0 {
			fmt.Fprintln(os.Stderr, "error: progress note must be a single line without tabs")
			return 2
		}

		note = noteStr
	}

	db, err := openBusDB()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	defer db.Close()

	task, err := currentSessionTask(db)
	if isNoBindingErr(err) {
		fmt.Fprintln(os.Stderr, "error: no task is associated with the current session (run from a task-bound session, or bind with `flow do --here <slug>`)")
		return 1
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: resolve session task: %v\n", err)
		return 1
	}

	now := flowdb.NowISO()
	if _, err := db.Exec(
		`UPDATE tasks SET progress = ?, progress_note = ?, updated_at = ? WHERE slug = ?`,
		pct, note, now, task.Slug,
	); err != nil {
		fmt.Fprintf(os.Stderr, "error: update progress: %v\n", err)
		return 1
	}

	if noteStr != "" {
		fmt.Printf("%s: progress %d%% · %s\n", task.Slug, pct, noteStr)
	} else {
		fmt.Printf("%s: progress %d%%\n", task.Slug, pct)
	}
	return 0
}
