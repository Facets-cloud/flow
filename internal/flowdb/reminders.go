package flowdb

import (
	"database/sql"
	"fmt"
	"time"
)

type Reminder struct {
	ID          int64          `json:"id"`
	TaskSlug    string         `json:"task_slug"`
	Instruction string         `json:"instruction"`
	RingAt      string         `json:"ring_at"`
	SetBy       string         `json:"set_by"`
	CreatedAt   string         `json:"created_at"`
	Kind        string         `json:"kind"`
	Check       *ReminderCheck `json:"check,omitempty"`
}

func InsertReminder(db *sql.DB, a Reminder) (int64, error) {
	var id int64
	err := db.QueryRow(`INSERT INTO reminders (task_slug, instruction, ring_at, set_by, created_at)
		SELECT slug, ?, ?, ?, ? FROM tasks WHERE slug=? AND archived_at IS NULL RETURNING id`,
		a.Instruction, a.RingAt, a.SetBy, a.CreatedAt, a.TaskSlug).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, fmt.Errorf("task %q is missing or archived", a.TaskSlug)
	}
	return id, err
}

func ListReminders(db *sql.DB, slug string) ([]Reminder, error) {
	if slug != "" {
		return queryReminders(db, "WHERE task_slug=?", slug)
	}
	return queryReminders(db, "")
}

func queryReminders(q querier, where string, args ...any) ([]Reminder, error) {
	rows, err := q.Query(`SELECT id, task_slug, instruction, ring_at, set_by, created_at, kind,
		check_cmd, match_re, every_s, expires_at, path_env, home_env, user_env, lang_env,
		fails, last_error, last_output, last_checked_at, paused
		FROM reminders `+where+` ORDER BY ring_at, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	reminders := []Reminder{}
	for rows.Next() {
		var a Reminder
		var c ReminderCheck
		if err := rows.Scan(&a.ID, &a.TaskSlug, &a.Instruction, &a.RingAt, &a.SetBy, &a.CreatedAt, &a.Kind,
			&c.Command, &c.Pattern, &c.Every, &c.ExpiresAt, &c.Path, &c.Home, &c.User, &c.Lang, &c.Fails,
			&c.LastError, &c.LastOutput, &c.LastChecked, &c.Paused); err != nil {
			return nil, err
		}
		if a.Kind == "when" {
			a.Check = &c
		}
		reminders = append(reminders, a)
	}
	return reminders, rows.Err()
}

func RemoveReminder(db *sql.DB, id int64) error {
	res, err := db.Exec(`DELETE FROM reminders WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("no reminder %d", id)
	}
	return nil
}

func DeleteTaskReminders(tx *sql.Tx, slug string) error {
	_, err := tx.Exec(`DELETE FROM reminders WHERE task_slug=?`, slug)
	return err
}

// QueueDueReminders removes due reminders, reopens done recipients, and queues
// their messages atomically. A crash before commit leaves reminders for the
// next tick. After commit, a wake failure leaves a readable message.
func QueueDueReminders(db *sql.DB, now time.Time, message func(Reminder) *BusMessage) ([]*BusMessage, error) {
	cutoff := now.UTC().Format(time.RFC3339)
	var due bool
	if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM reminders WHERE kind='time' AND ring_at<=?)`, cutoff).Scan(&due); err != nil || !due {
		return nil, err
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	reminders, err := queryReminders(tx, "WHERE kind='time' AND ring_at<=?", cutoff)
	if err != nil {
		return nil, err
	}
	if len(reminders) == 0 {
		return nil, nil
	}
	if _, err := tx.Exec(`DELETE FROM reminders WHERE kind='time' AND ring_at<=?`, cutoff); err != nil {
		return nil, err
	}

	messages := make([]*BusMessage, 0, len(reminders))
	for _, a := range reminders {
		m := message(a)
		if err := queueReminderMessage(tx, a, m, cutoff); err != nil {
			return nil, err
		}
		messages = append(messages, m)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	for _, m := range messages {
		afterInsert(db, m)
	}
	return messages, nil
}

func queueReminderMessage(tx *sql.Tx, r Reminder, m *BusMessage, now string) error {
	if _, err := tx.Exec(`UPDATE tasks SET status='in-progress', updated_at=?
		WHERE slug=? AND status='done' AND archived_at IS NULL`, now, r.TaskSlug); err != nil {
		return err
	}
	if err := insertBusMessage(tx, m); err != nil {
		return fmt.Errorf("queue reminder %d: %w", r.ID, err)
	}
	return nil
}
