package flowdb

import (
	"database/sql"
	"errors"
	"time"
)

// Triggers are zero-token event checks: a shell command flow runs in the
// background every `every`; when it fires (exit 0 with non-empty stdout)
// its output becomes a bus message to user/<task_slug>, which the normal
// wake path delivers. The runner is the Claude rewake waiter (see
// app/trigger_runner.go); any live waiter on the machine runs every due
// trigger, so the claim below keeps two waiters off the same row.
//
// Timestamps in this table are UTC RFC3339 (TriggerTime), so due and
// lease comparisons are plain string comparisons in SQL.

// Trigger mirrors one triggers row.
type Trigger struct {
	ID         int64
	TaskSlug   string
	Name       string
	Cmd        string
	Cwd        string
	Every      string // Go duration
	Once       bool
	ExpiresAt  string // "" = no ttl
	NextRunAt  string
	LeasePID   int
	LeaseUntil string
	LastRunAt  string
	LastExit   sql.NullInt64
	LastOutput string
	LastError  string
	LastFP     string // fingerprint of the last FIRED output
	Fires      int
	Status     string // active|paused|retired
	CreatedAt  string
}

// TriggerTime formats t the way the triggers table stores time.
func TriggerTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

const triggerCols = `id, task_slug, name, cmd, cwd, every, once, IFNULL(expires_at,''), next_run_at,
	IFNULL(lease_pid,0), IFNULL(lease_until,''), IFNULL(last_run_at,''), last_exit,
	IFNULL(last_output,''), IFNULL(last_error,''), IFNULL(last_fp,''), fires, status, created_at`

func scanTrigger(row interface{ Scan(...any) error }) (*Trigger, error) {
	var t Trigger
	var once int
	err := row.Scan(&t.ID, &t.TaskSlug, &t.Name, &t.Cmd, &t.Cwd, &t.Every, &once, &t.ExpiresAt,
		&t.NextRunAt, &t.LeasePID, &t.LeaseUntil, &t.LastRunAt, &t.LastExit,
		&t.LastOutput, &t.LastError, &t.LastFP, &t.Fires, &t.Status, &t.CreatedAt)
	if err != nil {
		return nil, err
	}
	t.Once = once == 1
	return &t, nil
}

func queryTriggers(db *sql.DB, where string, args ...any) ([]*Trigger, error) {
	rows, err := db.Query(`SELECT `+triggerCols+` FROM triggers `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Trigger
	for rows.Next() {
		t, err := scanTrigger(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// InsertTrigger stores t (status active) and sets t.ID.
func InsertTrigger(db *sql.DB, t *Trigger) error {
	t.Status = "active"
	if t.CreatedAt == "" {
		t.CreatedAt = TriggerTime(time.Now())
	}
	res, err := db.Exec(`INSERT INTO triggers
	    (task_slug, name, cmd, cwd, every, once, expires_at, next_run_at, status, created_at)
	    VALUES (?,?,?,?,?,?,?,?,'active',?)`,
		t.TaskSlug, t.Name, t.Cmd, t.Cwd, t.Every, boolInt(t.Once), NullIfEmpty(t.ExpiresAt),
		t.NextRunAt, t.CreatedAt)
	if err != nil {
		return err
	}
	t.ID, err = res.LastInsertId()
	return err
}

// GetTrigger returns trigger id, or (nil, nil) when there is none.
func GetTrigger(db *sql.DB, id int64) (*Trigger, error) {
	t, err := scanTrigger(db.QueryRow(`SELECT `+triggerCols+` FROM triggers WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return t, err
}

// ListTriggers returns triggers by id; retired ones only with all.
func ListTriggers(db *sql.DB, all bool) ([]*Trigger, error) {
	if all {
		return queryTriggers(db, `ORDER BY id`)
	}
	return queryTriggers(db, `WHERE status != 'retired' ORDER BY id`)
}

// ActiveTriggerCount counts triggers a runner may still have to run.
func ActiveTriggerCount(db *sql.DB) (int, error) {
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM triggers WHERE status = 'active'`).Scan(&n)
	return n, err
}

// DueTriggers returns active triggers whose next run is at or before now,
// oldest first. The caller still has to claim each one.
func DueTriggers(db *sql.DB, now time.Time) ([]*Trigger, error) {
	return queryTriggers(db, `WHERE status = 'active' AND next_run_at <= ? ORDER BY next_run_at, id`,
		TriggerTime(now))
}

// SetTriggerStatus moves trigger id from one of the from statuses to
// status; false when it is missing or in none of them. Re-activating
// schedules the next run now and drops any lease.
func SetTriggerStatus(db *sql.DB, id int64, status string, from ...string) (bool, error) {
	q := `UPDATE triggers SET status = ?`
	args := []any{status}
	if status == "active" {
		q += `, next_run_at = ?, lease_pid = NULL, lease_until = NULL`
		args = append(args, TriggerTime(time.Now()))
	}
	q += ` WHERE id = ?`
	args = append(args, id)
	if len(from) > 0 {
		q += ` AND status IN (` + repeatPlaceholder(len(from))[1:] + `)`
		for _, f := range from {
			args = append(args, f)
		}
	}
	res, err := db.Exec(q, args...)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// RetireTrigger retires an active trigger, recording why in last_error.
func RetireTrigger(db *sql.DB, id int64, why string) error {
	_, err := db.Exec(`UPDATE triggers SET status = 'retired', last_error = ?, lease_pid = NULL, lease_until = NULL
	    WHERE id = ? AND status = 'active'`, why, id)
	return err
}

// DeleteTrigger removes trigger id; false when there was none.
func DeleteTrigger(db *sql.DB, id int64) (bool, error) {
	res, err := db.Exec(`DELETE FROM triggers WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// ClaimTrigger takes the run lease on t for pid until `until`. It is a
// compare-and-swap on the lease AND the next_run_at t was read with, so of
// two runners that both saw the row free (or both saw the same dead/
// expired lease) exactly one wins, and a runner holding a stale read
// cannot re-run a check another runner already finished (which moved
// next_run_at). The caller decides whether a held lease is reclaimable
// (dead pid or past lease_until) before calling. maxLive caps the checks
// running machine-wide: the claim fails while maxLive other rows hold an
// unexpired lease. On success t carries the new lease, which
// FinishTriggerRun must present.
func ClaimTrigger(db *sql.DB, t *Trigger, pid int, now, until time.Time, maxLive int) (bool, error) {
	u := TriggerTime(until)
	res, err := db.Exec(`UPDATE triggers SET lease_pid = ?, lease_until = ?
	    WHERE id = ? AND status = 'active' AND IFNULL(lease_pid,0) = ? AND IFNULL(lease_until,'') = ?
	      AND next_run_at = ?
	      AND (SELECT COUNT(*) FROM triggers WHERE id != ? AND lease_until > ?) < ?`,
		pid, u, t.ID, t.LeasePID, t.LeaseUntil, t.NextRunAt, t.ID, TriggerTime(now), maxLive)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return false, nil
	}
	t.LeasePID, t.LeaseUntil = pid, u
	return true, nil
}

// TriggerRun is the outcome of one check run.
type TriggerRun struct {
	At     time.Time
	Exit   int
	Output string // trimmed stdout, capped by the caller
	Stderr string // capped by the caller
	FP     string // fingerprint of the full stdout; "" when not fired
	Fired  bool   // exit 0 with non-empty stdout
}

// FinishTriggerRun records run r of t (claimed by t.LeasePID/t.LeaseUntil)
// and, when it fired with output different from the last fire, inserts msg
// in the same transaction. It returns whether msg was inserted. A run
// whose lease was lost (reclaimed after expiry) records nothing. A once
// trigger retires on its first fire; one past its ttl retires either way.
// The lease is released.
func FinishTriggerRun(db *sql.DB, t *Trigger, r TriggerRun, msg *BusMessage) (bool, error) {
	every, err := time.ParseDuration(t.Every)
	if err != nil || every <= 0 {
		every = time.Minute
	}
	send := r.Fired && r.FP != t.LastFP && msg != nil
	status := "active"
	switch {
	case send && t.Once:
		status = "retired"
	case t.ExpiresAt != "" && TriggerTime(r.At) >= t.ExpiresAt:
		status = "retired"
	}
	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	q := `UPDATE triggers SET last_run_at = ?, last_exit = ?, last_output = ?, last_error = ?,
	        next_run_at = ?, status = ?, lease_pid = NULL, lease_until = NULL`
	args := []any{TriggerTime(r.At), r.Exit, r.Output, r.Stderr, TriggerTime(r.At.Add(every)), status}
	if send {
		q += `, last_fp = ?, fires = fires + 1`
		args = append(args, r.FP)
	}
	q += ` WHERE id = ? AND status = 'active' AND lease_pid = ? AND lease_until = ?`
	args = append(args, t.ID, t.LeasePID, t.LeaseUntil)
	res, err := tx.Exec(q, args...)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return false, nil // lease lost, paused or removed meanwhile
	}
	if send {
		if err := insertBusMessage(tx, msg); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	if send {
		afterInsert(db, msg)
	}
	return send, nil
}

// ReleaseTriggerLeases drops every lease pid holds (a waiter exiting with
// checks still running), so another waiter can re-run them at once
// instead of after the lease expires.
func ReleaseTriggerLeases(db *sql.DB, pid int) error {
	_, err := db.Exec(`UPDATE triggers SET lease_pid = NULL, lease_until = NULL WHERE lease_pid = ?`, pid)
	return err
}
