package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"flow/internal/flowdb"
)

// Anshul's report (alpha.41): a task's work_dir could not move once it had
// a session, the refusal pointed at `flow done` (which never releases the
// session), a session started in the new folder could not take the task
// over with --here --force, projects had no --work-dir, and nothing could
// be deleted.

const (
	moveOldSID = "0a0a0a0a-1111-4222-8333-444444444444"
	moveNewSID = "0b0b0b0b-1111-4222-8333-444444444444"
)

// seedBoundTaskIn creates a task in dir bound to a claude session whose
// transcript really lives there.
func seedBoundTaskIn(t *testing.T, slug, dir, sid string) {
	t.Helper()
	if rc := cmdAdd([]string{"task", slug, "--work-dir", dir}); rc != 0 {
		t.Fatalf("seed task rc=%d", rc)
	}
	writeClaudeTranscript(t, dir, sid)
	bindClaudeSession(t, slug, sid)
}

func TestUpdateTaskWorkDirRefusalPointsAtFreshNotDone(t *testing.T) {
	setupFlowRoot(t)
	a, b := realTempDir(t), realTempDir(t)
	seedBoundTaskIn(t, "mv-refuse", a, moveOldSID)

	errOut := captureStderr(t)
	if rc := cmdUpdate([]string{"task", "mv-refuse", "--work-dir", b}); rc != 1 {
		t.Fatalf("rc=%d, want 1", rc)
	}
	msg := errOut()
	if strings.Contains(msg, "flow done") {
		t.Errorf("refusal still recommends flow done, which does not release the session:\n%s", msg)
	}
	if !strings.Contains(msg, "--fresh") {
		t.Errorf("refusal should name the --fresh move:\n%s", msg)
	}
}

func TestUpdateTaskWorkDirFreshDetachesAndMoves(t *testing.T) {
	setupFlowRoot(t)
	a, b := realTempDir(t), realTempDir(t)
	seedBoundTaskIn(t, "mv-fresh", a, moveOldSID)

	if rc := cmdUpdate([]string{"task", "mv-fresh", "--work-dir", b, "--fresh"}); rc != 0 {
		t.Fatalf("rc=%d, want 0", rc)
	}
	db := openFlowDB(t)
	task, err := flowdb.GetTask(db, "mv-fresh")
	if err != nil {
		t.Fatal(err)
	}
	if task.WorkDir != b {
		t.Errorf("work_dir = %q, want %q", task.WorkDir, b)
	}
	if task.SessionID.Valid {
		t.Errorf("session_id = %q, want detached", task.SessionID.String)
	}
	if task.Status != "backlog" {
		t.Errorf("status = %q, want backlog (no session)", task.Status)
	}
	if !task.Harness.Valid || task.Harness.String != "claude" {
		t.Errorf("harness pin = %+v, want kept as claude", task.Harness)
	}
	prior, err := flowdb.PriorSessions(db, "mv-fresh")
	if err != nil {
		t.Fatal(err)
	}
	if len(prior) != 1 || prior[0].SessionID != moveOldSID || prior[0].Reason != "move" {
		t.Errorf("session history = %+v, want the old session with reason move", prior)
	}

	// A session started in the new folder now binds with a plain --here,
	// and the task goes back to in-progress.
	writeClaudeTranscript(t, b, moveNewSID)
	t.Setenv("CLAUDE_CODE_SESSION_ID", moveNewSID)
	if rc := cmdDo([]string{"mv-fresh", "--here"}); rc != 0 {
		t.Fatalf("--here after move rc=%d", rc)
	}
	task, _ = flowdb.GetTask(db, "mv-fresh")
	if task.SessionID.String != moveNewSID || task.Status != "in-progress" || task.WorkDir != b {
		t.Errorf("after --here: sid=%q status=%q work_dir=%q", task.SessionID.String, task.Status, task.WorkDir)
	}
}

func TestUpdateTaskFreshRequiresWorkDir(t *testing.T) {
	setupFlowRoot(t)
	seedTask(t, "mv-nowd")
	if rc := cmdUpdate([]string{"task", "mv-nowd", "--fresh"}); rc != 2 {
		t.Errorf("rc=%d, want 2", rc)
	}
}

func TestUpdateTaskWorkDirFreshRefusesDoneTask(t *testing.T) {
	setupFlowRoot(t)
	a, b := realTempDir(t), realTempDir(t)
	seedBoundTaskIn(t, "mv-done", a, moveOldSID)
	db := openFlowDB(t)
	if _, err := db.Exec(`UPDATE tasks SET status='done' WHERE slug='mv-done'`); err != nil {
		t.Fatal(err)
	}
	if rc := cmdUpdate([]string{"task", "mv-done", "--work-dir", b, "--fresh"}); rc != 1 {
		t.Fatalf("rc=%d, want 1", rc)
	}
	task, _ := flowdb.GetTask(db, "mv-done")
	if task.WorkDir != a || task.SessionID.String != moveOldSID || task.Status != "done" {
		t.Errorf("done task changed: work_dir=%q sid=%q status=%q", task.WorkDir, task.SessionID.String, task.Status)
	}
}

func TestUpdateTaskWorkDirFreshRefusesRunningAutoRun(t *testing.T) {
	setupFlowRoot(t)
	a, b := realTempDir(t), realTempDir(t)
	seedBoundTaskIn(t, "mv-auto", a, moveOldSID)
	db := openFlowDB(t)
	if _, err := db.Exec(`UPDATE tasks SET auto_run_status='running', auto_run_pid=? WHERE slug='mv-auto'`, os.Getpid()); err != nil {
		t.Fatal(err)
	}
	if rc := cmdUpdate([]string{"task", "mv-auto", "--work-dir", b, "--fresh"}); rc != 1 {
		t.Fatalf("rc=%d, want 1", rc)
	}
	task, _ := flowdb.GetTask(db, "mv-auto")
	if task.WorkDir != a || task.SessionID.String != moveOldSID {
		t.Errorf("task changed under a running auto run: work_dir=%q sid=%q", task.WorkDir, task.SessionID.String)
	}
}

// Point 2: a session started in B takes over a task still bound to a
// session in A with --here --force; work_dir follows the new session and
// the old one is kept in history.
func TestDoHereForceAdoptsNewSessionDir(t *testing.T) {
	setupFlowRoot(t)
	a, b := realTempDir(t), realTempDir(t)
	seedBoundTaskIn(t, "mv-force", a, moveOldSID)
	writeClaudeTranscript(t, b, moveNewSID)
	t.Setenv("CLAUDE_CODE_SESSION_ID", moveNewSID)

	if rc := cmdDo([]string{"mv-force", "--here"}); rc != 1 {
		t.Fatalf("without --force rc=%d, want 1", rc)
	}
	if rc := cmdDo([]string{"mv-force", "--here", "--force"}); rc != 0 {
		t.Fatalf("--here --force rc=%d, want 0", rc)
	}
	db := openFlowDB(t)
	task, _ := flowdb.GetTask(db, "mv-force")
	if task.SessionID.String != moveNewSID || task.WorkDir != b {
		t.Errorf("sid=%q work_dir=%q, want %s in %s", task.SessionID.String, task.WorkDir, moveNewSID, b)
	}
	prior, _ := flowdb.PriorSessions(db, "mv-force")
	if len(prior) != 1 || prior[0].SessionID != moveOldSID || prior[0].Reason != "replaced" {
		t.Errorf("session history = %+v, want the old session with reason replaced", prior)
	}
}

func TestUpdateProjectWorkDir(t *testing.T) {
	setupFlowRoot(t)
	a, b := realTempDir(t), realTempDir(t)
	if rc := cmdAdd([]string{"project", "Mv Proj", "--slug", "mv-proj", "--work-dir", a}); rc != 0 {
		t.Fatalf("seed project rc=%d", rc)
	}
	if rc := cmdAdd([]string{"task", "in proj", "--slug", "mv-proj-t", "--project", "mv-proj"}); rc != 0 {
		t.Fatalf("seed task rc=%d", rc)
	}
	out := captureStdout(t, func() {
		if rc := cmdUpdate([]string{"project", "mv-proj", "--work-dir", b}); rc != 0 {
			t.Fatalf("rc=%d", rc)
		}
	})
	db := openFlowDB(t)
	p, _ := flowdb.GetProject(db, "mv-proj")
	if p.WorkDir != b {
		t.Errorf("project work_dir = %q, want %q", p.WorkDir, b)
	}
	task, _ := flowdb.GetTask(db, "mv-proj-t")
	if task.WorkDir != a {
		t.Errorf("existing task moved to %q; it should keep %q", task.WorkDir, a)
	}
	if !strings.Contains(out, "keep their own work_dir") {
		t.Errorf("expected a note about tasks keeping their work_dir:\n%s", out)
	}
	// New tasks inherit the new folder.
	if rc := cmdAdd([]string{"task", "later", "--slug", "mv-proj-t2", "--project", "mv-proj"}); rc != 0 {
		t.Fatalf("seed task rc=%d", rc)
	}
	t2, _ := flowdb.GetTask(db, "mv-proj-t2")
	if t2.WorkDir != b {
		t.Errorf("new task work_dir = %q, want %q", t2.WorkDir, b)
	}

	missing := filepath.Join(b, "nope")
	if rc := cmdUpdate([]string{"project", "mv-proj", "--work-dir", missing}); rc != 1 {
		t.Errorf("missing dir without --mkdir rc=%d, want 1", rc)
	}
	if rc := cmdUpdate([]string{"project", "mv-proj", "--work-dir", missing, "--mkdir"}); rc != 0 {
		t.Errorf("--mkdir rc=%d, want 0", rc)
	}
	if rc := cmdUpdate([]string{"project", "mv-proj", "--mkdir"}); rc != 2 {
		t.Errorf("--mkdir alone rc=%d, want 2", rc)
	}
}

func TestArchiveDeleteTask(t *testing.T) {
	root := setupFlowRoot(t)
	seedTask(t, "del-parent")
	seedTask(t, "del-child")
	pdb := openFlowDB(t)
	if _, err := pdb.Exec(`UPDATE tasks SET parent_slug='del-parent' WHERE slug='del-child'`); err != nil {
		t.Fatal(err)
	}
	if rc := cmdUpdate([]string{"task", "del-parent", "--tag", "oops"}); rc != 0 {
		t.Fatalf("tag rc=%d", rc)
	}
	dir := filepath.Join(root, "tasks", "del-parent")
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("task dir missing before delete: %v", err)
	}
	// Flag after the ref, like `flow owner retire <slug> --delete`.
	if rc := cmdArchive([]string{"del-parent", "--delete"}); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	db := openFlowDB(t)
	if _, err := flowdb.GetTask(db, "del-parent"); err == nil {
		t.Error("task row still there after --delete")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("task dir still there: %v", err)
	}
	var tags int
	db.QueryRow(`SELECT count(*) FROM task_tags WHERE task_slug='del-parent'`).Scan(&tags)
	if tags != 0 {
		t.Errorf("%d tag rows left", tags)
	}
	child, err := flowdb.GetTask(db, "del-child")
	if err != nil {
		t.Fatalf("child deleted too: %v", err)
	}
	if child.ParentSlug.Valid {
		t.Errorf("child parent_slug = %q, want detached", child.ParentSlug.String)
	}
}

func TestArchiveDeleteArchivedTask(t *testing.T) {
	setupFlowRoot(t)
	seedTask(t, "del-archived")
	if rc := cmdArchive([]string{"del-archived"}); rc != 0 {
		t.Fatalf("archive rc=%d", rc)
	}
	if rc := cmdArchive([]string{"--delete", "del-archived"}); rc != 0 {
		t.Fatalf("delete archived rc=%d", rc)
	}
}

func TestArchiveDeleteProjectRefusesWhileInUse(t *testing.T) {
	root := setupFlowRoot(t)
	wd := realTempDir(t)
	if rc := cmdAdd([]string{"project", "Del Proj", "--slug", "del-proj", "--work-dir", wd}); rc != 0 {
		t.Fatalf("seed project rc=%d", rc)
	}
	if rc := cmdAdd([]string{"task", "t", "--slug", "del-proj-t", "--project", "del-proj"}); rc != 0 {
		t.Fatalf("seed task rc=%d", rc)
	}
	errOut := captureStderr(t)
	if rc := cmdArchive([]string{"--delete", "del-proj"}); rc != 1 {
		t.Fatalf("rc=%d, want 1 while a task is in the project", rc)
	}
	if msg := errOut(); !strings.Contains(msg, "1 task(s)") {
		t.Errorf("refusal should count the task:\n%s", msg)
	}
	db := openFlowDB(t)
	if _, err := flowdb.GetProject(db, "del-proj"); err != nil {
		t.Fatalf("project deleted despite refusal: %v", err)
	}
	if rc := cmdArchive([]string{"--delete", "del-proj-t"}); rc != 0 {
		t.Fatalf("delete task rc=%d", rc)
	}
	if rc := cmdArchive([]string{"--delete", "del-proj"}); rc != 0 {
		t.Fatalf("delete project rc=%d", rc)
	}
	if _, err := flowdb.GetProject(db, "del-proj"); err == nil {
		t.Error("project row still there")
	}
	if _, err := os.Stat(filepath.Join(root, "projects", "del-proj")); !os.IsNotExist(err) {
		t.Errorf("project dir still there: %v", err)
	}
}

func TestUnarchiveHasNoDeleteFlag(t *testing.T) {
	setupFlowRoot(t)
	seedTask(t, "del-unarch")
	if rc := cmdUnarchive([]string{"--delete", "del-unarch"}); rc != 2 {
		t.Errorf("rc=%d, want 2", rc)
	}
}
