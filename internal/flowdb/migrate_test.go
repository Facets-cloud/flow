package flowdb

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// legacyColumns are columns real DBs carry that current code neither
// creates nor drops: tasks.deleted_at / forked_from_slug from unreleased
// branches, and bus_messages.attempts / next_notify_at from the
// alpha.27 escalation schedule (removed in a later release). The baseline
// keeps them (and their data); they are the only allowed difference
// between a migrated fixture and a fresh DB.
var legacyColumns = map[string]bool{
	"tasks.deleted_at":            true,
	"tasks.forked_from_slug":      true,
	"bus_messages.attempts":       true,
	"bus_messages.next_notify_at": true,
}

func fixtureFiles(t *testing.T) []string {
	t.Helper()
	fs, err := filepath.Glob(filepath.Join("testdata", "schemas", "*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) < 5 {
		t.Fatalf("expected historical schema fixtures under testdata/schemas, found %d", len(fs))
	}
	return fs
}

// loadFixture replays a fixture dump into a new flow.db (no flow code
// involved) and returns its path.
func loadFixture(t *testing.T, fixture string) string {
	t.Helper()
	b, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "flow.db")
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(string(b)); err != nil {
		t.Fatalf("load %s: %v", fixture, err)
	}
	return path
}

func rawOpen(t *testing.T, path string) *sql.DB {
	t.Helper()
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	return raw
}

// schemaShape is a normalized description of every table (columns with
// type/notnull/default/pk, foreign keys) and index (columns, unique,
// partial), sorted, so two DBs with the same logical schema compare equal
// whatever order their columns were added in. Columns in skip are left out.
func schemaShape(t *testing.T, db *sql.DB, skip map[string]bool) string {
	t.Helper()
	var lines []string
	tables, err := queryStrings(db, `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tbl := range tables {
		rows, err := db.Query(`SELECT name, type, "notnull", COALESCE(dflt_value,''), pk FROM pragma_table_info(?)`, tbl)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var name, typ, dflt string
			var nn, pk int
			if err := rows.Scan(&name, &typ, &nn, &dflt, &pk); err != nil {
				t.Fatal(err)
			}
			if skip[tbl+"."+name] {
				continue
			}
			lines = append(lines, fmt.Sprintf("col %s.%s %s nn=%d dflt=%s pk=%d", tbl, name, typ, nn, dflt, pk))
		}
		rows.Close()
		rows, err = db.Query(`SELECT "table", "from", COALESCE("to",''), on_update, on_delete FROM pragma_foreign_key_list(?)`, tbl)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var to, from, toCol, onUpd, onDel string
			if err := rows.Scan(&to, &from, &toCol, &onUpd, &onDel); err != nil {
				t.Fatal(err)
			}
			lines = append(lines, fmt.Sprintf("fk %s.%s -> %s(%s) on_update=%s on_delete=%s", tbl, from, to, toCol, onUpd, onDel))
		}
		rows.Close()
		rows, err = db.Query(`SELECT name, "unique", partial FROM pragma_index_list(?) WHERE origin != 'pk'`, tbl)
		if err != nil {
			t.Fatal(err)
		}
		type idx struct {
			name       string
			uniq, part int
		}
		var idxs []idx
		for rows.Next() {
			var i idx
			if err := rows.Scan(&i.name, &i.uniq, &i.part); err != nil {
				t.Fatal(err)
			}
			idxs = append(idxs, i)
		}
		rows.Close()
		for _, i := range idxs {
			cols, err := queryStrings(db, `SELECT COALESCE(name,'') FROM pragma_index_info(?) ORDER BY seqno`, i.name)
			if err != nil {
				t.Fatal(err)
			}
			lines = append(lines, fmt.Sprintf("idx %s on %s(%s) unique=%d partial=%d",
				i.name, tbl, strings.Join(cols, ","), i.uniq, i.part))
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func freshShape(t *testing.T) string {
	t.Helper()
	db := openTempDB(t)
	return schemaShape(t, db, nil)
}

func tableCounts(t *testing.T, db *sql.DB) map[string]int {
	t.Helper()
	tables, err := queryStrings(db, `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, tbl := range tables {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM ` + quoteIdent(tbl)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		out[tbl] = n
	}
	return out
}

// taskKeys is every task's identity and user-visible fields, for
// before/after comparison across a migration.
func taskKeys(t *testing.T, db *sql.DB) []string {
	t.Helper()
	keys, err := queryStrings(db, `SELECT slug || '|' || name || '|' || COALESCE(project_slug,'') || '|' ||
		priority || '|' || work_dir || '|' || COALESCE(waiting_on,'') || '|' || created_at || '|' || COALESCE(archived_at,'')
		FROM tasks ORDER BY slug`)
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

func diffLines(a, b string) string {
	as, bs := map[string]bool{}, map[string]bool{}
	for _, l := range strings.Split(a, "\n") {
		as[l] = true
	}
	for _, l := range strings.Split(b, "\n") {
		bs[l] = true
	}
	var out []string
	for l := range as {
		if !bs[l] {
			out = append(out, "- "+l)
		}
	}
	for l := range bs {
		if !as[l] {
			out = append(out, "+ "+l)
		}
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

// TestUpgradeFromEveryFixture opens a DB written by every historical
// release (plus hand-made drift shapes) with this binary: it must migrate
// to the latest version, end at exactly the fresh-DB schema, and keep
// every row.
func TestUpgradeFromEveryFixture(t *testing.T) {
	want := freshShape(t)
	for _, fx := range fixtureFiles(t) {
		t.Run(filepath.Base(fx), func(t *testing.T) {
			path := loadFixture(t, fx)
			raw := rawOpen(t, path)
			if v, _ := userVersion(raw); v != 0 {
				t.Fatalf("fixture user_version = %d, want 0 (pre-versioning)", v)
			}
			before := tableCounts(t, raw)
			beforeTasks := taskKeys(t, raw)
			legacyBefore, _ := queryStrings(raw, `SELECT name FROM pragma_table_info('tasks') WHERE name IN ('deleted_at','forked_from_slug') ORDER BY name`)

			db, err := OpenDB(path)
			if err != nil {
				t.Fatalf("OpenDB: %v", err)
			}
			defer db.Close()
			if v, _ := userVersion(db); v != latestVersion() {
				t.Errorf("user_version = %d, want %d", v, latestVersion())
			}
			if got := schemaShape(t, db, legacyColumns); got != want {
				t.Errorf("migrated schema != fresh schema:\n%s", diffLines(want, got))
			}
			legacyAfter, _ := queryStrings(db, `SELECT name FROM pragma_table_info('tasks') WHERE name IN ('deleted_at','forked_from_slug') ORDER BY name`)
			if strings.Join(legacyBefore, ",") != strings.Join(legacyAfter, ",") {
				t.Errorf("legacy columns before %v, after %v", legacyBefore, legacyAfter)
			}
			after := tableCounts(t, db)
			for tbl, n := range before {
				if tbl == "bus_listeners" { // dropped by design (retired feature)
					continue
				}
				if after[tbl] != n {
					t.Errorf("table %s: %d rows before, %d after", tbl, n, after[tbl])
				}
			}
			if got := taskKeys(t, db); strings.Join(got, "\n") != strings.Join(beforeTasks, "\n") {
				t.Errorf("task rows changed:\nbefore %v\nafter  %v", beforeTasks, got)
			}
			var fkViol int
			if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&fkViol); err != nil {
				t.Errorf("foreign_key_check: %v", err)
			} else if fkViol != 0 {
				t.Errorf("foreign_key_check: %d violation(s) after migration", fkViol)
			}
			// The commands' read paths work on the migrated DB.
			if _, err := ListTasks(db, TaskFilter{IncludeArchived: true}); err != nil {
				t.Errorf("ListTasks: %v", err)
			}
			if _, err := ListProjects(db, ProjectFilter{IncludeArchived: true}); err != nil {
				t.Errorf("ListProjects: %v", err)
			}
			// And the second open is the fast path: no migration, no backup.
			db.Close()
			n := 0
			afterMigrate = func(int, int) { n++ }
			defer func() { afterMigrate = nil }()
			db2, err := OpenDB(path)
			if err != nil {
				t.Fatal(err)
			}
			db2.Close()
			if n != 0 {
				t.Errorf("second open migrated again")
			}
		})
	}
}

// Legacy-column data survives the session-invariant table rebuild (the old
// rebuild copied a fixed column list and silently dropped them).
func TestBaselineRebuildKeepsLegacyColumnData(t *testing.T) {
	path := loadFixture(t, filepath.Join("testdata", "schemas", "drift-legacy-columns.sql"))
	want, err := queryStrings(rawOpen(t, path), `SELECT slug || '|' || COALESCE(deleted_at,'') || '|' || COALESCE(parent_slug,'') FROM tasks ORDER BY slug`)
	if err != nil {
		t.Fatal(err)
	}
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var ddl string
	_ = db.QueryRow(`SELECT sql FROM sqlite_master WHERE name='tasks'`).Scan(&ddl)
	if !strings.Contains(ddl, "session_id IS NOT NULL") {
		t.Fatalf("fixture should have gone through the invariant rebuild; ddl: %s", ddl)
	}
	got, err := queryStrings(db, `SELECT slug || '|' || COALESCE(deleted_at,'') || '|' || COALESCE(parent_slug,'') FROM tasks ORDER BY slug`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("legacy column data lost:\nwant %v\ngot  %v", want, got)
	}
}

// The data fixes inside the baseline keep their semantics on a drifted DB:
// duplicate session_ids are deduped (newest keeps it) and in-progress rows
// without a session are demoted to backlog.
func TestBaselineDriftDataFixes(t *testing.T) {
	path := loadFixture(t, filepath.Join("testdata", "schemas", "drift-sessions.sql"))
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := queryStrings(db, `SELECT slug || '|' || status || '|' || COALESCE(session_id,'') FROM tasks WHERE slug LIKE 'drift-%' ORDER BY slug`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"drift-dup-new|in-progress|11111111-1111-4111-8111-111111111111",
		"drift-dup-old|backlog|",
		"drift-nosession|backlog|",
	}
	if strings.Join(rows, "\n") != strings.Join(want, "\n") {
		t.Errorf("drift rows:\ngot  %v\nwant %v", rows, want)
	}
}

func TestFreshDBIsAtLatestVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flow.db")
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if v, _ := userVersion(db); v != latestVersion() {
		t.Errorf("user_version = %d, want %d", v, latestVersion())
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), "backups")); !os.IsNotExist(err) {
		t.Errorf("a fresh DB must not be backed up (stat err %v)", err)
	}
}

// A path with URI-significant characters opens the file it names, not a
// %-decoded or ?/#-truncated variant of it.
func TestOpenDBPathWithURIChars(t *testing.T) {
	for _, name := range []string{"flow%20work", "a?b", "c#d", "plain"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), name)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "flow.db")
			db, err := OpenDB(path)
			if err != nil {
				t.Fatal(err)
			}
			db.Close()
			if _, err := os.Stat(path); err != nil {
				t.Errorf("DB not created at %q: %v", path, err)
			}
			db, err = OpenDB(path) // reopen hits the fast path on the same file
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if v, _ := userVersion(db); v != latestVersion() {
				t.Errorf("user_version = %d, want %d", v, latestVersion())
			}
		})
	}
}

// A current DB opens without taking the write lock: another process
// holding RESERVED (BEGIN IMMEDIATE + a write) must not stall the open.
// The pre-versioning OpenDB stalled here until the writer committed.
func TestSecondOpenDoesNoWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flow.db")
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	insertProject(t, db, "alpha", "Alpha", "/tmp/alpha", "high")
	db.Close()

	holder := rawOpen(t, path)
	conn, err := holder.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(t.Context(), `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), `UPDATE projects SET name='Held' WHERE slug='alpha'`); err != nil {
		t.Fatal(err)
	}
	defer conn.ExecContext(t.Context(), `ROLLBACK`)

	start := time.Now()
	db2, err := openDB(path, openOptions{busyTimeoutMS: 100})
	if err != nil {
		t.Fatalf("open while another connection holds the write lock: %v", err)
	}
	defer db2.Close()
	if p, err := GetProject(db2, "alpha"); err != nil || p.Name != "Alpha" {
		t.Errorf("read under a held write lock: %+v %v", p, err)
	}
	if d := time.Since(start); d > 90*time.Millisecond {
		t.Errorf("open took %v; it should not wait on the writer", d)
	}
}

// Every pooled connection enforces foreign keys (the pragma is in the
// DSN; it used to be a db.Exec that reached one connection only).
func TestForeignKeysOnEveryPooledConnection(t *testing.T) {
	db := openTempDB(t)
	var conns []*sql.Conn
	for range 4 {
		c, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	for i, c := range conns {
		var on int
		if err := c.QueryRowContext(t.Context(), `PRAGMA foreign_keys`).Scan(&on); err != nil || on != 1 {
			t.Errorf("conn %d: foreign_keys=%d err=%v", i, on, err)
		}
		c.Close()
	}
}

// Eight processes' worth of first opens on an old DB: all succeed, the
// migration commits exactly once (the rest find it done under the lock).
func TestConcurrentFirstOpensMigrateOnce(t *testing.T) {
	fs := fixtureFiles(t)
	path := loadFixture(t, fs[0])
	var runs atomic.Int32
	afterMigrate = func(int, int) { runs.Add(1) }
	defer func() { afterMigrate = nil }()
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			db, err := OpenDB(path)
			if err == nil {
				_, err = ListTasks(db, TaskFilter{})
				db.Close()
			}
			errs[i] = err
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("open %d: %v", i, err)
		}
	}
	if got := runs.Load(); got != 1 {
		t.Errorf("migration committed %d times, want 1", got)
	}
	bks, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "backups", "flow.db.bak-*"))
	if len(bks) < 1 || len(bks) > keepBackups {
		t.Errorf("backups = %d, want 1..%d", len(bks), keepBackups)
	}
}

func withMigrations(t *testing.T, extra ...Migration) {
	t.Helper()
	saved := migrations
	migrations = append(append([]Migration{}, saved...), extra...)
	t.Cleanup(func() { migrations = saved })
}

// A migration that fails halfway leaves the DB exactly as it was (DDL is
// transactional; baseline and the failing step share one transaction) and
// the pre-migration backup intact and readable.
func TestMidMigrationFailureLeavesDBAndBackupIntact(t *testing.T) {
	fs := fixtureFiles(t)
	path := loadFixture(t, fs[len(fs)-1])
	raw := rawOpen(t, path)
	beforeShape := schemaShape(t, raw, nil)
	beforeCounts := tableCounts(t, raw)
	raw.Close()

	boom := errors.New("boom")
	withMigrations(t, Migration{
		Version: latestVersion() + 1, Name: "explodes",
		Up: func(q querier) error {
			if _, err := q.Exec(`ALTER TABLE tasks ADD COLUMN half_done TEXT`); err != nil {
				return err
			}
			if _, err := q.Exec(`UPDATE tasks SET name = 'clobbered'`); err != nil {
				return err
			}
			return boom
		},
	})
	if _, err := OpenDB(path); err == nil || !errors.Is(err, boom) {
		t.Fatalf("OpenDB err = %v, want boom", err)
	}

	after := rawOpen(t, path)
	if v, _ := userVersion(after); v != 0 {
		t.Errorf("user_version = %d after failed migration, want 0", v)
	}
	if got := schemaShape(t, after, nil); got != beforeShape {
		t.Errorf("schema changed by failed migration:\n%s", diffLines(beforeShape, got))
	}
	if got := tableCounts(t, after); fmt.Sprint(got) != fmt.Sprint(beforeCounts) {
		t.Errorf("rows changed: %v → %v", beforeCounts, got)
	}
	var clobbered int
	_ = after.QueryRow(`SELECT COUNT(*) FROM tasks WHERE name='clobbered'`).Scan(&clobbered)
	if clobbered != 0 {
		t.Errorf("%d task names clobbered by a rolled-back migration", clobbered)
	}

	bks, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "backups", "flow.db.bak-v0-*"))
	if len(bks) != 1 {
		t.Fatalf("backups = %v, want exactly one v0 backup", bks)
	}
	bk := rawOpen(t, bks[0])
	if got := schemaShape(t, bk, nil); got != beforeShape {
		t.Errorf("backup schema differs from original:\n%s", diffLines(beforeShape, got))
	}
	if got := tableCounts(t, bk); fmt.Sprint(got) != fmt.Sprint(beforeCounts) {
		t.Errorf("backup rows %v, original %v", got, beforeCounts)
	}
}

func TestBackupsKeepNewestThree(t *testing.T) {
	fs := fixtureFiles(t)
	path := loadFixture(t, fs[0])
	for i := range 5 {
		db, err := OpenDB(path)
		if err != nil {
			t.Fatal(err)
		}
		resetSchemaVersion(t, db)
		db.Close()
		_ = i
		time.Sleep(10 * time.Millisecond) // distinct mtimes
	}
	bks, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "backups", "flow.db.bak-*"))
	if len(bks) != keepBackups {
		t.Errorf("backups = %d, want %d: %v", len(bks), keepBackups, bks)
	}
}

func setVersionAndFloor(t *testing.T, path string, version, floor int) {
	t.Helper()
	raw := rawOpen(t, path)
	if _, err := raw.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, version)); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`UPDATE schema_meta SET min_binary_schema = ?`, floor); err != nil {
		t.Fatal(err)
	}
	raw.Close()
}

func captureWarnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	saved := Warnings
	Warnings = &buf
	t.Cleanup(func() { Warnings = saved })
	return &buf
}

// A DB migrated by a newer, compatible flow (floor ≤ our latest) opens,
// untouched, with a one-line warning: downgrades keep working.
func TestNewerCompatibleDBOpens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flow.db")
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	insertProject(t, db, "alpha", "Alpha", "/tmp/alpha", "high")
	db.Close()
	setVersionAndFloor(t, path, latestVersion()+3, latestVersion())

	warn := captureWarnings(t)
	db, err = OpenDB(path)
	if err != nil {
		t.Fatalf("newer compatible DB refused: %v", err)
	}
	defer db.Close()
	if _, err := GetProject(db, "alpha"); err != nil {
		t.Errorf("read: %v", err)
	}
	if v, _ := userVersion(db); v != latestVersion()+3 {
		t.Errorf("user_version rewritten to %d", v)
	}
	if !strings.Contains(warn.String(), "newer than this binary") {
		t.Errorf("warning = %q", warn.String())
	}
}

// A DB whose compat floor is above this binary's latest is refused with a
// clear, typed error that tells the user to upgrade.
func TestIncompatibleNewerDBRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flow.db")
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	setVersionAndFloor(t, path, latestVersion()+2, latestVersion()+2)

	_, err = OpenDB(path)
	if !errors.Is(err, ErrSchemaTooNew) {
		t.Fatalf("err = %v, want ErrSchemaTooNew", err)
	}
	if !strings.Contains(err.Error(), "flow upgrade") {
		t.Errorf("error should tell the user to run flow upgrade: %v", err)
	}
}

// A Breaking migration raises the recorded compat floor; non-breaking ones
// leave it alone.
func TestBreakingMigrationRaisesFloor(t *testing.T) {
	floorOf := func(path string) int {
		var f int
		if err := rawOpen(t, path).QueryRow(`SELECT min_binary_schema FROM schema_meta`).Scan(&f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	path := filepath.Join(t.TempDir(), "flow.db")
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	if f := floorOf(path); f != 0 {
		t.Errorf("baseline floor = %d, want 0", f)
	}
	noop := func(querier) error { return nil }
	withMigrations(t,
		Migration{Version: latestVersion() + 1, Name: "additive", Up: noop},
		Migration{Version: latestVersion() + 2, Name: "breaking", Breaking: true, Up: noop},
	)
	db, err = OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	if f := floorOf(path); f != latestVersion() {
		t.Errorf("floor = %d, want %d", f, latestVersion())
	}
}

// Bus rows from the 'self' era are rewritten to 'user', and human mail
// that predates seen_at is stamped seen once, when the column lands.
func TestBaselineBusSelfRewriteAndSeenStamp(t *testing.T) {
	path := loadFixture(t, filepath.Join("testdata", "schemas", "drift-bus-self.sql"))
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var self int
	_ = db.QueryRow(`SELECT (SELECT COUNT(*) FROM bus_messages WHERE to_assignee='self' OR from_assignee='self')
		+ (SELECT COUNT(*) FROM bus_watches WHERE watcher='self' OR watcher LIKE 'self/%')`).Scan(&self)
	if self != 0 {
		t.Errorf("%d 'self' rows left", self)
	}
	w, _ := queryStrings(db, `SELECT watcher || '>' || watched FROM bus_watches ORDER BY 1`)
	if got := strings.Join(w, ","); got != "user/t1>alpha,user/t1>t2,user>beta" {
		t.Errorf("watchers = %s", got)
	}
	var human, unseen int
	_ = db.QueryRow(`SELECT COUNT(*), COUNT(*) - COUNT(seen_at) FROM bus_messages
		WHERE to_task_slug IS NULL AND to_assignee='user'`).Scan(&human, &unseen)
	if human != 2 || unseen != 0 {
		t.Errorf("human rows = %d, unseen = %d; want 2 rows, all stamped seen", human, unseen)
	}
}

// TestSeenAtMigrationStampsOnlyLegacyRows (ported from #192, adapted to the
// migrator): eight concurrent first opens of a DB without bus_messages.seen_at,
// each inserting a human ask the moment OpenDB returns. Only the legacy row
// may be stamped seen; a fresh ask must stay unread. The migrator gives this
// structurally — the column add and the stamp share the baseline's one
// BEGIN IMMEDIATE transaction, and losers re-read user_version under the lock,
// so no opener returns before the stamp commits and none re-runs it. The
// same lock is why #192's duplicate-column tolerance has no gap to cover
// here: every column probe runs under the write lock, so no ALTER can lose a
// race, and the opens must all succeed with the migration committed once.
func TestSeenAtMigrationStampsOnlyLegacyRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flow.db")
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	legacy := &BusMessage{ID: "legacy01", CreatedAt: NowISO(), Kind: "message",
		FromAssignee: BusUser, FromTaskSlug: "t", ToAssignee: BusUser, Body: "old ask"}
	if err := insertBusMessage(db, legacy); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ALTER TABLE bus_messages DROP COLUMN seen_at`); err != nil {
		t.Fatal(err)
	}
	resetSchemaVersion(t, db) // a pre-seen_at DB is pre-versioning
	db.Close()

	var runs atomic.Int32
	afterMigrate = func(int, int) { runs.Add(1) }
	defer func() { afterMigrate = nil }()

	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	wg.Add(n)
	for i := range n {
		go func() {
			defer wg.Done()
			d, err := OpenDB(path)
			if err != nil {
				errs[i] = err
				return
			}
			defer d.Close()
			errs[i] = insertBusMessage(d, &BusMessage{ID: fmt.Sprintf("new%05d", i), CreatedAt: NowISO(),
				Kind: "message", FromAssignee: BusUser, FromTaskSlug: "t", ToAssignee: BusUser, Body: "new ask"})
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("goroutine %d: %v", i, err)
		}
	}
	if got := runs.Load(); got != 1 {
		t.Errorf("migration committed %d times, want 1", got)
	}

	db, err = OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var legacySeen sql.NullString
	if err := db.QueryRow(`SELECT seen_at FROM bus_messages WHERE id='legacy01'`).Scan(&legacySeen); err != nil {
		t.Fatal(err)
	}
	if !legacySeen.Valid {
		t.Error("legacy human row was not stamped seen")
	}
	var total, hidden int
	if err := db.QueryRow(`SELECT count(*), count(seen_at) FROM bus_messages WHERE id<>'legacy01'`).Scan(&total, &hidden); err != nil {
		t.Fatal(err)
	}
	if total != n {
		t.Errorf("new asks = %d, want %d", total, n)
	}
	if hidden != 0 {
		t.Errorf("%d asks inserted after OpenDB returned were stamped seen by the backfill", hidden)
	}
}

// A DB from the pre-versioning #175 build already has model/effort (added by
// its per-open probes) at user_version 0: v1 then v2 run over it, the values
// survive, and it ends at the latest version.
func TestModelEffortColumnsFromPreVersioningBuild(t *testing.T) {
	path := loadFixture(t, filepath.Join("testdata", "schemas", "drift-model-effort-175.sql"))
	var ran [][2]int
	afterMigrate = func(from, to int) { ran = append(ran, [2]int{from, to}) }
	defer func() { afterMigrate = nil }()
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if len(ran) != 1 || ran[0] != [2]int{0, latestVersion()} {
		t.Errorf("migrations ran %v, want one pass 0→%d", ran, latestVersion())
	}
	tk, err := GetTask(db, "t1")
	if err != nil || tk.Model.String != "haiku" || tk.Effort.String != "low" {
		t.Errorf("task model/effort = %+v %+v (%v)", tk.Model, tk.Effort, err)
	}
	ow, err := GetOwner(db, "keeper")
	if err != nil || ow.Model.String != "opus" || ow.Effort.String != "high" {
		t.Errorf("owner model/effort = %+v %+v (%v)", ow.Model, ow.Effort, err)
	}
}

// fkDB is a fresh, fully migrated DB holding two tasks; ghost-a already
// violates its project FK (as a real DB can before migrating).
func fkDB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "flow.db")
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	insertProject(t, db, "real", "Real", "/tmp/real", "high")
	insertTask(t, db, "a", "A", "backlog", "medium", "/tmp/a", "real")
	insertTask(t, db, "b", "B", "backlog", "medium", "/tmp/b", "real")
	db.Close()
	raw := rawOpen(t, path) // foreign_keys off by default
	if _, err := raw.Exec(`UPDATE tasks SET project_slug = 'ghost-a' WHERE slug = 'a'`); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	return path
}

// The FK check compares violation sets, not counts: a migration that fixes
// one pre-existing violation and introduces a different one fails.
func TestMigrationSwappingFKViolationFails(t *testing.T) {
	path := fkDB(t)
	withMigrations(t, Migration{
		Version: latestVersion() + 1, Name: "swaps-violation",
		Up: func(q querier) error {
			if _, err := q.Exec(`UPDATE tasks SET project_slug = 'real' WHERE slug = 'a'`); err != nil {
				return err
			}
			_, err := q.Exec(`UPDATE tasks SET project_slug = 'ghost-b' WHERE slug = 'b'`)
			return err
		},
	})
	_, err := OpenDB(path)
	if err == nil || !strings.Contains(err.Error(), "1 new violation") {
		t.Fatalf("OpenDB err = %v, want 1 new FK violation", err)
	}
	raw := rawOpen(t, path)
	var b string
	_ = raw.QueryRow(`SELECT project_slug FROM tasks WHERE slug = 'b'`).Scan(&b)
	if b != "real" {
		t.Errorf("task b project_slug = %q after rolled-back migration, want real", b)
	}
}

// A violation that predates the migration does not block it.
func TestMigrationKeepsPreexistingFKViolation(t *testing.T) {
	path := fkDB(t)
	withMigrations(t, Migration{
		Version: latestVersion() + 1, Name: "noop",
		Up: func(q querier) error { return nil },
	})
	db, err := OpenDB(path)
	if err != nil {
		t.Fatalf("OpenDB with a pre-existing FK violation: %v", err)
	}
	db.Close()
}

// A failed backup (here: an unwritable backups/ dir) warns and the
// migration still runs, rather than leaving flow.db unopenable.
func TestBackupFailureDoesNotBlockMigration(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	fs := fixtureFiles(t)
	path := loadFixture(t, fs[0])
	bdir := filepath.Join(filepath.Dir(path), "backups")
	if err := os.Mkdir(bdir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(bdir, 0o755) })

	warn := captureWarnings(t)
	db, err := OpenDB(path)
	if err != nil {
		t.Fatalf("OpenDB with unwritable backups/: %v", err)
	}
	defer db.Close()
	if v, _ := userVersion(db); v != latestVersion() {
		t.Errorf("user_version = %d, want %d", v, latestVersion())
	}
	w := warn.String()
	if !strings.Contains(w, "could not back up flow.db") || !strings.Contains(w, "(no backup)") {
		t.Errorf("warnings = %q, want backup-failure and no-backup notices", w)
	}
	if bks, _ := filepath.Glob(filepath.Join(bdir, "*")); len(bks) != 0 {
		t.Errorf("backups/ = %v, want empty", bks)
	}
}

// A pre-existing orphan behind a rowid gap survives the baseline's tasks
// rebuild (which renumbers rowids) without looking like a new violation:
// violations are keyed by the child row's primary key and the FK's
// columns, not by rowid / FK ordinal.
func TestPreexistingFKViolationBehindRowidGapSurvivesRebuild(t *testing.T) {
	path := loadFixture(t, filepath.Join("testdata", "schemas", "v0.1.0-alpha.6.sql"))
	raw := rawOpen(t, path)
	var ddl string
	if err := raw.QueryRow(`SELECT sql FROM sqlite_master WHERE name='tasks'`).Scan(&ddl); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ddl, "session_id IS NOT NULL") {
		t.Fatal("fixture already has the session invariant; the rebuild would not run")
	}
	if _, err := raw.Exec(`INSERT INTO tasks (rowid, slug, name, project_slug, work_dir, created_at, updated_at)
		VALUES (1000, 'orphan', 'Orphan', 'ghost', '/tmp/o', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	db, err := OpenDB(path)
	if err != nil {
		t.Fatalf("OpenDB with a pre-existing orphan behind a rowid gap: %v", err)
	}
	defer db.Close()
	if v, _ := userVersion(db); v != latestVersion() {
		t.Errorf("user_version = %d, want %d", v, latestVersion())
	}
	var rowid int64
	if err := db.QueryRow(`SELECT rowid FROM tasks WHERE slug='orphan'`).Scan(&rowid); err != nil {
		t.Fatal(err)
	}
	if rowid == 1000 {
		t.Fatal("rebuild kept the rowid; the gap case is not exercised")
	}
}

// A migration that repoints an existing orphan at a different missing
// parent introduces a new violation even though the child row is the same.
func TestMigrationRepointingOrphanFails(t *testing.T) {
	path := fkDB(t)
	withMigrations(t, Migration{
		Version: latestVersion() + 1, Name: "repoints-orphan",
		Up: func(q querier) error {
			_, err := q.Exec(`UPDATE tasks SET project_slug = 'ghost-z' WHERE slug = 'a'`)
			return err
		},
	})
	if _, err := OpenDB(path); err == nil || !strings.Contains(err.Error(), "1 new violation") {
		t.Fatalf("OpenDB err = %v, want 1 new FK violation", err)
	}
}

// Concurrent first opens take exactly one backup, of the pre-migration
// DB: the backup decision and the retention prune run under the
// migration's write lock, so a late opener never snapshots the
// already-migrated DB and prunes the real pre-migration copy.
func TestConcurrentFirstOpensTakeOnePreMigrationBackup(t *testing.T) {
	fs := fixtureFiles(t)
	path := loadFixture(t, fs[0])
	bdir := filepath.Join(filepath.Dir(path), "backups")
	if err := os.MkdirAll(bdir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Two older backups already on disk (a previous upgrade's).
	old := time.Now().Add(-time.Hour)
	for i := range 2 {
		p := filepath.Join(bdir, fmt.Sprintf("flow.db.bak-v0-old-%d", i))
		if err := os.WriteFile(p, []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, old, old)
	}
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			db, err := OpenDB(path)
			if err == nil {
				db.Close()
			}
			errs[i] = err
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
	}
	fresh, _ := filepath.Glob(filepath.Join(bdir, "flow.db.bak-v0-2*"))
	if len(fresh) != 1 {
		t.Fatalf("fresh backups = %v, want exactly one", fresh)
	}
	bk := rawOpen(t, fresh[0])
	if v, _ := userVersion(bk); v != 0 {
		t.Errorf("backup user_version = %d, want 0 (pre-migration)", v)
	}
	all, _ := filepath.Glob(filepath.Join(bdir, "flow.db.bak-*"))
	if len(all) != 3 {
		t.Errorf("backups = %v, want the 2 old + 1 fresh", all)
	}
}

// failBackups makes every pre-migration backup fail (works as root too,
// unlike a read-only backups/ dir).
func failBackups(t *testing.T) {
	t.Helper()
	saved := backupDBFn
	backupDBFn = func(*sql.DB, string, int) (string, error) { return "", errors.New("disk full") }
	t.Cleanup(func() { backupDBFn = saved })
}

func deferNotices(t *testing.T) {
	t.Helper()
	saved, savedW := DeferNotices, Warnings
	DeferNotices, Warnings = true, io.Discard
	t.Cleanup(func() { DeferNotices, Warnings = saved, savedW })
}

// Hook-mode opens (DeferNotices) save a failed backup to the notice file;
// TakeMigrationNotice returns it once.
func TestDeferredNoticeRecordsFailedBackup(t *testing.T) {
	deferNotices(t)
	failBackups(t)
	path := loadFixture(t, fixtureFiles(t)[0])
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	got, err := TakeMigrationNotice(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "could not back up flow.db") || !strings.Contains(got, "disk full") {
		t.Errorf("notice = %q, want the backup failure", got)
	}
	if again, _ := TakeMigrationNotice(path); again != "" {
		t.Errorf("second take = %q, want empty", again)
	}
}

// Demoted tasks are saved too, with their slugs.
func TestDeferredNoticeRecordsDemotedTasks(t *testing.T) {
	deferNotices(t)
	path := loadFixture(t, filepath.Join("testdata", "schemas", "v0.1.0-alpha.6.sql"))
	raw := rawOpen(t, path)
	if _, err := raw.Exec(`UPDATE tasks SET status='in-progress' WHERE slug='t1'`); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	got, _ := TakeMigrationNotice(path)
	if !strings.Contains(got, "demoting 1 task") || !strings.Contains(got, "t1 (was in-progress)") {
		t.Errorf("notice = %q, want the t1 demotion", got)
	}
}

// A clean hook-mode upgrade leaves no notice; an interactive open (not
// deferred) prints instead of saving.
func TestNoNoticeWithoutSomethingToSay(t *testing.T) {
	deferNotices(t)
	path := loadFixture(t, fixtureFiles(t)[0])
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	if got, _ := TakeMigrationNotice(path); got != "" {
		t.Errorf("clean upgrade left notice %q", got)
	}

	DeferNotices = false
	warn := captureWarnings(t)
	failBackups(t)
	path2 := loadFixture(t, fixtureFiles(t)[0])
	db, err = OpenDB(path2)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	if !strings.Contains(warn.String(), "could not back up") {
		t.Errorf("interactive warnings = %q, want the backup failure printed", warn.String())
	}
	if got, _ := TakeMigrationNotice(path2); got != "" {
		t.Errorf("interactive open saved notice %q", got)
	}
}

// v0.1.0 regression: a DB holding a schema_meta flow did not create (the
// baseline's CREATE IF NOT EXISTS kept it) failed every open with
// "record compat floor: ... table schema_meta has no column named id".
// Every foreign shape, from a pre-versioning DB and from one v0.1.0 already
// migrated, must open, keep the foreign rows aside and record the floor.
func TestForeignSchemaMetaShapes(t *testing.T) {
	shapes := []struct {
		name, ddl string
		rows      int    // rows the foreign object holds
		aside     string // where they must survive ("" = a view, dropped)
	}{
		{"key-value", `CREATE TABLE schema_meta (key TEXT PRIMARY KEY, value TEXT);
			INSERT INTO schema_meta VALUES ('version', '7'), ('owner', 'x');`, 2, "schema_meta_preflow"},
		{"floor-without-id", `CREATE TABLE schema_meta (min_binary_schema INTEGER NOT NULL);
			INSERT INTO schema_meta VALUES (0);`, 1, "schema_meta_preflow"},
		{"id-not-primary-key", `CREATE TABLE schema_meta (id INTEGER, min_binary_schema INTEGER);
			INSERT INTO schema_meta VALUES (1, 0);`, 1, "schema_meta_preflow"},
		{"extra-required-column", `CREATE TABLE schema_meta (id INTEGER PRIMARY KEY, min_binary_schema INTEGER, note TEXT NOT NULL);`, 0, "schema_meta_preflow"},
		{"empty-columns-only", `CREATE TABLE schema_meta (x);`, 0, "schema_meta_preflow"},
		{"name-taken", `CREATE TABLE schema_meta_preflow (y); CREATE TABLE schema_meta (k TEXT);
			INSERT INTO schema_meta VALUES ('a');`, 1, "schema_meta_preflow_2"},
		{"view", `CREATE VIEW schema_meta AS SELECT 1 AS key;`, 0, ""},
	}
	starts := map[string]func(t *testing.T) string{
		// A pre-versioning DB (user_version 0), as v0.1.0 users upgrade from.
		"pre-versioning": func(t *testing.T) string {
			path := loadFixture(t, filepath.Join("testdata", "schemas", "v0.1.0-alpha.41.sql"))
			if _, err := rawOpen(t, path).Exec(`DROP TABLE IF EXISTS schema_meta`); err != nil {
				t.Fatal(err)
			}
			return path
		},
		// A DB some binary at v3 (v0.1.0) left with a foreign schema_meta.
		"v3": func(t *testing.T) string {
			path := filepath.Join(t.TempDir(), "flow.db")
			db, err := OpenDB(path)
			if err != nil {
				t.Fatal(err)
			}
			db.Close()
			raw := rawOpen(t, path)
			if _, err := raw.Exec(`DROP TABLE schema_meta; PRAGMA user_version = 3`); err != nil {
				t.Fatal(err)
			}
			return path
		},
	}
	want := freshShape(t)
	for startName, start := range starts {
		for _, sh := range shapes {
			t.Run(startName+"/"+sh.name, func(t *testing.T) {
				captureWarnings(t)
				path := start(t)
				raw := rawOpen(t, path)
				if _, err := raw.Exec(sh.ddl); err != nil {
					t.Fatal(err)
				}
				raw.Close()

				db, err := OpenDB(path)
				if err != nil {
					t.Fatalf("OpenDB: %v", err)
				}
				defer db.Close()
				if v, _ := userVersion(db); v != latestVersion() {
					t.Errorf("user_version = %d, want %d", v, latestVersion())
				}
				var floor int
				if err := db.QueryRow(`SELECT min_binary_schema FROM schema_meta WHERE id = 1`).Scan(&floor); err != nil {
					t.Errorf("compat floor: %v", err)
				}
				if sh.aside != "" {
					var n int
					if err := db.QueryRow(fmt.Sprintf(`SELECT count(*) FROM %q`, sh.aside)).Scan(&n); err != nil || n != sh.rows {
						t.Errorf("%s: %d rows (%v), want %d", sh.aside, n, err, sh.rows)
					}
				}
				db.Close()
				n := 0
				afterMigrate = func(int, int) { n++ }
				defer func() { afterMigrate = nil }()
				db2, err := OpenDB(path)
				if err != nil {
					t.Fatalf("second OpenDB: %v", err)
				}
				defer db2.Close()
				if n != 0 {
					t.Errorf("second open migrated again")
				}
				// Apart from the kept-aside tables, the schema is the fresh one.
				if _, err := db2.Exec(`DROP TABLE IF EXISTS schema_meta_preflow; DROP TABLE IF EXISTS schema_meta_preflow_2`); err != nil {
					t.Fatal(err)
				}
				if got := schemaShape(t, db2, legacyColumns); got != want {
					t.Errorf("schema != fresh schema:\n%s", diffLines(want, got))
				}
			})
		}
	}
}
