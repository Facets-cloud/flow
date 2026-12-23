package app

import (
	"database/sql"
	"errors"
	"flow/internal/flowdb"
	"fmt"
	"os"
	"path/filepath"
)

// cmdArchive sets archived_at = now() on the matching row.
func cmdArchive(args []string) int {
	return setArchivedAt(args, true)
}

// cmdUnarchive clears archived_at.
func cmdUnarchive(args []string) int {
	return setArchivedAt(args, false)
}

// setArchivedAt is the shared mutation: archive=true sets archived_at to
// now, archive=false clears it.
func setArchivedAt(args []string, archive bool) int {
	verb := "archive"
	pastVerb := "Archived"
	if !archive {
		verb = "unarchive"
		pastVerb = "Unarchived"
	}
	fs := flagSet(verb)
	var del *bool
	if archive {
		del = fs.Bool("delete", false, "permanently delete the task or project (row + its directory) instead of archiving")
	}
	// Accept the flag after the ref too (`flow archive x --delete`), the
	// way `flow owner retire <slug> --delete` reads.
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if rejectMutationTail(fs, args) {
		return 2
	}
	if fs.NArg() > 1 {
		rest := append(append([]string{}, fs.Args()[1:]...), fs.Arg(0))
		if err := fs.Parse(rest); err != nil {
			return 2
		}
	}
	if fs.NArg() != 1 {
		fmt.Fprintf(os.Stderr, "error: %s requires exactly one ref\n", verb)
		return 2
	}
	ref := fs.Arg(0)
	if del != nil && *del {
		return deleteTaskOrProject(ref)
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

	// For unarchive we must include archived rows; for archive we exclude them.
	includeArchived := !archive
	kind, slug, err := ResolveTaskProjectOrPlaybook(db, ref, includeArchived)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}

	now := flowdb.NowISO()
	var table string
	switch kind {
	case "task":
		table = "tasks"
	case "project":
		table = "projects"
	case "playbook":
		table = "playbooks"
	}
	var q string
	var qargs []any
	if archive {
		q = fmt.Sprintf("UPDATE %s SET archived_at = ?, updated_at = ? WHERE slug = ?", table)
		qargs = []any{now, now, slug}
	} else {
		q = fmt.Sprintf("UPDATE %s SET archived_at = NULL, updated_at = ? WHERE slug = ?", table)
		qargs = []any{now, slug}
	}
	if archive && kind == "task" {
		err = closeTaskAndBounce(db, slug, func(tx *sql.Tx) error {
			_, err := tx.Exec(q, qargs...)
			if err != nil {
				return err
			}
			return flowdb.DeleteTaskReminders(tx, slug)
		})
	} else {
		_, err = db.Exec(q, qargs...)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	fmt.Printf("%s %s %s\n", pastVerb, kind, slug)
	return 0
}

// deleteTaskOrProject is `flow archive --delete <ref>`: the hard delete
// for a task or project made by mistake (archive keeps everything; this
// removes the row and its tasks/<slug>/ or projects/<slug>/ directory —
// brief, updates and auto-run logs — the way `flow owner retire --delete`
// does for owners). A task's children are detached, not deleted. A
// project is deleted only when no task, playbook or owner (archived
// included) still points at it. Harness transcripts are never touched.
func deleteTaskOrProject(ref string) int {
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
	kind, slug, err := ResolveTaskProjectOrPlaybook(db, ref, true)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	root, err := flowRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	var dir string
	switch kind {
	case "task":
		task, err := flowdb.GetTask(db, slug)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		reconcileAutoRun(db, task)
		if task.AutoRunStatus.Valid && task.AutoRunStatus.String == "running" {
			fmt.Fprintf(os.Stderr,
				"error: task %q has an autonomous run in progress (pid %d); wait for it to finish before deleting it\n",
				slug, task.AutoRunPID.Int64)
			return 1
		}
		var children int64
		err = closeTaskAndBounce(db, slug, func(tx *sql.Tx) error {
			var err error
			children, err = flowdb.DeleteTaskTx(tx, slug)
			return err
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		if children > 0 {
			fmt.Printf("detached %d child task(s) from %s (they are kept)\n", children, slug)
		}
		dir = filepath.Join(root, "tasks", slug)
	case "project":
		if err := flowdb.DeleteProject(db, slug); err != nil {
			var inUse *flowdb.ProjectInUseError
			if errors.As(err, &inUse) {
				fmt.Fprintf(os.Stderr,
					"error: can't delete %v; delete them (flow archive --delete <task>), move them to another project "+
						"(flow update task <task> --project <p>) or detach them (--clear-project) first\n", err)
				return 1
			}
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		dir = filepath.Join(root, "projects", slug)
	default:
		fmt.Fprintf(os.Stderr, "error: --delete supports tasks and projects, not %ss (archive it instead)\n", kind)
		return 1
	}
	if err := os.RemoveAll(dir); err != nil {
		fmt.Fprintf(os.Stderr, "warning: remove %s: %v\n", dir, err)
	}
	fmt.Printf("Deleted %s %s (row + %s)\n", kind, slug, dir)
	return 0
}
