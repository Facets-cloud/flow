package app

import (
	"database/sql"

	"flow/internal/flowdb"
)

// The task mutation takes the write lock before collecting unread mail.
func closeTaskAndBounce(db *sql.DB, slug string, closeTask func(*sql.Tx) error) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := closeTask(tx); err != nil {
		return err
	}
	notices, err := flowdb.BounceUnreadTaskMail(tx, slug, newBusID)
	if err != nil {
		return err
	}
	if err := flowdb.CleanupTaskBus(tx, slug); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, m := range notices {
		if m.IsPeerOutbound() {
			dispatchPeer(db, m)
		} else {
			maybeDispatch(m)
		}
	}
	return nil
}
