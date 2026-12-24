package app

import (
	"database/sql"
	"errors"
	"flag"
	"flow/internal/flowdb"
	"flow/internal/spawner"
	"fmt"
	"os"
	"strings"
	"time"
)

// cmdUpdate dispatches `flow update task|project`. The command is the
// canonical lane for in-place field edits — including legacy field
// setters (priority, due-date, waiting) that used to have their own
// top-level mini-commands.
func cmdUpdate(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "error: update requires 'task' or 'project' and a ref")
		return 2
	}
	switch args[0] {
	case "task":
		return cmdUpdateTask(args[1:])
	case "project":
		return cmdUpdateProject(args[1:])
	}
	fmt.Fprintf(os.Stderr, "error: unknown update target %q (expected 'task' or 'project')\n", args[0])
	return 2
}

// Reject an option in the reference slot while permitting literal dash-prefixed refs.
func parseUpdateFlags(fs *flag.FlagSet, args []string) bool {
	dashRef := strings.HasPrefix(args[0], "-")
	name, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(args[0], "-"), "-"), "=")
	if !dashRef || fs.Lookup(name) == nil {
		if err := parseFlagsAfterName(fs, args); err != nil {
			return false
		}
		if !dashRef || fs.NArg() == 0 {
			return true
		}
	}
	fmt.Fprintf(os.Stderr, "usage: flow %s <ref> [flags] (put the ref first)\n", fs.Name())
	return false
}

// cmdUpdateTask implements `flow update task <ref> [--work-dir <path>]
// [--mkdir] [--status <s>] [--assignee <name>] [--due-date <date>]
// [--waiting ...] [--tag ...]`. At least one field-changing flag
// must be given.
//
// Status accepts any of backlog|in-progress|done. The session_id
// invariant (only backlog may have NULL session_id) is enforced
// here: setting --status to a non-backlog value on a task without a
// session_id errors with a pointer to `flow do` / `flow do --here`,
// which are the supported paths to attach a session.
//
// There is no --session-id flag here: that lane was removed in
// favor of `flow do --here` (in-session bind via
// $CLAUDE_CODE_SESSION_ID), which prevents wrong-session attachment
// by construction.
func cmdUpdateTask(args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "error: update task requires a task ref")
		return 2
	}
	ref := args[0]
	fs := flagSet("update task")
	workDir := fs.String("work-dir", "", "new absolute work directory")
	mkdir := fs.Bool("mkdir", false, "create --work-dir if it does not exist")
	freshMove := fs.Bool("fresh", false, "with --work-dir: detach the task's session (kept in history) so it can move; the next flow do starts a new session there")
	status := fs.String("status", "", "new status: backlog|in-progress|done")
	priority := fs.String("priority", "", "new priority: high|medium|low")
	assignee := fs.String("assignee", "", "new assignee (use \"\" to keep, --clear-assignee to clear)")
	clearAssignee := fs.Bool("clear-assignee", false, "clear the assignee (back to default = self)")
	dueDate := fs.String("due-date", "", "new due date (YYYY-MM-DD, today, tomorrow, monday, 3d)")
	clearDue := fs.Bool("clear-due", false, "clear the due date")
	waiting := fs.String("waiting", "", "set waiting_on freeform note (\"<who or what>\")")
	clearWaiting := fs.Bool("clear-waiting", false, "clear waiting_on")
	var addTags stringSliceFlag
	fs.Var(&addTags, "tag", "add a tag (repeatable: --tag foo --tag bar)")
	var removeTags stringSliceFlag
	fs.Var(&removeTags, "remove-tag", "remove a tag (repeatable)")
	clearTags := fs.Bool("clear-tags", false, "remove all tags from the task")
	project := fs.String("project", "", "move the task into this project (work_dir is unchanged)")
	clearProject := fs.Bool("clear-project", false, "detach the task from its project (make it floating)")
	if !parseUpdateFlags(fs, args) {
		return 2
	}
	if *mkdir && *workDir == "" {
		fmt.Fprintln(os.Stderr, "error: --mkdir requires --work-dir <path>")
		return 2
	}
	if *freshMove && *workDir == "" {
		fmt.Fprintln(os.Stderr, "error: --fresh requires --work-dir <path> (it detaches the session so the task can move)")
		return 2
	}
	anyField := *workDir != "" || *status != "" || *priority != "" ||
		*assignee != "" || *clearAssignee || *dueDate != "" || *clearDue ||
		*waiting != "" || *clearWaiting ||
		len(addTags) > 0 || len(removeTags) > 0 || *clearTags ||
		*project != "" || *clearProject
	if !anyField {
		fmt.Fprintln(os.Stderr, "error: give at least one of --work-dir, --status, --priority, --assignee, --clear-assignee, --due-date, --clear-due, --waiting, --clear-waiting, --tag, --remove-tag, --clear-tags, --project, --clear-project")
		return 2
	}

	if *status != "" && !isValidStatus(*status) {
		fmt.Fprintf(os.Stderr,
			"error: --status must be backlog|in-progress|done (got %q)\n", *status)
		return 2
	}

	if *priority != "" && !isValidPriority(*priority) {
		fmt.Fprintf(os.Stderr,
			"error: --priority must be high|medium|low (got %q)\n", *priority)
		return 2
	}

	if *clearAssignee && *assignee != "" {
		fmt.Fprintln(os.Stderr, "error: --assignee and --clear-assignee are mutually exclusive")
		return 2
	}
	if *clearDue && *dueDate != "" {
		fmt.Fprintln(os.Stderr, "error: --due-date and --clear-due are mutually exclusive")
		return 2
	}
	if *clearWaiting && *waiting != "" {
		fmt.Fprintln(os.Stderr, "error: --waiting and --clear-waiting are mutually exclusive")
		return 2
	}
	if *clearProject && *project != "" {
		fmt.Fprintln(os.Stderr, "error: --project and --clear-project are mutually exclusive")
		return 2
	}
	if *clearTags && len(removeTags) > 0 {
		fmt.Fprintln(os.Stderr, "error: --clear-tags and --remove-tag are mutually exclusive (clear-tags removes everything anyway)")
		return 2
	}

	var absWorkDir string
	if *workDir != "" {
		abs, err := resolveWorkDir(*workDir, *mkdir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		absWorkDir = abs
	}

	var dueParsed string
	if *dueDate != "" {
		d, err := parseDueDate(*dueDate, time.Now())
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: --due-date: %v\n", err)
			return 2
		}
		dueParsed = d.Format("2006-01-02")
	}

	dbPath, err := flowDBPath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	db, err := flowdb.OpenDB(dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: open db: %v\n", err)
		return 1
	}
	defer db.Close()

	task, err := ResolveTask(db, ref, true)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			fmt.Fprintf(os.Stderr, "error: task %q not found\n", ref)
			return 1
		}
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}

	now := flowdb.NowISO()
	if *project != "" {
		p, err := flowdb.GetProject(db, *project)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				fmt.Fprintf(os.Stderr, "error: project %q not found\n", *project)
				return 1
			}
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		if _, err := db.Exec(`UPDATE tasks SET project_slug=?, updated_at=? WHERE slug=?`,
			p.Slug, now, task.Slug); err != nil {
			fmt.Fprintf(os.Stderr, "error: update project: %v\n", err)
			return 1
		}
		fmt.Printf("project → %s\n", p.Slug)
	}
	if *clearProject {
		if _, err := db.Exec(`UPDATE tasks SET project_slug=NULL, updated_at=? WHERE slug=?`,
			now, task.Slug); err != nil {
			fmt.Fprintf(os.Stderr, "error: clear project: %v\n", err)
			return 1
		}
		fmt.Println("project → (none, floating)")
	}
	if absWorkDir != "" {
		// Invariant: any task with a session_id has work_dir ==
		// the cwd that session was created at. Allow a work_dir
		// change while a session is bound ONLY when the new
		// path satisfies the invariant (i.e. the harness's on-disk
		// transcript actually lives there). That makes "fix an
		// invariant-violating row" a supported path: the user
		// points work_dir at the cwd the harness was really
		// started in.
		bound := task.SessionID.Valid && task.SessionID.String != ""
		if absWorkDir != task.WorkDir && bound && *freshMove {
			if rc := detachSessionForMove(db, task, now); rc != 0 {
				return rc
			}
		} else if absWorkDir != task.WorkDir && bound {
			h, hErr := harnessForTask(task)
			if hErr != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", hErr)
				return 1
			}
			if err := h.ValidateSession(absWorkDir, task.SessionID.String); err != nil {
				fmt.Fprintf(os.Stderr,
					"error: can't move task %q's work_dir to %q while session %s is attached — the harness transcript isn't there:\n"+
						"  %v\n"+
						"to keep the session, point work_dir at where the harness was actually started.\n"+
						"to move the task anyway, re-run with --fresh: the session is detached (kept in the task's session history) and the next `flow do %s` starts a new one in the new directory:\n"+
						"  flow update task %s --work-dir %s --fresh\n",
					task.Slug, absWorkDir, task.SessionID.String, err, task.Slug, task.Slug, spawner.ShellQuote(absWorkDir))
				return 1
			}
		}
		if _, err := db.Exec(
			`UPDATE tasks SET work_dir=?, updated_at=? WHERE slug=?`,
			absWorkDir, now, task.Slug,
		); err != nil {
			fmt.Fprintf(os.Stderr, "error: update work_dir: %v\n", err)
			return 1
		}
		fmt.Printf("work_dir → %s\n", absWorkDir)
	}
	if *status != "" {
		// Session-id invariant: any non-backlog status requires a
		// session_id. Enforced at the DB level via CHECK, but we error
		// here with a friendly pointer instead of letting the user see
		// a raw constraint violation.
		if *status != "backlog" && (!task.SessionID.Valid || task.SessionID.String == "") {
			fmt.Fprintf(os.Stderr,
				"error: cannot set status to %q without a session_id.\n"+
					"  to start work on this task, run one of:\n"+
					"    flow do %s          (spawns a new Claude session in a new tab)\n"+
					"    flow do --here %s   (binds this Claude session to the task)\n",
				*status, task.Slug, task.Slug)
			return 1
		}
		if _, err := db.Exec(
			`UPDATE tasks SET status=?,
			 status_changed_at = CASE WHEN status != ? THEN ? ELSE status_changed_at END,
			 updated_at=? WHERE slug=?`,
			*status, *status, now, now, task.Slug,
		); err != nil {
			fmt.Fprintf(os.Stderr, "error: update status: %v\n", err)
			return 1
		}
		fmt.Printf("status → %s\n", *status)
	}
	if *priority != "" {
		if _, err := db.Exec(
			`UPDATE tasks SET priority=?, updated_at=? WHERE slug=?`,
			*priority, now, task.Slug,
		); err != nil {
			fmt.Fprintf(os.Stderr, "error: update priority: %v\n", err)
			return 1
		}
		fmt.Printf("priority → %s\n", *priority)
	}
	if *waiting != "" {
		if _, err := db.Exec(
			`UPDATE tasks SET waiting_on=?, updated_at=? WHERE slug=?`,
			*waiting, now, task.Slug,
		); err != nil {
			fmt.Fprintf(os.Stderr, "error: update waiting: %v\n", err)
			return 1
		}
		fmt.Printf("waiting_on → %s\n", *waiting)
	}
	if *clearWaiting {
		if _, err := db.Exec(
			`UPDATE tasks SET waiting_on=NULL, updated_at=? WHERE slug=?`,
			now, task.Slug,
		); err != nil {
			fmt.Fprintf(os.Stderr, "error: clear waiting: %v\n", err)
			return 1
		}
		fmt.Println("waiting_on cleared")
	}
	if *assignee != "" {
		if _, err := db.Exec(
			`UPDATE tasks SET assignee=?, updated_at=? WHERE slug=?`,
			*assignee, now, task.Slug,
		); err != nil {
			fmt.Fprintf(os.Stderr, "error: update assignee: %v\n", err)
			return 1
		}
		fmt.Printf("assignee → %s\n", *assignee)
	}
	if *clearAssignee {
		if _, err := db.Exec(
			`UPDATE tasks SET assignee=NULL, updated_at=? WHERE slug=?`,
			now, task.Slug,
		); err != nil {
			fmt.Fprintf(os.Stderr, "error: clear assignee: %v\n", err)
			return 1
		}
		fmt.Println("assignee cleared")
	}
	if dueParsed != "" {
		if _, err := db.Exec(
			`UPDATE tasks SET due_date=?, updated_at=? WHERE slug=?`,
			dueParsed, now, task.Slug,
		); err != nil {
			fmt.Fprintf(os.Stderr, "error: update due_date: %v\n", err)
			return 1
		}
		fmt.Printf("due_date → %s\n", dueParsed)
	}
	if *clearDue {
		if _, err := db.Exec(
			`UPDATE tasks SET due_date=NULL, updated_at=? WHERE slug=?`,
			now, task.Slug,
		); err != nil {
			fmt.Fprintf(os.Stderr, "error: clear due_date: %v\n", err)
			return 1
		}
		fmt.Println("due_date cleared")
	}
	if *clearTags {
		if err := flowdb.ClearTaskTags(db, task.Slug); err != nil {
			fmt.Fprintf(os.Stderr, "error: clear tags: %v\n", err)
			return 1
		}
		fmt.Println("tags cleared")
	}
	for _, raw := range removeTags {
		t := flowdb.NormalizeTag(raw)
		if t == "" {
			fmt.Fprintf(os.Stderr, "error: tag %q is empty after normalization\n", raw)
			return 2
		}
		if err := flowdb.RemoveTaskTag(db, task.Slug, t); err != nil {
			fmt.Fprintf(os.Stderr, "error: remove tag: %v\n", err)
			return 1
		}
		fmt.Printf("tag - %s\n", t)
	}
	for _, raw := range addTags {
		t := flowdb.NormalizeTag(raw)
		if t == "" {
			fmt.Fprintf(os.Stderr, "error: tag %q is empty after normalization\n", raw)
			return 2
		}
		if err := flowdb.AddTaskTag(db, task.Slug, t); err != nil {
			fmt.Fprintf(os.Stderr, "error: add tag: %v\n", err)
			return 1
		}
		fmt.Printf("tag + %s\n", t)
	}
	return 0
}

// detachSessionForMove is `flow update task --work-dir <new> --fresh`:
// the task's session is keyed on its old work_dir, so it is moved into
// the task's session history (reason "move", the transcript stays
// findable) and cleared from the row. A task without a session must be
// in backlog (schema CHECK), so an in-progress task drops to backlog
// until the next `flow do` / `flow do --here` starts a session in the new
// directory and flips it back. A done task is refused: reopen it first.
// A running autonomous run is refused too: its supervisor still drives
// that session.
func detachSessionForMove(db *sql.DB, task *flowdb.Task, now string) int {
	if task.Status == "done" {
		fmt.Fprintf(os.Stderr,
			"error: task %q is done; reopen it first (flow update task %s --status in-progress), then move it with --fresh\n",
			task.Slug, task.Slug)
		return 1
	}
	reconcileAutoRun(db, task)
	if task.AutoRunStatus.Valid && task.AutoRunStatus.String == "running" {
		fmt.Fprintf(os.Stderr,
			"error: task %q has an autonomous run in progress (pid %d); wait for it to finish before moving its work_dir\n",
			task.Slug, task.AutoRunPID.Int64)
		return 1
	}
	tx, err := db.Begin()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: begin tx: %v\n", err)
		return 1
	}
	defer tx.Rollback()
	if err := flowdb.RecordPriorSession(tx, task.Slug, task.Harness.String,
		task.SessionID.String, task.SessionStarted.String, "move"); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if _, err := tx.Exec(
		`UPDATE tasks SET session_id=NULL, status='backlog',
		 status_changed_at = CASE WHEN status != 'backlog' THEN ? ELSE status_changed_at END,
		 updated_at=? WHERE slug=?`,
		now, now, task.Slug,
	); err != nil {
		fmt.Fprintf(os.Stderr, "error: detach session: %v\n", err)
		return 1
	}
	if err := tx.Commit(); err != nil {
		fmt.Fprintf(os.Stderr, "error: commit: %v\n", err)
		return 1
	}
	fmt.Printf("--fresh: detached session %s (kept in history)\n", task.SessionID.String)
	if task.Status != "backlog" {
		fmt.Printf("status → backlog (no session until the next `flow do %s`)\n", task.Slug)
	}
	task.SessionID = sql.NullString{}
	task.Status = "backlog"
	return 0
}

// stringSliceFlag adapts a *[]string into a flag.Value so the same
// flag name can be passed multiple times and accumulate. Used for
// repeatable `--tag` / `--remove-tag` on `flow update task`.
type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	if s == nil {
		return ""
	}
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// isValidStatus checks the task status enum.
func isValidStatus(s string) bool {
	return s == "backlog" || s == "in-progress" || s == "done"
}

// cmdUpdateProject implements `flow update project <ref> [--priority <p>]
// [--work-dir <path> [--mkdir]] [--terminal-group <g> | --clear-terminal-group]`.
// Status and other shape edits go through `flow archive` / `flow edit`.
func cmdUpdateProject(args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "error: update project requires a project ref")
		return 2
	}
	ref := args[0]
	fs := flagSet("update project")
	priority := fs.String("priority", "", "new priority: high|medium|low")
	workDir := fs.String("work-dir", "", "new absolute work directory for the project (existing tasks keep theirs)")
	mkdir := fs.Bool("mkdir", false, "create --work-dir if it does not exist")
	terminalGroup := fs.String("terminal-group", "", "where flow do opens this project's task tabs (Rex session label)")
	clearTerminalGroup := fs.Bool("clear-terminal-group", false, "open task tabs wherever flow do runs from")
	if !parseUpdateFlags(fs, args) {
		return 2
	}
	group := strings.TrimSpace(*terminalGroup)
	if *mkdir && *workDir == "" {
		fmt.Fprintln(os.Stderr, "error: --mkdir requires --work-dir <path>")
		return 2
	}
	if *priority == "" && group == "" && !*clearTerminalGroup && *workDir == "" {
		fmt.Fprintln(os.Stderr, "error: give at least one of --priority, --work-dir, --terminal-group, --clear-terminal-group")
		return 2
	}
	if *priority != "" && !isValidPriority(*priority) {
		fmt.Fprintf(os.Stderr,
			"error: --priority must be high|medium|low (got %q)\n", *priority)
		return 2
	}
	if group != "" && *clearTerminalGroup {
		fmt.Fprintln(os.Stderr, "error: --terminal-group and --clear-terminal-group are mutually exclusive")
		return 2
	}
	if *terminalGroup != "" && group == "" {
		fmt.Fprintln(os.Stderr, "error: --terminal-group must not be blank (use --clear-terminal-group to unset)")
		return 2
	}
	var absWorkDir string
	if *workDir != "" {
		abs, err := resolveWorkDir(*workDir, *mkdir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		absWorkDir = abs
	}

	dbPath, err := flowDBPath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	db, err := flowdb.OpenDB(dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: open db: %v\n", err)
		return 1
	}
	defer db.Close()

	p, err := ResolveProject(db, ref, true)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			fmt.Fprintf(os.Stderr, "error: project %q not found\n", ref)
			return 1
		}
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}

	now := flowdb.NowISO()
	if *priority != "" {
		if _, err := db.Exec(
			`UPDATE projects SET priority=?, updated_at=? WHERE slug=?`,
			*priority, now, p.Slug,
		); err != nil {
			fmt.Fprintf(os.Stderr, "error: update priority: %v\n", err)
			return 1
		}
		fmt.Printf("priority → %s\n", *priority)
	}
	if absWorkDir != "" {
		// A project's work_dir is only the default for tasks created in it
		// later; each task keeps its own (and its session is keyed on it),
		// so existing tasks are not moved.
		if _, err := db.Exec(
			`UPDATE projects SET work_dir=?, updated_at=? WHERE slug=?`,
			absWorkDir, now, p.Slug,
		); err != nil {
			fmt.Fprintf(os.Stderr, "error: update work_dir: %v\n", err)
			return 1
		}
		fmt.Printf("work_dir → %s\n", absWorkDir)
		var stay int
		if err := db.QueryRow(
			`SELECT count(*) FROM tasks WHERE project_slug=? AND work_dir != ? AND archived_at IS NULL AND status != 'done'`,
			p.Slug, absWorkDir,
		).Scan(&stay); err == nil && stay > 0 {
			fmt.Printf("note: %d open task(s) in %s keep their own work_dir; move one with `flow update task <slug> --work-dir %s` (add --fresh if it has a session)\n",
				stay, p.Slug, spawner.ShellQuote(absWorkDir))
		}
	}
	if group != "" || *clearTerminalGroup {
		var val any
		if group != "" {
			val = group
		}
		if _, err := db.Exec(
			`UPDATE projects SET terminal_group=?, updated_at=? WHERE slug=?`,
			val, now, p.Slug,
		); err != nil {
			fmt.Fprintf(os.Stderr, "error: update terminal group: %v\n", err)
			return 1
		}
		if group != "" {
			fmt.Printf("terminal group → %s\n", group)
		} else {
			fmt.Println("terminal group cleared")
		}
	}
	return 0
}

// parseDueDate converts a human-friendly date expression to a time.Time.
// Accepts: YYYY-MM-DD, today, tomorrow, weekday names (next occurrence),
// Nd (N days from now). `now` is passed in for testability.
//
// Lives here (rather than in a setter command) because the legacy
// `flow due` / `flow waiting` / `flow priority` mini-commands have
// been folded into `flow update task`. parseDueDate is shared with
// `flow add task --due`.
func parseDueDate(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(strings.ToLower(s))

	switch s {
	case "today":
		y, m, d := now.Date()
		return time.Date(y, m, d, 0, 0, 0, 0, now.Location()), nil
	case "tomorrow":
		y, m, d := now.AddDate(0, 0, 1).Date()
		return time.Date(y, m, d, 0, 0, 0, 0, now.Location()), nil
	}

	weekdays := map[string]time.Weekday{
		"sunday": time.Sunday, "monday": time.Monday,
		"tuesday": time.Tuesday, "wednesday": time.Wednesday,
		"thursday": time.Thursday, "friday": time.Friday,
		"saturday": time.Saturday,
	}
	if target, ok := weekdays[s]; ok {
		current := now.Weekday()
		delta := int(target) - int(current)
		if delta <= 0 {
			delta += 7
		}
		d := now.AddDate(0, 0, delta)
		y, m, dd := d.Date()
		return time.Date(y, m, dd, 0, 0, 0, 0, now.Location()), nil
	}

	if strings.HasSuffix(s, "d") {
		numStr := strings.TrimSuffix(s, "d")
		var n int
		if _, err := fmt.Sscanf(numStr, "%d", &n); err == nil && n >= 0 {
			d := now.AddDate(0, 0, n)
			y, m, dd := d.Date()
			return time.Date(y, m, dd, 0, 0, 0, 0, now.Location()), nil
		}
	}

	if t, err := time.ParseInLocation("2006-01-02", s, now.Location()); err == nil {
		return t, nil
	}

	return time.Time{}, fmt.Errorf("unrecognized date %q (want YYYY-MM-DD, today, tomorrow, monday..sunday, Nd)", s)
}
