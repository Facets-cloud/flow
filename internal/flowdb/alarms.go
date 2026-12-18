package flowdb

import (
	"database/sql"
	"fmt"
	"time"
)

type Alarm struct {
	ID          int64  `json:"id"`
	TaskSlug    string `json:"task_slug"`
	Instruction string `json:"instruction"`
	RingAt      string `json:"ring_at"`
	SetBy       string `json:"set_by"`
	CreatedAt   string `json:"created_at"`
}

func InsertAlarm(db *sql.DB, a Alarm) (int64, error) {
	var id int64
	err := db.QueryRow(`INSERT INTO alarms (task_slug, instruction, ring_at, set_by, created_at)
		SELECT slug, ?, ?, ?, ? FROM tasks WHERE slug=? AND archived_at IS NULL RETURNING id`,
		a.Instruction, a.RingAt, a.SetBy, a.CreatedAt, a.TaskSlug).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, fmt.Errorf("task %q is missing or archived", a.TaskSlug)
	}
	return id, err
}

func ListAlarms(db *sql.DB, slug string) ([]Alarm, error) {
	if slug != "" {
		return queryAlarms(db, "WHERE task_slug=?", slug)
	}
	return queryAlarms(db, "")
}

func queryAlarms(q querier, where string, args ...any) ([]Alarm, error) {
	rows, err := q.Query(`SELECT id, task_slug, instruction, ring_at, set_by, created_at
		FROM alarms `+where+` ORDER BY ring_at, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	alarms := []Alarm{}
	for rows.Next() {
		var a Alarm
		if err := rows.Scan(&a.ID, &a.TaskSlug, &a.Instruction, &a.RingAt, &a.SetBy, &a.CreatedAt); err != nil {
			return nil, err
		}
		alarms = append(alarms, a)
	}
	return alarms, rows.Err()
}

func RemoveAlarm(db *sql.DB, id int64) error {
	res, err := db.Exec(`DELETE FROM alarms WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("no alarm %d", id)
	}
	return nil
}

func DeleteTaskAlarms(tx *sql.Tx, slug string) error {
	_, err := tx.Exec(`DELETE FROM alarms WHERE task_slug=?`, slug)
	return err
}

// QueueDueAlarms removes due alarms, reopens done recipients, and queues
// their messages atomically. A crash before commit leaves alarms for the
// next tick. After commit, a wake failure leaves a readable message.
func QueueDueAlarms(db *sql.DB, now time.Time, message func(Alarm) *BusMessage) ([]*BusMessage, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	cutoff := now.UTC().Format(time.RFC3339)
	alarms, err := queryAlarms(tx, "WHERE ring_at<=?", cutoff)
	if err != nil {
		return nil, err
	}
	if len(alarms) == 0 {
		return nil, nil
	}
	if _, err := tx.Exec(`DELETE FROM alarms WHERE ring_at<=?`, cutoff); err != nil {
		return nil, err
	}

	messages := make([]*BusMessage, 0, len(alarms))
	for _, a := range alarms {
		if _, err := tx.Exec(`UPDATE tasks SET status='in-progress', updated_at=?
			WHERE slug=? AND status='done' AND archived_at IS NULL`, cutoff, a.TaskSlug); err != nil {
			return nil, err
		}
		m := message(a)
		if err := insertBusMessage(tx, m); err != nil {
			return nil, fmt.Errorf("queue alarm %d: %w", a.ID, err)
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
