package flowdb

import (
	"database/sql"
	"fmt"
	"strings"
)

// DeleteTask hard-removes a task row (`flow archive --delete`): the
// supported replacement for hand-editing flow.db when a task was made by
// mistake. In one transaction it detaches child tasks (parent_slug →
// NULL, the children survive), drops the task's session history, and
// deletes the row (task_tags go with it via ON DELETE CASCADE). Bus
// hygiene and the on-disk tasks/<slug>/ directory are the caller's job.
// Returns the number of child tasks that were detached.
func DeleteTask(db *sql.DB, slug string) (detachedChildren int64, err error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, fmt.Errorf("delete task %s: %w", slug, err)
	}
	defer tx.Rollback()
	detachedChildren, err = DeleteTaskTx(tx, slug)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("delete task %s: %w", slug, err)
	}
	return detachedChildren, nil
}

// DeleteTaskTx removes a task inside the caller's close-out transaction.
func DeleteTaskTx(tx *sql.Tx, slug string) (detachedChildren int64, err error) {
	res, err := tx.Exec(`UPDATE tasks SET parent_slug=NULL WHERE parent_slug=?`, slug)
	if err != nil {
		return 0, fmt.Errorf("delete task %s: detach children: %w", slug, err)
	}
	detachedChildren, _ = res.RowsAffected()
	if _, err := tx.Exec(`DELETE FROM task_session_history WHERE task_slug=?`, slug); err != nil {
		return 0, fmt.Errorf("delete task %s: session history: %w", slug, err)
	}
	if _, err := tx.Exec(`DELETE FROM task_tags WHERE task_slug=?`, slug); err != nil {
		return 0, fmt.Errorf("delete task %s: tags: %w", slug, err)
	}
	res, err = tx.Exec(`DELETE FROM tasks WHERE slug=?`, slug)
	if err != nil {
		return 0, fmt.Errorf("delete task %s: %w", slug, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, fmt.Errorf("delete task %s: no such task", slug)
	}
	return detachedChildren, nil
}

// ProjectInUseError is returned by DeleteProject when rows still point at
// the project. Nothing is deleted: the caller decides what to do with
// them first (move, detach or delete), so a delete never cascades into
// real work.
type ProjectInUseError struct {
	Slug                     string
	Tasks, Playbooks, Owners int
}

func (e *ProjectInUseError) Error() string {
	var parts []string
	if e.Tasks > 0 {
		parts = append(parts, fmt.Sprintf("%d task(s)", e.Tasks))
	}
	if e.Playbooks > 0 {
		parts = append(parts, fmt.Sprintf("%d playbook(s)", e.Playbooks))
	}
	if e.Owners > 0 {
		parts = append(parts, fmt.Sprintf("%d owner(s)", e.Owners))
	}
	return fmt.Sprintf("project %s still has %s (archived ones included)", e.Slug, strings.Join(parts, ", "))
}

// DeleteProject hard-removes a project row that nothing references.
// Tasks, playbooks or owners in it (archived or not) make it refuse with
// a *ProjectInUseError.
func DeleteProject(db *sql.DB, slug string) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("delete project %s: %w", slug, err)
	}
	defer tx.Rollback()
	inUse := &ProjectInUseError{Slug: slug}
	for _, c := range []struct {
		table string
		n     *int
	}{{"tasks", &inUse.Tasks}, {"playbooks", &inUse.Playbooks}, {"owners", &inUse.Owners}} {
		if err := tx.QueryRow(`SELECT count(*) FROM `+c.table+` WHERE project_slug=?`, slug).Scan(c.n); err != nil {
			return fmt.Errorf("delete project %s: count %s: %w", slug, c.table, err)
		}
	}
	if inUse.Tasks+inUse.Playbooks+inUse.Owners > 0 {
		return inUse
	}
	res, err := tx.Exec(`DELETE FROM projects WHERE slug=?`, slug)
	if err != nil {
		return fmt.Errorf("delete project %s: %w", slug, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("delete project %s: no such project", slug)
	}
	return tx.Commit()
}
