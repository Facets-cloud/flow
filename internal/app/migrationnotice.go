package app

import (
	"flow/internal/flowdb"
	"path/filepath"
)

// takeMigrationNotice returns (and clears) the notices a hook-triggered
// flow.db upgrade saved because hooks discard stderr: a failed backup,
// tasks the baseline demoted. "" when there are none or flow isn't set up.
func takeMigrationNotice() string {
	root, err := flowRoot()
	if err != nil {
		return ""
	}
	n, _ := flowdb.TakeMigrationNotice(filepath.Join(root, "flow.db"))
	return n
}
