package flowdb

import (
	"database/sql"
	"fmt"
	"strings"
)

// BounceUnreadTaskMail replaces unread originals with notices in a single
// transaction. A concurrent pop wins if it acks first. A failed insert
// rolls back the deletion, leaving the original mail available to retry.
func BounceUnreadTaskMail(db *sql.DB, slug string, newID func() string) ([]*BusMessage, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`DELETE FROM bus_messages WHERE to_task_slug=? AND status='pending'
		RETURNING id, kind, from_assignee, COALESCE(from_task_slug,''), body`, slug)
	if err != nil {
		return nil, err
	}
	type address struct{ assignee, task string }
	lines := map[address][]string{}
	var senders []address
	total := 0
	for rows.Next() {
		var id, kind, body string
		var from address
		if err := rows.Scan(&id, &kind, &from.assignee, &from.task, &body); err != nil {
			rows.Close()
			return nil, err
		}
		// Broadcasts are subscriptions, and synthetic notices must never
		// generate a second bounce when their recipient closes.
		if kind != "message" || (from.assignee == "flow" && from.task == "") {
			continue
		}
		if _, exists := lines[from]; !exists {
			senders = append(senders, from)
		}
		preview := []rune(body)
		preview = preview[:min(len(preview), 80)]
		lines[from] = append(lines[from], fmt.Sprintf("undeliverable: %s closed before reading %s: %s", slug, id, string(preview)))
		total++
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	var notices []*BusMessage
	for _, from := range senders {
		to := from
		if to.task != "" {
			var active bool
			err := tx.QueryRow(`SELECT EXISTS(
				SELECT 1 FROM tasks WHERE slug=? AND status!='done' AND archived_at IS NULL)`, to.task).Scan(&active)
			if err != nil {
				return nil, err
			}
			if !active || to.task == slug {
				to = address{assignee: BusUser}
			}
		}
		notices = append(notices, &BusMessage{
			ID: newID(), CreatedAt: NowISO(), Kind: "message", FromAssignee: "flow",
			ToAssignee: to.assignee, ToTaskSlug: to.task, Body: strings.Join(lines[from], "\n"),
			FYI: to.task == "",
		})
	}
	if total > 0 {
		notices = append(notices, &BusMessage{
			ID: newID(), CreatedAt: NowISO(), Kind: "message", FromAssignee: "flow",
			ToAssignee: BusUser, Urgent: true,
			Body: fmt.Sprintf("undeliverable: %s closed with %d unread message(s) from %d sender(s)", slug, total, len(senders)),
		})
	}
	for _, m := range notices {
		if err := insertBusMessage(tx, m); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return notices, nil
}
