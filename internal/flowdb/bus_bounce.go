package flowdb

import (
	"database/sql"
	"fmt"
	"strings"
)

// BounceUnreadTaskMail stores notices before CleanupTaskBus removes unread
// originals. The caller owns the write transaction and dispatches after commit.
func BounceUnreadTaskMail(tx *sql.Tx, slug string, newID func() string) ([]*BusMessage, error) {
	rows, err := tx.Query(`SELECT id, from_assignee, COALESCE(from_task_slug,''), body,
		COALESCE(peer,''), COALESCE(origin_ref,''), urgent
		FROM bus_messages WHERE to_task_slug=? AND status='pending' AND kind='message'
		AND (from_assignee!='flow' OR from_task_slug IS NOT NULL OR origin_ref IS NOT NULL)
		ORDER BY created_at, rowid`, slug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type address struct{ assignee, task, peer, replyTo string }
	lines := map[address][]string{}
	var senders []address
	total := 0
	anyUrgent := false
	for rows.Next() {
		var id, body, originRef string
		var from address
		var urgent bool
		if err := rows.Scan(&id, &from.assignee, &from.task, &body, &from.peer, &originRef, &urgent); err != nil {
			return nil, err
		}
		if from.peer != "" && originRef != "" {
			// A peer alias is shared by multiple remote tasks. Route each
			// notice using its original thread rather than grouping by alias.
			from.replyTo = id
		}
		if _, exists := lines[from]; !exists {
			senders = append(senders, from)
		}
		preview := []rune(body)
		preview = preview[:min(len(preview), 80)]
		lines[from] = append(lines[from], fmt.Sprintf("undeliverable: %s closed before reading %s: %s", slug, id, string(preview)))
		total++
		anyUrgent = anyUrgent || urgent
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	var notices []*BusMessage
	for _, from := range senders {
		m := &BusMessage{
			ID: newID(), CreatedAt: NowISO(), Kind: "message", FromAssignee: "flow",
			ToAssignee: from.assignee, ToTaskSlug: from.task, Body: strings.Join(lines[from], "\n"),
		}
		switch {
		case from.replyTo != "":
			m.ToAssignee, m.ToTaskSlug = from.peer, ""
			m.Peer, m.ReplyTo, m.Delivery = from.peer, from.replyTo, DeliveryDispatched
			// Keep the consumed inbound row as the reply anchor and dedupe key.
			if _, err := tx.Exec(`UPDATE bus_messages SET status='acked', acked_at=?, acked_by='flow' WHERE id=?`,
				NowISO(), from.replyTo); err != nil {
				return nil, err
			}
		case from.task != "":
			var active bool
			err := tx.QueryRow(`SELECT EXISTS(
				SELECT 1 FROM tasks WHERE slug=? AND status!='done' AND archived_at IS NULL)`, from.task).Scan(&active)
			if err != nil {
				return nil, err
			}
			if !active || from.task == slug {
				m.ToAssignee, m.ToTaskSlug = BusUser, ""
			}
		}
		m.FYI = m.ToTaskSlug == "" && !m.IsPeerOutbound()
		notices = append(notices, m)
	}
	if total > 0 {
		notices = append(notices, &BusMessage{
			ID: newID(), CreatedAt: NowISO(), Kind: "message", FromAssignee: "flow",
			ToAssignee: BusUser, Urgent: anyUrgent, FYI: !anyUrgent,
			Body: fmt.Sprintf("undeliverable: %s closed with %d unread message(s) from %d sender(s)", slug, total, len(senders)),
		})
	}
	for _, m := range notices {
		if err := insertBusMessage(tx, m); err != nil {
			return nil, err
		}
	}
	return notices, nil
}
