package flowdb

import (
	"database/sql"
	"fmt"
	"time"
)

type ReminderCheck struct {
	Command     string `json:"check_cmd"`
	Pattern     string `json:"match_re"`
	Every       int64  `json:"every_s"`
	ExpiresAt   string `json:"expires_at"`
	Path        string `json:"-"`
	Home        string `json:"-"`
	User        string `json:"-"`
	Lang        string `json:"-"`
	Fails       int    `json:"fails"`
	LastError   string `json:"last_error"`
	LastOutput  string `json:"last_output"`
	LastChecked string `json:"last_checked_at"`
	Paused      bool   `json:"paused"`
}

func InsertReminderCheck(db *sql.DB, r Reminder) (int64, error) {
	c := r.Check
	var id int64
	err := db.QueryRow(`INSERT INTO reminders
		(kind, task_slug, instruction, ring_at, set_by, created_at, check_cmd, match_re,
		 every_s, expires_at, path_env, home_env, user_env, lang_env, last_checked_at, last_output)
		SELECT 'when', slug, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
		FROM tasks WHERE slug=? AND archived_at IS NULL RETURNING id`,
		r.Instruction, r.RingAt, r.SetBy, r.CreatedAt, c.Command, c.Pattern,
		c.Every, c.ExpiresAt, c.Path, c.Home, c.User, c.Lang, c.LastChecked, c.LastOutput, r.TaskSlug).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, fmt.Errorf("task %q is missing or archived", r.TaskSlug)
	}
	return id, err
}

const dueReminderCheck = "kind='when' AND ((paused=0 AND ring_at<=?1) OR expires_at<=?1)"

func HasDueReminderChecks(db *sql.DB, now time.Time) (bool, error) {
	var due bool
	err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM reminders WHERE "+dueReminderCheck+")", now.UTC().Format(time.RFC3339)).Scan(&due)
	return due, err
}

func DueReminderChecks(db *sql.DB, now time.Time) ([]Reminder, error) {
	return queryReminders(db, "WHERE "+dueReminderCheck, now.UTC().Format(time.RFC3339))
}

// SaveReminderCheck commits a check's result and its optional message together.
// A reminder removed while the check ran is skipped.
func SaveReminderCheck(db *sql.DB, r Reminder, ring, notice *BusMessage, remove bool) (bool, error) {
	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var result sql.Result
	if remove {
		result, err = tx.Exec("DELETE FROM reminders WHERE id=?", r.ID)
	} else {
		c := r.Check
		result, err = tx.Exec(`UPDATE reminders SET ring_at=?, fails=?, last_error=?,
			last_output=?, last_checked_at=?, paused=? WHERE id=?`,
			r.RingAt, c.Fails, c.LastError, c.LastOutput, c.LastChecked, c.Paused, r.ID)
	}
	if err != nil {
		return false, err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if ring != nil {
		if err := queueReminderMessage(tx, r, ring, NowISO()); err != nil {
			return false, err
		}
	}
	if notice != nil {
		// Route to the human if the setter task is closed or gone.
		var setter string
		if err := tx.QueryRow(`SELECT COALESCE((SELECT slug FROM tasks
			WHERE slug=? AND status<>'done' AND archived_at IS NULL), '')`, notice.ToTaskSlug).Scan(&setter); err != nil {
			return false, err
		}
		notice.ToTaskSlug = setter
		// Store the notice without dispatching a session wake.
		if err := insertBusMessage(tx, notice); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	if ring != nil {
		afterInsert(db, ring)
	}
	return true, nil
}
