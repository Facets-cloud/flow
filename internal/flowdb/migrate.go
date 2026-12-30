package flowdb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Versioned schema migrations.
//
// flow.db carries its schema version in `PRAGMA user_version`. OpenDB reads
// it once; when it equals latestVersion() the open is a single shared-lock
// read — no probes, no DDL, no write lock. Otherwise the pending migrations
// run exactly once, under one BEGIN IMMEDIATE transaction, after a
// VACUUM INTO backup of the pre-migration file.
//
// Rules for adding a migration (also in AGENTS.md):
//   - Append only. Never edit, reorder or remove a shipped migration.
//   - Additive changes (new table, new nullable/defaulted column, new
//     index) are non-breaking: older binaries keep working on the DB.
//   - Mark Breaking: true only when an older binary would corrupt or
//     misread the new shape. That raises schema_meta.min_binary_schema
//     and older binaries refuse the DB with "run `flow upgrade`".
//   - A table rebuild copies columns from pragma_table_info dynamically,
//     never from a hard-coded list (unknown/legacy columns must survive).
//   - A data migration lives in the same migration as its schema change.
//   - No schema or data-fix writes outside migrate.go / baseline.go
//     (TestNoSchemaWritesOutsideMigrations enforces it).

// Migration is one step of the schema history. Up runs inside the
// migrator's transaction with foreign_keys OFF; it must not COMMIT,
// ROLLBACK or change pragmas that can't run in a transaction.
type Migration struct {
	Version  int
	Name     string
	Breaking bool
	Up       func(q querier) error
}

// migrations is the ordered schema history. Version N is migrations[N-1].
// A var (not const) only so tests can append a failing step.
var migrations = []Migration{
	{Version: 1, Name: "baseline", Up: baseline},
	{Version: 2, Name: "model-effort", Up: migrateModelEffort},
	{Version: 3, Name: "task-session-history", Up: migrateTaskSessionHistory},
	{Version: 4, Name: "schema-meta-shape", Up: migrateSchemaMetaShape},
	{Version: 5, Name: "wake-log", Up: migrateWakeLog},
	{Version: 6, Name: "session-host", Up: migrateSessionHost},
	{Version: 7, Name: "reminders", Up: migrateReminders},
	{Version: 8, Name: "reminder-checks", Up: migrateReminderChecks},
	{Version: 9, Name: "task-progress", Up: migrateTaskProgress},
}

func migrateTaskProgress(q querier) error {
	for _, col := range []struct{ name, definition string }{
		{"progress", "INTEGER"},
		{"progress_note", "TEXT"},
	} {
		exists, err := columnExists(q, "tasks", col.name)
		if err != nil {
			return err
		}
		if !exists {
			if _, err := q.Exec("ALTER TABLE tasks ADD COLUMN " + col.name + " " + col.definition); err != nil {
				return err
			}
		}
	}
	return nil
}

func migrateReminders(q querier) error {
	_, err := q.Exec(`CREATE TABLE IF NOT EXISTS reminders (
		kind TEXT NOT NULL DEFAULT 'time',
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		task_slug TEXT NOT NULL REFERENCES tasks(slug) ON DELETE CASCADE,
		instruction TEXT NOT NULL,
		ring_at TEXT NOT NULL,
		set_by TEXT NOT NULL,
		created_at TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_reminders_ring_at ON reminders(ring_at);`)
	return err
}

func migrateReminderChecks(q querier) error {
	columns := []struct{ name, definition string }{
		{"check_cmd", "TEXT NOT NULL DEFAULT ''"},
		{"match_re", "TEXT NOT NULL DEFAULT ''"},
		{"every_s", "INTEGER NOT NULL DEFAULT 0"},
		{"expires_at", "TEXT NOT NULL DEFAULT ''"},
		{"path_env", "TEXT NOT NULL DEFAULT ''"},
		{"home_env", "TEXT NOT NULL DEFAULT ''"},
		{"user_env", "TEXT NOT NULL DEFAULT ''"},
		{"lang_env", "TEXT NOT NULL DEFAULT ''"},
		{"fails", "INTEGER NOT NULL DEFAULT 0"},
		{"last_error", "TEXT NOT NULL DEFAULT ''"},
		{"last_output", "TEXT NOT NULL DEFAULT ''"},
		{"last_checked_at", "TEXT NOT NULL DEFAULT ''"},
		{"paused", "INTEGER NOT NULL DEFAULT 0"},
	}
	for _, col := range columns {
		exists, err := columnExists(q, "reminders", col.name)
		if err != nil {
			return err
		}
		if !exists {
			if _, err := q.Exec("ALTER TABLE reminders ADD COLUMN " + col.name + " " + col.definition); err != nil {
				return err
			}
		}
	}
	return nil
}

func migrateSessionHost(q querier) error {
	exists, err := columnExists(q, "tasks", "session_host")
	if err != nil || exists {
		return err
	}
	_, err = q.Exec(`ALTER TABLE tasks ADD COLUMN session_host TEXT`)
	return err
}

func migrateWakeLog(q querier) error {
	_, err := q.Exec(`CREATE TABLE IF NOT EXISTS wake_log (
		id INTEGER PRIMARY KEY,
		at TEXT NOT NULL,
		sender TEXT NOT NULL,
		recipient TEXT NOT NULL,
		outcome TEXT NOT NULL,
		reason TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_wake_log_recipient ON wake_log(recipient);`)
	return err
}

// migrateSchemaMetaShape (v4) makes sure schema_meta is flow's table. The
// baseline creates it with CREATE TABLE IF NOT EXISTS, so a DB that already
// had some other object named schema_meta (not made by any flow release)
// kept that one, and the compat-floor write that ends every migration pass
// failed with "table schema_meta has no column named id" on every open
// (v0.1.0). A foreign table is renamed aside, data kept; a view is dropped.
// Then flow's table is created. A no-op when the shape is already right.
func migrateSchemaMetaShape(q querier) error {
	var kind string
	err := q.QueryRow(`SELECT type FROM sqlite_master WHERE name = 'schema_meta'`).Scan(&kind)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("inspect schema_meta: %w", err)
	}
	switch kind {
	case "table":
		ok, err := schemaMetaIsFlows(q)
		if err != nil || ok {
			return err
		}
		aside, err := freeTableName(q, "schema_meta_preflow")
		if err != nil {
			return err
		}
		if _, err := q.Exec(fmt.Sprintf(`ALTER TABLE schema_meta RENAME TO %q`, aside)); err != nil {
			return fmt.Errorf("rename foreign schema_meta: %w", err)
		}
		noticef(q, "flow: flow.db had a schema_meta table flow did not create; kept it as %s\n", aside)
	case "view":
		if _, err := q.Exec(`DROP VIEW schema_meta`); err != nil {
			return fmt.Errorf("drop schema_meta view: %w", err)
		}
		noticef(q, "flow: dropped a schema_meta view flow did not create\n")
	case "":
	default:
		return fmt.Errorf("flow.db has a %s named schema_meta; rename it and retry", kind)
	}
	_, err = q.Exec(schemaMetaDDL)
	return err
}

// schemaMetaIsFlows reports whether schema_meta has flow's shape: an id
// INTEGER PRIMARY KEY (the upsert's conflict target), min_binary_schema,
// and no other column the floor upsert would leave NULL against NOT NULL.
func schemaMetaIsFlows(q querier) (bool, error) {
	rows, err := q.Query(`SELECT name, type, pk, "notnull", dflt_value IS NOT NULL FROM pragma_table_info('schema_meta')`)
	if err != nil {
		return false, fmt.Errorf("inspect schema_meta: %w", err)
	}
	defer rows.Close()
	var id, floor, otherRequired bool
	pks := 0
	for rows.Next() {
		var name, typ string
		var pk int
		var notNull, hasDefault bool
		if err := rows.Scan(&name, &typ, &pk, &notNull, &hasDefault); err != nil {
			return false, err
		}
		if pk > 0 {
			pks++
		}
		switch strings.ToLower(name) {
		case "id":
			id = pk > 0 && strings.EqualFold(typ, "INTEGER")
		case "min_binary_schema":
			floor = true
		default:
			// The floor upsert names only id and min_binary_schema.
			otherRequired = otherRequired || (notNull && !hasDefault)
		}
	}
	return id && floor && pks == 1 && !otherRequired, rows.Err()
}

// freeTableName returns base, or base_N for the first N not yet taken.
func freeTableName(q querier, base string) (string, error) {
	for i := 1; ; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s_%d", base, i)
		}
		var n int
		if err := q.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = ?`, name).Scan(&n); err != nil {
			return "", err
		}
		if n == 0 {
			return name, nil
		}
	}
}

// migrateTaskSessionHistory (v3) adds task_session_history: the sessions a
// task has left via `flow do --fresh` / a harness re-pin (#200). A new
// table, so additive. IF NOT EXISTS because the pre-versioning build that
// shipped it (alpha.41) created it on every open, so such DBs already
// have it at user_version 0.
func migrateTaskSessionHistory(q querier) error {
	_, err := q.Exec(`
CREATE TABLE IF NOT EXISTS task_session_history (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    task_slug        TEXT NOT NULL,
    harness          TEXT NOT NULL,
    session_id       TEXT NOT NULL,
    session_started  TEXT,
    ended_at         TEXT NOT NULL,
    reason           TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_task_session_history_task ON task_session_history(task_slug);`)
	return err
}

// migrateModelEffort (v2) adds the harness model / effort level picked with
// --model/--effort: tasks.model/effort (a spawn or resume; later launches
// reuse them) and owners.model/effort (every tick runs on them). Nullable,
// NULL = harness default; additive, so older binaries keep working. The
// exists-checks are for DBs written by the pre-versioning build that
// shipped these columns as per-open probes (#175): they carry the columns
// at user_version 0 and pass through v1 then here.
func migrateModelEffort(q querier) error {
	for _, c := range []struct{ table, col string }{
		{"tasks", "model"}, {"tasks", "effort"},
		{"owners", "model"}, {"owners", "effort"},
	} {
		if _, err := addColumnIfMissing(q, c.table, c.col,
			`ALTER TABLE `+c.table+` ADD COLUMN `+c.col+` TEXT`); err != nil {
			return err
		}
	}
	return nil
}

func latestVersion() int { return len(migrations) }

// LatestSchemaVersion is the schema version this binary migrates to.
func LatestSchemaVersion() int { return latestVersion() }

// compatFloor is the newest Breaking migration in the given history, or 0:
// a binary whose latest version is below it must not open the DB.
func compatFloor(ms []Migration) int {
	f := 0
	for _, m := range ms {
		if m.Breaking && m.Version > f {
			f = m.Version
		}
	}
	return f
}

// ErrSchemaTooNew is returned by OpenDB when flow.db was migrated by a
// newer flow whose changes this binary cannot safely run against.
var ErrSchemaTooNew = errors.New("flow.db schema is newer than this flow binary")

// Warnings receives non-fatal migrator notices (backup taken, DB newer
// than this binary but compatible); nil means os.Stderr. Hooks point it
// at io.Discard so their output stays clean.
var Warnings io.Writer

func warnf(format string, a ...any) {
	w := Warnings
	if w == nil {
		w = os.Stderr
	}
	fmt.Fprintf(w, format, a...)
}

// DeferNotices is set by hooks, whose stderr nobody reads. A migration
// notice the user must see (a failed backup, tasks demoted or stripped of
// a session by the baseline's data fixes) is then saved to
// MigrationNoticeFile next to flow.db instead of being lost, and shown by
// the next interactive command or session start (TakeMigrationNotice).
var DeferNotices bool

// MigrationNoticeFile holds deferred migration notices, next to flow.db.
const MigrationNoticeFile = "migration-notice.txt"

// migrationLog collects one migration pass's notices; important marks
// the ones worth saving when DeferNotices is set.
type migrationLog struct {
	buf       strings.Builder
	important bool
}

// noticef prints a user-facing migration notice (warnf) and records it on
// the pass's log, so a hook-triggered upgrade can save it.
func noticef(q querier, format string, a ...any) {
	warnf(format, a...)
	if cq, ok := q.(connQuerier); ok && cq.log != nil {
		fmt.Fprintf(&cq.log.buf, format, a...)
		cq.log.important = true
	}
}

// saveNotice appends a pass's notices to the notice file. Best effort: a
// DB dir we can't write to means flow.db itself wasn't writable either.
func saveNotice(path string, from, to int, log *migrationLog) {
	f, err := os.OpenFile(filepath.Join(filepath.Dir(path), MigrationNoticeFile),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s flow upgraded flow.db schema v%d → v%d during a background hook:\n%s",
		time.Now().UTC().Format(time.RFC3339), from, to, log.buf.String())
}

// TakeMigrationNotice returns and removes the saved notices for the DB at
// dbPath ("" when there are none). The file is renamed before it is read,
// so two concurrent callers never both show it.
func TakeMigrationNotice(dbPath string) (string, error) {
	p := filepath.Join(filepath.Dir(dbPath), MigrationNoticeFile)
	claimed := fmt.Sprintf("%s.taken-%d-%d", p, os.Getpid(), backupSeq.Add(1))
	if err := os.Rename(p, claimed); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	defer os.Remove(claimed)
	b, err := os.ReadFile(claimed)
	return string(b), err
}

// afterMigrate, when set (tests only), runs once per committed migration
// pass with the from/to versions.
var afterMigrate func(from, to int)

// backupSeq disambiguates backup names taken in the same nanosecond.
var backupSeq atomic.Int64

// keepBackups is how many pre-migration backups survive in backups/.
const keepBackups = 3

type openOptions struct {
	busyTimeoutMS int
	immediateTx   bool
}

// OpenDB opens (or creates) the SQLite database at path and brings its
// schema to latestVersion(). Every pooled connection gets busy_timeout
// (30s) and foreign_keys=ON via the DSN.
func OpenDB(path string) (*sql.DB, error) {
	return openDB(path, openOptions{busyTimeoutMS: 30000})
}

// OpenDBImmediate is OpenDB with `_txlock=immediate`: every db.Begin
// takes the RESERVED lock up front, so concurrent read-modify-write
// transactions (flow do's bootstrap) serialize at Begin instead of
// racing to the first write.
func OpenDBImmediate(path string) (*sql.DB, error) {
	return openDB(path, openOptions{busyTimeoutMS: 30000, immediateTx: true})
}

func openDB(path string, o openOptions) (*sql.DB, error) {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout("+strconv.Itoa(o.busyTimeoutMS)+")")
	q.Add("_pragma", "foreign_keys(1)")
	if o.immediateTx {
		q.Set("_txlock", "immediate")
	}
	db, err := sql.Open("sqlite", "file:"+dsnPath(path)+"?"+q.Encode())
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	if err := migrate(db, path); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// dsnPath escapes the characters a SQLite "file:" URI would otherwise
// interpret: '%' (SQLite decodes %HH), '?' (query start; the driver also
// splits the DSN there) and '#' (fragment). Plain paths are unchanged.
func dsnPath(path string) string {
	return strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(path)
}

func userVersion(q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (int, error) {
	var v int
	err := q.QueryRowContext(context.Background(), `PRAGMA user_version`).Scan(&v)
	return v, err
}

// migrate is the whole per-open schema step.
func migrate(db *sql.DB, path string) error {
	ctx := context.Background()
	v, err := userVersion(db)
	if err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	latest := latestVersion()
	if v == latest {
		return nil // fast path: one read, no write lock
	}
	if v > latest {
		return checkNewer(db, v, latest)
	}

	// Slow path. Take the write lock first and decide everything under
	// it: a concurrent open that waited here finds the migration done and
	// neither backs up (it would snapshot the already-migrated DB) nor
	// prunes (it could delete the one pre-migration backup).
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// Rebuild migrations need FK enforcement off; the pragma is a no-op
	// inside a transaction, so set it first and restore it before the
	// connection goes back to the pool.
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return fmt.Errorf("disable foreign_keys: %w", err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`) }()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return fmt.Errorf("begin migration: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(ctx, `ROLLBACK`)
		}
	}()

	// Re-read under the write lock: a concurrent open may have migrated
	// while we waited, in which case there is nothing left to do.
	from, err := userVersion(conn)
	if err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if from >= latest {
		committed = true
		_, _ = conn.ExecContext(ctx, `ROLLBACK`)
		if from > latest {
			return checkNewer(db, from, latest)
		}
		return nil
	}

	// Back up while holding the lock. VACUUM INTO can't run inside a
	// transaction, so it runs on another pooled connection: a reader,
	// which RESERVED admits, sees the committed pre-migration DB. The
	// backup is a safety net, not what keeps the data correct (the
	// migration below is one transaction that rolls back on failure), so
	// a failed backup (full disk, unwritable backups/) warns and goes on
	// rather than leaving flow.db unopenable.
	log := &migrationLog{}
	var tables int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table'`).Scan(&tables); err != nil {
		return fmt.Errorf("inspect schema: %w", err)
	}
	backup, backupErr := "", error(nil)
	if tables > 0 {
		if backup, backupErr = backupDBFn(db, path, from); backupErr != nil {
			backup = ""
			msg := fmt.Sprintf("flow: could not back up flow.db before migrating (%v); migrating without a backup\n", backupErr)
			warnf("%s", msg)
			log.buf.WriteString(msg)
			log.important = true
		}
	}

	q := connQuerier{ctx: ctx, c: conn, log: log}
	fkBefore, err := fkViolations(q)
	if err != nil {
		return err
	}
	for _, m := range migrations[from:] {
		if err := m.Up(q); err != nil {
			return fmt.Errorf("migrate schema v%d (%s): %w", m.Version, m.Name, err)
		}
	}
	fkAfter, err := fkViolations(q)
	if err != nil {
		return err
	}
	// Compare by identity, not totals: a migration that fixes one
	// pre-existing violation and introduces another must still fail.
	var added []string
	for v, n := range fkAfter {
		if n > fkBefore[v] {
			added = append(added, v)
		}
	}
	if len(added) > 0 {
		sort.Strings(added)
		return fmt.Errorf("migrate schema v%d→v%d: foreign_key_check found %d new violation(s): %s",
			from, latest, len(added), strings.Join(added[:min(len(added), 5)], "; "))
	}
	if _, err := q.Exec(
		`INSERT INTO schema_meta (id, min_binary_schema) VALUES (1, ?)
		 ON CONFLICT(id) DO UPDATE SET min_binary_schema = MAX(min_binary_schema, excluded.min_binary_schema)`,
		compatFloor(migrations)); err != nil {
		return fmt.Errorf("record compat floor: %w", err)
	}
	if _, err := q.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, latest)); err != nil {
		return fmt.Errorf("set schema version: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return fmt.Errorf("commit migration: %w", err)
	}
	committed = true
	var done string
	switch {
	case backup != "":
		done = fmt.Sprintf("flow: migrated flow.db schema v%d → v%d (backup: %s)\n", from, latest, backup)
	case backupErr != nil:
		done = fmt.Sprintf("flow: migrated flow.db schema v%d → v%d (no backup)\n", from, latest)
	}
	if done != "" {
		warnf("%s", done)
		log.buf.WriteString(done)
	}
	if DeferNotices && log.important {
		saveNotice(path, from, latest, log)
	}
	if afterMigrate != nil {
		afterMigrate(from, latest)
	}
	return nil
}

// checkNewer handles a DB migrated by a newer binary: proceed when its
// compat floor still admits this binary, refuse otherwise.
func checkNewer(db *sql.DB, v, latest int) error {
	floor := 0
	err := db.QueryRow(`SELECT min_binary_schema FROM schema_meta WHERE id = 1`).Scan(&floor)
	if err != nil && !errors.Is(err, sql.ErrNoRows) && !strings.Contains(err.Error(), "no such table") {
		return fmt.Errorf("read compat floor: %w", err)
	}
	if floor > latest {
		return fmt.Errorf("%w: flow.db was upgraded by a newer flow (schema v%d, needs a binary at schema v%d or later; this one is v%d); run `flow upgrade`",
			ErrSchemaTooNew, v, floor, latest)
	}
	warnf("flow: flow.db schema v%d is newer than this binary (v%d) but compatible; consider `flow upgrade`\n", v, latest)
	return nil
}

// fkViolations returns PRAGMA foreign_key_check as a multiset of stable
// violation identities: "child(cols) → parent(cols) row[pk]=… fk=…".
// rowid and the FK ordinal are not stable across a table rebuild (the
// copy renumbers rowids; a new DDL can reorder constraints), so the key
// names the relationship by its columns and the row by its declared
// primary key, plus the dangling FK values. A table without a declared
// primary key is keyed by the FK values alone; the count disambiguates.
func fkViolations(q querier) (map[string]int, error) {
	type hit struct {
		table, parent string
		rowid         sql.NullInt64 // NULL for WITHOUT ROWID tables
		fkid          int
	}
	rows, err := q.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return nil, fmt.Errorf("foreign_key_check: %w", err)
	}
	var hits []hit
	for rows.Next() {
		var h hit
		if err := rows.Scan(&h.table, &h.rowid, &h.parent, &h.fkid); err != nil {
			rows.Close()
			return nil, fmt.Errorf("foreign_key_check: %w", err)
		}
		hits = append(hits, h)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	type fk struct{ from, to []string }
	fks := map[string]map[int]fk{}
	pks := map[string][]string{}
	set := map[string]int{}
	for _, h := range hits {
		if _, ok := fks[h.table]; !ok {
			m, err := fkColumns(q, h.table)
			if err != nil {
				return nil, err
			}
			fks[h.table] = map[int]fk{}
			for id, c := range m {
				fks[h.table][id] = fk{c[0], c[1]}
			}
			if pks[h.table], err = pkColumns(q, h.table); err != nil {
				return nil, err
			}
		}
		f := fks[h.table][h.fkid]
		key := fmt.Sprintf("%s(%s) → %s(%s)", h.table, strings.Join(f.from, ","),
			h.parent, strings.Join(f.to, ","))
		if h.rowid.Valid {
			pk, err := quotedValues(q, h.table, pks[h.table], h.rowid.Int64)
			if err != nil {
				return nil, err
			}
			fv, err := quotedValues(q, h.table, f.from, h.rowid.Int64)
			if err != nil {
				return nil, err
			}
			if pk != "" {
				key += " row[" + strings.Join(pks[h.table], ",") + "]=" + pk
			}
			key += " fk=" + fv
		}
		set[key]++
	}
	return set, nil
}

// fkColumns maps each FK id of table to its (from, to) column lists.
func fkColumns(q querier, table string) (map[int][2][]string, error) {
	rows, err := q.Query(`SELECT id, "from", COALESCE("to", '') FROM pragma_foreign_key_list(?) ORDER BY id, seq`, table)
	if err != nil {
		return nil, fmt.Errorf("foreign_key_list(%s): %w", table, err)
	}
	defer rows.Close()
	out := map[int][2][]string{}
	for rows.Next() {
		var id int
		var from, to string
		if err := rows.Scan(&id, &from, &to); err != nil {
			return nil, err
		}
		c := out[id]
		c[0], c[1] = append(c[0], from), append(c[1], to)
		out[id] = c
	}
	return out, rows.Err()
}

// pkColumns is table's declared primary key, in key order (nil if none).
func pkColumns(q querier, table string) ([]string, error) {
	rows, err := q.Query(`SELECT name FROM pragma_table_info(?) WHERE pk > 0 ORDER BY pk`, table)
	if err != nil {
		return nil, fmt.Errorf("table_info(%s): %w", table, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// quotedValues is the SQL-quoted values of cols in table's row rowid,
// comma-joined ("" for no columns).
func quotedValues(q querier, table string, cols []string, rowid int64) (string, error) {
	if len(cols) == 0 {
		return "", nil
	}
	exprs := make([]string, len(cols))
	for i, c := range cols {
		exprs[i] = "quote(" + quoteIdent(c) + ")"
	}
	var v string
	err := q.QueryRow(`SELECT `+strings.Join(exprs, " || ',' || ")+
		` FROM `+quoteIdent(table)+` WHERE rowid = ?`, rowid).Scan(&v)
	if err != nil {
		return "", fmt.Errorf("read %s row %d: %w", table, rowid, err)
	}
	return v, nil
}

// backupDBFn is backupDB; a var so tests can make backups fail.
var backupDBFn = backupDB

// backupDB writes a consistent copy of the DB to <dir>/backups/ and prunes
// all but the newest keepBackups copies. Returns the backup path.
func backupDB(db *sql.DB, path string, from int) (string, error) {
	dir := filepath.Join(filepath.Dir(path), "backups")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s.bak-v%d-%s-%d-%d", filepath.Base(path), from,
		time.Now().UTC().Format("20060102T150405.000000000Z"), os.Getpid(), backupSeq.Add(1))
	dst := filepath.Join(dir, name)
	// Write under a name pruneBackups ignores, then rename: a concurrent
	// opener's prune must never delete a backup that is still being written.
	tmp := filepath.Join(dir, ".tmp-"+name)
	if _, err := db.Exec(`VACUUM INTO ?`, tmp); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	pruneBackups(dir, filepath.Base(path)+".bak-")
	return dst, nil
}

func pruneBackups(dir, prefix string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type bk struct {
		path string
		mod  time.Time
	}
	var bs []bk
	for _, e := range ents {
		if e.IsDir() || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		bs = append(bs, bk{filepath.Join(dir, e.Name()), info.ModTime()})
	}
	sort.Slice(bs, func(i, j int) bool {
		if !bs[i].mod.Equal(bs[j].mod) {
			return bs[i].mod.After(bs[j].mod)
		}
		return bs[i].path > bs[j].path
	})
	for _, b := range bs[min(len(bs), keepBackups):] {
		_ = os.Remove(b.path)
	}
}

// querier is what migrations run against: *sql.DB in tests, the
// migrator's single connection (via connQuerier) for real.
type querier interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

type connQuerier struct {
	ctx context.Context
	c   *sql.Conn
	log *migrationLog
}

func (q connQuerier) Exec(s string, a ...any) (sql.Result, error) {
	return q.c.ExecContext(q.ctx, s, a...)
}
func (q connQuerier) Query(s string, a ...any) (*sql.Rows, error) {
	return q.c.QueryContext(q.ctx, s, a...)
}
func (q connQuerier) QueryRow(s string, a ...any) *sql.Row {
	return q.c.QueryRowContext(q.ctx, s, a...)
}
