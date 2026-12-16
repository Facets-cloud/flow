package flowdb

import (
	"database/sql"
	"fmt"
	"time"
)

type WakeAttempt struct {
	At         time.Time `json:"time"`
	Sender     string    `json:"sender"`
	SenderTask string    `json:"-"`
	Recipient  string    `json:"recipient"`
	Outcome    string    `json:"outcome"`
	Reason     string    `json:"reason"`
}

const (
	WakeOverBudget = "over-budget"
	WakePingPong   = "ping-pong"
)

// Fixed-width UTC timestamps keep range comparisons precise within a second.
const wakeTimeFormat = "2006-01-02T15:04:05.000000000Z"

func insertWakeAttempt(db queryRower, a WakeAttempt) (int64, error) {
	var id int64
	err := db.QueryRow(`INSERT INTO wake_log(at, sender, sender_task, recipient, outcome, reason)
		VALUES (?, ?, ?, ?, ?, ?) RETURNING id`,
		a.At.UTC().Format(wakeTimeFormat), a.Sender, a.SenderTask, a.Recipient, a.Outcome, a.Reason).Scan(&id)
	return id, err
}

func RecordWakeAttempt(db *sql.DB, a WakeAttempt) error {
	_, err := insertWakeAttempt(db, a)
	return err
}

func FinishWakeAttempt(db *sql.DB, id int64, outcome, reason string) error {
	_, err := db.Exec(`UPDATE wake_log SET outcome=?, reason=? WHERE id=?`, outcome, reason, id)
	return err
}

// ReserveWakeResume serializes both directions of the loop check. The
// reservation counts until the launcher reports its result or, if it
// crashes mid-launch, until the rolling window expires.
func ReserveWakeResume(db *sql.DB, a *WakeAttempt, budget int, notices func(reason string, user, sender bool) []*BusMessage) (int64, []*BusMessage, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback()
	a.Outcome, a.Reason = "starting", "resume requested"
	id, err := insertWakeAttempt(tx, *a) // take the writer lock before reading history
	if err != nil {
		return 0, nil, err
	}
	hour := a.At.UTC().Add(-time.Hour).Format(wakeTimeFormat)
	tenMinutes := a.At.UTC().Add(-10 * time.Minute).Format(wakeTimeFormat)
	var resumes int
	var budgetSeen, budgetSenderSeen bool
	err = tx.QueryRow(`SELECT
		COUNT(*) FILTER (WHERE outcome IN ('starting', 'resumed')),
		COUNT(*) FILTER (WHERE outcome='over-budget') > 0,
		COUNT(*) FILTER (WHERE outcome='over-budget' AND sender=?) > 0
		FROM wake_log WHERE recipient=? AND at>? AND id!=?`,
		a.Sender, a.Recipient, hour, id).Scan(&resumes, &budgetSeen, &budgetSenderSeen)
	if err != nil {
		return 0, nil, err
	}
	var notifyUser, notifySender bool
	if resumes >= budget {
		a.Outcome, a.Reason = WakeOverBudget, fmt.Sprintf("over wake budget for %s (%d resumes per hour)", a.Recipient, budget)
		notifyUser, notifySender = !budgetSeen, !budgetSenderSeen && a.Sender != BusUser
	} else if a.SenderTask != "" {
		var forward, reverse int
		var loopSeen bool
		err = tx.QueryRow(`SELECT
			COUNT(*) FILTER (WHERE sender_task=? AND outcome IN ('starting', 'resumed')),
			COUNT(*) FILTER (WHERE sender_task=? AND outcome IN ('starting', 'resumed')),
			COUNT(*) FILTER (WHERE outcome='ping-pong') > 0
			FROM wake_log WHERE at>? AND id!=? AND
			    ((sender_task=? AND recipient=?) OR (sender_task=? AND recipient=?))`,
			a.SenderTask, a.Recipient, tenMinutes, id,
			a.SenderTask, a.Recipient, a.Recipient, a.SenderTask).Scan(&forward, &reverse, &loopSeen)
		if err != nil {
			return 0, nil, err
		}
		if forward > 0 && reverse > 0 && forward+reverse > 4 {
			a.Outcome, a.Reason = WakePingPong, "ping-pong wake held between "+a.SenderTask+" and "+a.Recipient
			notifyUser = !loopSeen
		}
	}
	var out []*BusMessage
	if a.Outcome != "starting" {
		if _, err := tx.Exec(`UPDATE wake_log SET outcome=?, reason=? WHERE id=?`, a.Outcome, a.Reason, id); err != nil {
			return 0, nil, err
		}
		out = notices(a.Reason, notifyUser, notifySender)
		for _, m := range out {
			if err := insertBusMessage(tx, m); err != nil {
				return 0, nil, err
			}
		}
	}
	return id, out, tx.Commit()
}

func ListWakeAttempts(db *sql.DB, recipient string) ([]WakeAttempt, error) {
	sqlQuery := `SELECT at, sender, recipient, outcome, reason FROM wake_log`
	var args []any
	if recipient != "" {
		sqlQuery += ` WHERE recipient=?`
		args = append(args, recipient)
	}
	rows, err := db.Query(sqlQuery+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WakeAttempt{}
	for rows.Next() {
		var a WakeAttempt
		var at string
		if err := rows.Scan(&at, &a.Sender, &a.Recipient, &a.Outcome, &a.Reason); err != nil {
			return nil, err
		}
		a.At, err = time.Parse(wakeTimeFormat, at)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
