package flowdb

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
)

func openTempDB(t *testing.T) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "flow.db")
	db, err := OpenDB(path)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func insertProject(t *testing.T, db *sql.DB, slug, name, wd, priority string) {
	t.Helper()
	now := NowISO()
	_, err := db.Exec(`INSERT INTO projects (slug, name, status, priority, work_dir, created_at, updated_at) VALUES (?, ?, 'active', ?, ?, ?, ?)`,
		slug, name, priority, wd, now, now)
	if err != nil {
		t.Fatalf("insert project: %v", err)
	}
}

func insertTask(t *testing.T, db *sql.DB, slug, name, status, priority, wd string, project any) {
	t.Helper()
	now := NowISO()
	_, err := db.Exec(`INSERT INTO tasks (slug, name, project_slug, status, priority, work_dir, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		slug, name, project, status, priority, wd, now, now)
	if err != nil {
		t.Fatalf("insert task: %v", err)
	}
}

func TestOpenDBCreatesSchema(t *testing.T) {
	db := openTempDB(t)
	for _, tbl := range []string{"projects", "tasks", "workdirs"} {
		var name string
		err := db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name=?", tbl).Scan(&name)
		if err != nil {
			t.Errorf("table %s missing: %v", tbl, err)
		}
	}
}

func TestOpenDBIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flow.db")
	db1, err := OpenDB(path)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	db1.Close()
	db2, err := OpenDB(path)
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	db2.Close()
}

// TestOpenDBConcurrentDoesNotBusy pins that two parallel OpenDB calls
// on the same path don't race during schema setup. Without busy_timeout
// applied at open time, the loser hits SQLITE_BUSY on `pragma
// table_info(tasks)` during runMigrations on slow runners — observed
// as a flaky CI failure on the app-level concurrent-do test.
func TestOpenDBConcurrentDoesNotBusy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flow.db")
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	wg.Add(n)
	for i := range n {
		go func() {
			defer wg.Done()
			db, err := OpenDB(path)
			if err != nil {
				errs[i] = err
				return
			}
			db.Close()
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("goroutine %d: %v", i, err)
		}
	}
}

func TestProjectCRUD(t *testing.T) {
	db := openTempDB(t)
	insertProject(t, db, "alpha", "Alpha Project", "/tmp/alpha", "high")
	got, err := GetProject(db, "alpha")
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	if got.Slug != "alpha" || got.Name != "Alpha Project" || got.Priority != "high" || got.WorkDir != "/tmp/alpha" {
		t.Errorf("unexpected project: %+v", got)
	}
	if _, err := GetProject(db, "nope"); err != sql.ErrNoRows {
		t.Errorf("expected ErrNoRows, got %v", err)
	}
}

func TestListProjectsFilters(t *testing.T) {
	db := openTempDB(t)
	insertProject(t, db, "alpha", "Alpha", "/tmp/alpha", "high")
	insertProject(t, db, "beta", "Beta", "/tmp/beta", "medium")
	if _, err := db.Exec(`UPDATE projects SET status='done' WHERE slug='beta'`); err != nil {
		t.Fatalf("update: %v", err)
	}
	if _, err := db.Exec(`UPDATE projects SET archived_at=? WHERE slug='alpha'`, NowISO()); err != nil {
		t.Fatalf("archive: %v", err)
	}
	got, err := ListProjects(db, ProjectFilter{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got) != 1 || got[0].Slug != "beta" {
		t.Errorf("default filter: got %v", got)
	}
	got, err = ListProjects(db, ProjectFilter{IncludeArchived: true})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got) != 2 {
		t.Errorf("include archived: got %d", len(got))
	}
}

func TestTaskCRUD(t *testing.T) {
	db := openTempDB(t)
	insertProject(t, db, "proj", "Proj", "/tmp/proj", "medium")
	insertTask(t, db, "work", "Some Work", "backlog", "medium", "/tmp/proj", "proj")
	got, err := GetTask(db, "work")
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got.Slug != "work" || !got.ProjectSlug.Valid || got.ProjectSlug.String != "proj" {
		t.Errorf("unexpected task: %+v", got)
	}
	// Backlog floating task (no project, no session_id — both NULL is
	// allowed for backlog under the session-id invariant).
	insertTask(t, db, "float", "Floating", "backlog", "high", "/tmp/float", nil)
	floating, err := GetTask(db, "float")
	if err != nil {
		t.Fatalf("GetTask floating: %v", err)
	}
	if floating.ProjectSlug.Valid {
		t.Errorf("expected null project_slug")
	}
}

func TestWorkdirUpsert(t *testing.T) {
	db := openTempDB(t)
	if err := UpsertWorkdir(db, "/tmp/repo", "repo", "", "git@github.com:foo/bar.git"); err != nil {
		t.Fatalf("upsert 1: %v", err)
	}
	got, err := GetWorkdir(db, "/tmp/repo")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !got.Name.Valid || got.Name.String != "repo" {
		t.Errorf("name: got %+v", got.Name)
	}
}

func TestNowISO(t *testing.T) {
	s := NowISO()
	if len(s) < 19 {
		t.Errorf("NowISO too short: %q", s)
	}
}

func TestMigrationAddsDueDateAndStatusChangedAt(t *testing.T) {
	db := openTempDB(t)
	for _, col := range []string{"due_date", "status_changed_at"} {
		has, err := columnExists(db, "tasks", col)
		if err != nil {
			t.Fatalf("columnExists(%s): %v", col, err)
		}
		if !has {
			t.Errorf("column %s should exist after migration", col)
		}
	}
}

func TestMigrationAddsAssignee(t *testing.T) {
	db := openTempDB(t)
	has, err := columnExists(db, "tasks", "assignee")
	if err != nil {
		t.Fatalf("columnExists(assignee): %v", err)
	}
	if !has {
		t.Error("tasks.assignee column should exist after migration")
	}
	// Default for new rows must be NULL ("self") — not an empty string.
	now := NowISO()
	wd := t.TempDir()
	if _, err := db.Exec(
		`INSERT INTO tasks (slug, name, status, priority, work_dir, created_at, updated_at) VALUES (?, ?, 'backlog', 'medium', ?, ?, ?)`,
		"a1", "Assignee default", wd, now, now,
	); err != nil {
		t.Fatal(err)
	}
	var assignee sql.NullString
	if err := db.QueryRow(`SELECT assignee FROM tasks WHERE slug='a1'`).Scan(&assignee); err != nil {
		t.Fatal(err)
	}
	if assignee.Valid {
		t.Errorf("default assignee should be NULL; got %q", assignee.String)
	}
}

// TestMigrationAddsAutoRunColumns verifies the autonomous-run bookkeeping
// columns land on the tasks table and round-trip through ScanTask.
func TestMigrationAddsAutoRunColumns(t *testing.T) {
	db := openTempDB(t)
	for _, col := range []string{
		"auto_run_status", "auto_run_pid", "auto_run_started",
		"auto_run_finished", "auto_run_log",
	} {
		has, err := columnExists(db, "tasks", col)
		if err != nil {
			t.Fatalf("columnExists(%s): %v", col, err)
		}
		if !has {
			t.Errorf("column %s should exist after migration", col)
		}
	}

	// Round-trip: write the auto-run fields, scan them back via GetTask.
	now := NowISO()
	wd := t.TempDir()
	if _, err := db.Exec(
		`INSERT INTO tasks (slug, name, status, priority, work_dir, session_id, created_at, updated_at,
		 auto_run_status, auto_run_pid, auto_run_started, auto_run_log)
		 VALUES (?, ?, 'in-progress', 'medium', ?, 'sess-1', ?, ?, 'running', 4242, ?, '/tmp/run.log')`,
		"auto1", "Auto run", wd, now, now, now,
	); err != nil {
		t.Fatal(err)
	}
	got, err := GetTask(db, "auto1")
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got.AutoRunStatus.String != "running" {
		t.Errorf("AutoRunStatus = %q, want running", got.AutoRunStatus.String)
	}
	if !got.AutoRunPID.Valid || got.AutoRunPID.Int64 != 4242 {
		t.Errorf("AutoRunPID = %+v, want 4242", got.AutoRunPID)
	}
	if got.AutoRunLog.String != "/tmp/run.log" {
		t.Errorf("AutoRunLog = %q, want /tmp/run.log", got.AutoRunLog.String)
	}
	if got.AutoRunFinished.Valid {
		t.Errorf("AutoRunFinished should be NULL while running; got %q", got.AutoRunFinished.String)
	}
}

// TestOpenDBOnPreMigrationDB simulates an existing user upgrading from a
// pre-feat/playbooks flow.db: tasks table exists but lacks the kind and
// playbook_slug columns. OpenDB must apply migrations cleanly without
// CREATE INDEX failing on the missing columns.
//
// Regression test: see commit fixing "no such column: kind" — schemaDDL
// used to include `CREATE INDEX ... ON tasks(kind)` which fails before
// runMigrations gets a chance to ALTER TABLE.
func TestOpenDBOnPreMigrationDB(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "flow.db")

	// Create a "pre-migration" DB by hand: just the original tasks schema,
	// no kind/playbook_slug columns, no playbooks table.
	pre, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pre.Exec(`
		CREATE TABLE projects (
			slug TEXT PRIMARY KEY, name TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'active', priority TEXT NOT NULL DEFAULT 'medium',
			work_dir TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
			archived_at TEXT
		);
		CREATE TABLE tasks (
			slug TEXT PRIMARY KEY, name TEXT NOT NULL,
			project_slug TEXT, status TEXT NOT NULL DEFAULT 'backlog',
			priority TEXT NOT NULL DEFAULT 'medium', work_dir TEXT NOT NULL,
			waiting_on TEXT, session_id TEXT, session_started TEXT,
			session_last_resumed TEXT, created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL, archived_at TEXT
		);
		CREATE TABLE workdirs (
			path TEXT PRIMARY KEY, name TEXT, git_remote TEXT,
			last_used_at TEXT, created_at TEXT NOT NULL
		);
		INSERT INTO tasks (slug, name, status, priority, work_dir, created_at, updated_at)
			VALUES ('legacy', 'Legacy task', 'in-progress', 'high', '/tmp', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
	`); err != nil {
		pre.Close()
		t.Fatalf("seed pre-migration DB: %v", err)
	}
	pre.Close()

	// Now reopen via OpenDB — must not error.
	db, err := OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB on pre-migration DB: %v", err)
	}
	defer db.Close()

	// Verify the legacy row is still readable and has kind='regular' default.
	var kind string
	if err := db.QueryRow(`SELECT kind FROM tasks WHERE slug='legacy'`).Scan(&kind); err != nil {
		t.Fatalf("read legacy row after migration: %v", err)
	}
	if kind != "regular" {
		t.Errorf("legacy row kind: got %q, want regular", kind)
	}

	// Verify the new playbooks table is queryable.
	if _, err := db.Exec(`SELECT slug FROM playbooks LIMIT 1`); err != nil {
		t.Errorf("playbooks table not created: %v", err)
	}

	// Verify the new indexes exist.
	for _, idx := range []string{"idx_tasks_kind", "idx_tasks_playbook_slug", "idx_playbooks_project"} {
		var name string
		err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&name)
		if err != nil {
			t.Errorf("index %s not created: %v", idx, err)
		}
	}
}

func TestPlaybooksTableExists(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "flow.db")
	db, err := OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name='playbooks'`)
	if err != nil {
		t.Fatal(err)
	}
	if !rows.Next() {
		rows.Close()
		t.Fatal("playbooks table missing")
	}
	rows.Close()

	now := NowISO()
	wd := t.TempDir()
	if _, err := db.Exec(
		`INSERT INTO playbooks (slug, name, work_dir, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		"p1", "Playbook 1", wd, now, now,
	); err != nil {
		t.Fatalf("insert playbook: %v", err)
	}
	var slug, name, gotWD string
	err = db.QueryRow(`SELECT slug, name, work_dir FROM playbooks WHERE slug='p1'`).Scan(&slug, &name, &gotWD)
	if err != nil {
		t.Fatal(err)
	}
	if name != "Playbook 1" || gotWD != wd {
		t.Errorf("unexpected: slug=%q name=%q wd=%q", slug, name, gotWD)
	}
}

func TestMigrationAddsTasksKindAndPlaybookSlug(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "flow.db")
	db, err := OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close()

	hasKind, err := columnExists(db, "tasks", "kind")
	if err != nil {
		t.Fatal(err)
	}
	if !hasKind {
		t.Error("tasks.kind column missing")
	}
	hasPB, err := columnExists(db, "tasks", "playbook_slug")
	if err != nil {
		t.Fatal(err)
	}
	if !hasPB {
		t.Error("tasks.playbook_slug column missing")
	}

	// Default kind should be 'regular' for new rows.
	now := NowISO()
	wd := t.TempDir()
	if _, err := db.Exec(
		`INSERT INTO tasks (slug, name, status, priority, work_dir, created_at, updated_at) VALUES (?, ?, 'backlog', 'medium', ?, ?, ?)`,
		"t1", "Task 1", wd, now, now,
	); err != nil {
		t.Fatal(err)
	}
	var kind string
	if err := db.QueryRow(`SELECT kind FROM tasks WHERE slug='t1'`).Scan(&kind); err != nil {
		t.Fatal(err)
	}
	if kind != "regular" {
		t.Errorf("default kind: got %q, want regular", kind)
	}
}

func TestPlaybookCRUD(t *testing.T) {
	dir := t.TempDir()
	db, err := OpenDB(filepath.Join(dir, "flow.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	wd := t.TempDir()
	if err := UpsertPlaybook(db, &Playbook{
		Slug:    "triage-cs",
		Name:    "Triage CS inbox",
		WorkDir: wd,
	}); err != nil {
		t.Fatalf("UpsertPlaybook: %v", err)
	}

	pb, err := GetPlaybook(db, "triage-cs")
	if err != nil {
		t.Fatalf("GetPlaybook: %v", err)
	}
	if pb.Name != "Triage CS inbox" || pb.WorkDir != wd {
		t.Errorf("got %+v", pb)
	}

	pbs, err := ListPlaybooks(db, PlaybookFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(pbs) != 1 {
		t.Errorf("ListPlaybooks: got %d, want 1", len(pbs))
	}
}

func TestTaskWithKindAndPlaybookSlug(t *testing.T) {
	dir := t.TempDir()
	db, err := OpenDB(filepath.Join(dir, "flow.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	wd := t.TempDir()
	now := NowISO()
	if err := UpsertPlaybook(db, &Playbook{Slug: "p1", Name: "P1", WorkDir: wd}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO tasks (slug, name, status, kind, playbook_slug, priority, work_dir, created_at, updated_at)
		 VALUES (?, ?, 'backlog', 'playbook_run', ?, 'medium', ?, ?, ?)`,
		"p1--2026-04-30-10-30", "p1 run", "p1", wd, now, now,
	); err != nil {
		t.Fatal(err)
	}

	task, err := GetTask(db, "p1--2026-04-30-10-30")
	if err != nil {
		t.Fatal(err)
	}
	if task.Kind != "playbook_run" {
		t.Errorf("Kind: got %q", task.Kind)
	}
	if !task.PlaybookSlug.Valid || task.PlaybookSlug.String != "p1" {
		t.Errorf("PlaybookSlug: got %+v", task.PlaybookSlug)
	}
}

func TestMigrationIdempotent(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "flow.db")
	db, err := OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = OpenDB(dbPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	db.Close()
}

// TestMigrationHarnessSurvivesSessionInvariantRebuild pins the fix for
// a bug where DBs upgrading from a pre-session-invariant version (e.g.
// v0.1.0-alpha.4) lost the freshly-added tasks.harness column. The
// rebuild in migrateTasksSessionInvariant used to omit harness from
// tasks_new's DDL, silently dropping the column. Symptom: every
// subsequent SELECT using TaskCols errored with "no such column:
// harness".
//
// Setup: seed a tasks table that lacks the session-invariant CHECK
// (the rebuild's idempotency guard short-circuits when present) AND
// lacks the harness column, simulating an upgrade from before both
// migrations existed. Then OpenDB and verify harness is present.
func TestMigrationHarnessSurvivesSessionInvariantRebuild(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "flow.db")

	pre, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pre.Exec(`
		CREATE TABLE projects (
			slug TEXT PRIMARY KEY, name TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'active', priority TEXT NOT NULL DEFAULT 'medium',
			work_dir TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
			archived_at TEXT
		);
		CREATE TABLE tasks (
			slug TEXT PRIMARY KEY, name TEXT NOT NULL,
			project_slug TEXT, status TEXT NOT NULL DEFAULT 'backlog',
			priority TEXT NOT NULL DEFAULT 'medium', work_dir TEXT NOT NULL,
			waiting_on TEXT, session_id TEXT, session_started TEXT,
			session_last_resumed TEXT, created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL, archived_at TEXT
		);
		CREATE TABLE workdirs (
			path TEXT PRIMARY KEY, name TEXT, git_remote TEXT,
			last_used_at TEXT, created_at TEXT NOT NULL
		);
		INSERT INTO tasks (slug, name, status, priority, work_dir, created_at, updated_at)
			VALUES ('legacy', 'Legacy task', 'backlog', 'high', '/tmp', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
	`); err != nil {
		pre.Close()
		t.Fatalf("seed pre-migration DB: %v", err)
	}
	pre.Close()

	db, err := OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB on pre-migration DB: %v", err)
	}
	defer db.Close()

	has, err := columnExists(db, "tasks", "harness")
	if err != nil {
		t.Fatalf("columnExists(harness): %v", err)
	}
	if !has {
		t.Fatal("tasks.harness column missing after rebuild — the session-invariant rebuild dropped it")
	}

	// TaskCols-shaped SELECT must succeed (this is the surface that
	// errored before the fix).
	if _, err := db.Query("SELECT " + TaskCols + " FROM tasks"); err != nil {
		t.Errorf("SELECT TaskCols failed: %v", err)
	}

	// The legacy row should still be readable, with harness=NULL.
	var harness sql.NullString
	if err := db.QueryRow(`SELECT harness FROM tasks WHERE slug='legacy'`).Scan(&harness); err != nil {
		t.Fatalf("read legacy row: %v", err)
	}
	if harness.Valid {
		t.Errorf("legacy row harness should be NULL (back-compat for claude); got %q", harness.String)
	}
}

// TestMigrationDeduplicatesSessionIDs simulates Anshul's bug: a DB
// where two non-archived tasks share the same session_id (could
// happen via the now-removed `flow update task --session-id` flag,
// or a manual edit). The naive partial UNIQUE INDEX would fail to
// create. The migration should dedupe (winner = most recent
// updated_at) and then succeed at creating the index.
func TestMigrationDeduplicatesSessionIDs(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "flow.db")

	// Bootstrap a DB and seed two tasks sharing one session_id.
	// Bypass OpenDB's migration by directly writing to the table
	// after first open, then reopening to trigger migration.
	db, err := OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	// Drop the unique index that the migration just created so we
	// can simulate a pre-migration state with duplicates.
	if _, err := db.Exec(`DROP INDEX IF EXISTS idx_tasks_session_id`); err != nil {
		t.Fatal(err)
	}
	const sharedSID = "deadbeef-1111-4222-8333-444455556666"
	now := NowISO()
	old := "2026-01-01T00:00:00Z"
	// Two tasks with same session_id; the one with newer updated_at
	// should win.
	if _, err := db.Exec(
		`INSERT INTO tasks (slug, name, status, priority, work_dir, session_id, session_started, created_at, updated_at)
		 VALUES ('winner', 'W', 'in-progress', 'medium', '/tmp', ?, ?, ?, ?)`,
		sharedSID, old, old, now,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO tasks (slug, name, status, priority, work_dir, session_id, session_started, created_at, updated_at)
		 VALUES ('loser', 'L', 'done', 'medium', '/tmp', ?, ?, ?, ?)`,
		sharedSID, old, old, old,
	); err != nil {
		t.Fatal(err)
	}
	resetSchemaVersion(t, db) // the hand-rolled old shape is pre-versioning
	db.Close()

	// Reopen — the migration's dedupe step should fire.
	db, err = OpenDB(dbPath)
	if err != nil {
		t.Fatalf("reopen with duplicates failed: %v", err)
	}
	defer db.Close()

	// Winner keeps the session_id and stays in-progress.
	winner, err := GetTask(db, "winner")
	if err != nil {
		t.Fatal(err)
	}
	if !winner.SessionID.Valid || winner.SessionID.String != sharedSID {
		t.Errorf("winner session_id = %+v, want %s", winner.SessionID, sharedSID)
	}
	if winner.Status != "in-progress" {
		t.Errorf("winner status = %q, want in-progress", winner.Status)
	}

	// Loser gets demoted: NULL session_id, status='backlog'.
	loser, err := GetTask(db, "loser")
	if err != nil {
		t.Fatal(err)
	}
	if loser.SessionID.Valid {
		t.Errorf("loser session_id should be NULL, got %q", loser.SessionID.String)
	}
	if loser.Status != "backlog" {
		t.Errorf("loser status = %q, want backlog (demoted)", loser.Status)
	}

	// The unique index should now exist.
	var idxSQL sql.NullString
	if err := db.QueryRow(
		`SELECT sql FROM sqlite_master WHERE type='index' AND name='idx_tasks_session_id'`,
	).Scan(&idxSQL); err != nil {
		t.Fatalf("unique index missing after migration: %v", err)
	}
	if !idxSQL.Valid {
		t.Error("unique index DDL is NULL")
	}

	// Idempotent: opening again is a no-op.
	db.Close()
	db2, err := OpenDB(dbPath)
	if err != nil {
		t.Fatalf("second reopen failed: %v", err)
	}
	db2.Close()
}

// TestMigrationAddsProjectTerminalGroup — a DB whose projects table
// predates terminal_group gets the column on open, existing rows read
// back with a NULL group, and GetProject (which selects ProjectCols)
// works on the migrated row.
func TestMigrationAddsProjectTerminalGroup(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "flow.db")
	pre, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pre.Exec(`
		CREATE TABLE projects (
			slug TEXT PRIMARY KEY, name TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'active', priority TEXT NOT NULL DEFAULT 'medium',
			work_dir TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
			archived_at TEXT
		);
		INSERT INTO projects (slug, name, work_dir, created_at, updated_at)
			VALUES ('legacy', 'Legacy', '/tmp', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
	`); err != nil {
		pre.Close()
		t.Fatalf("seed: %v", err)
	}
	pre.Close()

	db, err := OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close()
	if has, err := columnExists(db, "projects", "terminal_group"); err != nil || !has {
		t.Fatalf("terminal_group exists=%v err=%v; want true", has, err)
	}
	p, err := GetProject(db, "legacy")
	if err != nil {
		t.Fatalf("GetProject on migrated row: %v", err)
	}
	if p.TerminalGroup.Valid {
		t.Errorf("legacy row group = %q; want NULL", p.TerminalGroup.String)
	}
	if _, err := db.Exec(`UPDATE projects SET terminal_group='tekion' WHERE slug='legacy'`); err != nil {
		t.Fatal(err)
	}
	if p, _ = GetProject(db, "legacy"); p.TerminalGroup.String != "tekion" {
		t.Errorf("round-trip group = %q; want tekion", p.TerminalGroup.String)
	}
	// Re-opening an already-migrated DB is a no-op.
	db.Close()
	if db2, err := OpenDB(dbPath); err != nil {
		t.Fatalf("reopen migrated DB: %v", err)
	} else {
		db2.Close()
	}
}

// A DB created before tasks.model/effort existed gets both columns on
// open, NULL for existing rows, and they round-trip through GetTask.
func TestMigrationAddsModelAndEffort(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flow.db")
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	now := NowISO()
	if _, err := db.Exec(`INSERT INTO tasks (slug, name, work_dir, created_at, updated_at) VALUES ('old', 'Old', '/w', ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	for _, col := range []string{"model", "effort"} {
		if _, err := db.Exec(`ALTER TABLE tasks DROP COLUMN ` + col); err != nil {
			t.Fatalf("drop %s: %v", col, err)
		}
	}
	setSchemaVersion(t, db, 1) // a v1 DB: reopening runs migration v2
	db.Close()

	db, err = OpenDB(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer db.Close()
	got, err := GetTask(db, "old")
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got.Model.Valid || got.Effort.Valid {
		t.Errorf("existing row should read NULL model/effort, got %+v %+v", got.Model, got.Effort)
	}
	if _, err := db.Exec(`UPDATE tasks SET model='haiku', effort='low' WHERE slug='old'`); err != nil {
		t.Fatal(err)
	}
	if got, _ = GetTask(db, "old"); got.Model.String != "haiku" || got.Effort.String != "low" {
		t.Errorf("round-trip model=%q effort=%q", got.Model.String, got.Effort.String)
	}
}

// A DB created before owners.model/effort existed gets both columns on
// open, NULL for existing rows; SetOwnerModel round-trips through GetOwner
// and leaves a column given as "" untouched.
func TestMigrationAddsOwnerModelAndEffort(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flow.db")
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := CreateOwner(db, &Owner{Slug: "old", Name: "Old", WorkDir: "/w", Every: "1h"}); err != nil {
		t.Fatal(err)
	}
	for _, col := range []string{"model", "effort"} {
		if _, err := db.Exec(`ALTER TABLE owners DROP COLUMN ` + col); err != nil {
			t.Fatalf("drop %s: %v", col, err)
		}
	}
	setSchemaVersion(t, db, 1) // a v1 DB: reopening runs migration v2
	db.Close()

	db, err = OpenDB(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer db.Close()
	got, err := GetOwner(db, "old")
	if err != nil {
		t.Fatalf("GetOwner: %v", err)
	}
	if got.Model.Valid || got.Effort.Valid {
		t.Errorf("existing row should read NULL model/effort, got %+v %+v", got.Model, got.Effort)
	}
	if err := SetOwnerModel(db, "old", "haiku", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ = GetOwner(db, "old"); got.Model.String != "haiku" || got.Effort.Valid {
		t.Errorf("round-trip model=%+v effort=%+v", got.Model, got.Effort)
	}
	// Only the given column is written: an effort-only call keeps model.
	if err := SetOwnerModel(db, "old", "", "high"); err != nil {
		t.Fatal(err)
	}
	if got, _ = GetOwner(db, "old"); got.Model.String != "haiku" || got.Effort.String != "high" {
		t.Errorf("effort-only write model=%+v effort=%+v", got.Model, got.Effort)
	}
	if err := SetOwnerModel(db, "missing", "haiku", ""); err == nil {
		t.Error("SetOwnerModel on a missing owner should fail")
	}
}

// setSchemaVersion stamps db as being at schema version v, so the next
// OpenDB runs only the migrations after v.
func setSchemaVersion(t *testing.T, db *sql.DB, v int) {
	t.Helper()
	if _, err := db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, v)); err != nil {
		t.Fatalf("set user_version: %v", err)
	}
}

// resetSchemaVersion marks db as a pre-versioning flow.db (user_version 0),
// the state every DB written by a release before versioned migrations is
// in. Tests that hand-roll an old shape on top of a fresh DB call it so
// the next OpenDB runs the baseline over that shape.
func resetSchemaVersion(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(`PRAGMA user_version = 0`); err != nil {
		t.Fatalf("reset user_version: %v", err)
	}
}

func TestMigrationAddsProgressColumns(t *testing.T) {
	db := openTempDB(t)
	for _, col := range []string{"progress", "progress_note"} {
		has, err := columnExists(db, "tasks", col)
		if err != nil {
			t.Fatalf("columnExists(%s): %v", col, err)
		}
		if !has {
			t.Errorf("column %s should exist after migration", col)
		}
	}

	// Simulate an existing v8 DB without progress columns and verify migration v9.
	dir := t.TempDir()
	path := filepath.Join(dir, "v8.db")
	v8, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	now := NowISO()
	wd := t.TempDir()
	if _, err := v8.Exec(
		`INSERT INTO tasks (slug, name, status, priority, work_dir, session_id, created_at, updated_at)
		 VALUES ('old-task', 'Old task', 'in-progress', 'medium', ?, 'sess-old', ?, ?)`,
		wd, now, now,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := v8.Exec(`ALTER TABLE tasks DROP COLUMN progress`); err != nil {
		t.Fatal(err)
	}
	if _, err := v8.Exec(`ALTER TABLE tasks DROP COLUMN progress_note`); err != nil {
		t.Fatal(err)
	}
	setSchemaVersion(t, v8, 8)
	v8.Close()

	reopened, err := OpenDB(path)
	if err != nil {
		t.Fatalf("reopen v8 DB: %v", err)
	}
	defer reopened.Close()

	gotOld, err := GetTask(reopened, "old-task")
	if err != nil {
		t.Fatalf("GetTask(old-task): %v", err)
	}
	if gotOld.Progress.Valid || gotOld.ProgressNote.Valid {
		t.Errorf("migrated task should have NULL progress/note, got %+v %+v", gotOld.Progress, gotOld.ProgressNote)
	}

	// 0% must be distinguishable from NULL.
	if _, err := reopened.Exec(
		`INSERT INTO tasks (slug, name, status, priority, work_dir, session_id, progress, progress_note, created_at, updated_at)
		 VALUES ('zero-task', 'Zero task', 'in-progress', 'medium', ?, 'sess-zero', 0, 'starting', ?, ?)`,
		wd, now, now,
	); err != nil {
		t.Fatal(err)
	}
	gotZero, err := GetTask(reopened, "zero-task")
	if err != nil {
		t.Fatalf("GetTask(zero-task): %v", err)
	}
	if !gotZero.Progress.Valid || gotZero.Progress.Int64 != 0 {
		t.Errorf("zero-task Progress = %+v, want Valid=true Int64=0", gotZero.Progress)
	}
	if !gotZero.ProgressNote.Valid || gotZero.ProgressNote.String != "starting" {
		t.Errorf("zero-task ProgressNote = %+v, want 'starting'", gotZero.ProgressNote)
	}
}
