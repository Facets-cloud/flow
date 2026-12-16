package app

import (
	"database/sql"

	"flow/internal/flowdb"
)

func cleanupClosedTaskBus(db *sql.DB, slug string) error {
	notices, err := flowdb.BounceUnreadTaskMail(db, slug, newBusID)
	if err != nil {
		return err
	}
	for _, m := range notices {
		maybeDispatch(m)
	}
	return flowdb.CleanupTaskBus(db, slug)
}
