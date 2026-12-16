package flowdb

import (
	"database/sql"
	"time"
)

type WakeAttempt struct {
	At        time.Time `json:"time"`
	Sender    string    `json:"sender"`
	Recipient string    `json:"recipient"`
	Outcome   string    `json:"outcome"`
	Reason    string    `json:"reason"`
}

// Fixed-width UTC timestamps keep stored values consistent within a second.
const wakeTimeFormat = "2006-01-02T15:04:05.000000000Z"

func RecordWakeAttempt(db *sql.DB, a WakeAttempt) error {
	_, err := db.Exec(`INSERT INTO wake_log(at, sender, recipient, outcome, reason)
		VALUES (?, ?, ?, ?, ?)`,
		a.At.UTC().Format(wakeTimeFormat), a.Sender, a.Recipient, a.Outcome, a.Reason)
	return err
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
