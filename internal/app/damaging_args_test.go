package app

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"flow/internal/flowdb"
)

func TestMutationsRejectOptionsAfterTerminator(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	const sid = "00000000-0000-4000-8000-000000000001"
	mkBusTask(t, db, "archive-target", "")
	mkBusTask(t, db, "session-target", sid)
	stubNewUUID(t, "00000000-0000-4000-8000-000000000002")
	calls, _ := stubITerm(t)
	if cmdAdd([]string{"owner", "Owner", "--work-dir", t.TempDir()}) != 0 {
		t.Fatal("add owner")
	}
	if cmdOwner([]string{"pause", "owner"}) != 0 {
		t.Fatal("pause owner")
	}
	for _, args := range [][]string{
		{"archive", "--", "archive-target", "--delete"},
		{"add", "task", "--", "--slug", "unexpected"},
		{"do", "--", "session-target", "--fresh"},
		{"owner", "start", "--", "owner", "--model", "haiku"},
	} {
		var code int
		errOut := stderrOf(t, func() { code = Run(args) })
		if code != 2 || !strings.Contains(errOut, "usage: flow ") {
			t.Errorf("%v exit=%d stderr=%q", args, code, errOut)
		}
	}
	if _, err := flowdb.GetTask(db, "unexpected"); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("add created the unintended task: %v", err)
	}
	if task, err := flowdb.GetTask(db, "archive-target"); err != nil || task.ArchivedAt.Valid {
		t.Errorf("archive target changed: %v, %v", task, err)
	}
	if task, err := flowdb.GetTask(db, "session-target"); err != nil || task.SessionID.String != sid || *calls != 0 {
		t.Errorf("session changed: %v, %v, spawn calls=%d", task, err, *calls)
	}
	if owner, err := flowdb.GetOwner(db, "owner"); err != nil || owner.Status != "paused" || owner.Model.Valid {
		t.Errorf("owner changed: %v, %v", owner, err)
	}
	// A string value of "--" does not end option parsing.
	if code := Run([]string{"do", "--with", "--", "session-target", "--force"}); code != 0 || *calls != 1 {
		t.Errorf("valid do exit=%d, spawn calls=%d", code, *calls)
	}
	for _, args := range [][]string{
		{"owner", "start", "--model", "haiku", "owner"},
		{"owner", "start", "owner", "--model", "haiku"},
	} {
		if code := Run(args); code != 0 {
			t.Errorf("valid %v exit=%d", args, code)
		}
	}
}

func TestWorkdirRejectsOptionsAfterTerminator(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	path := t.TempDir()
	if err := os.Mkdir(filepath.Join(path, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"workdir", "add", "--", path, "--name", "changed"},
		{"workdir", "add", "--description", "--", "--", path, "--name=changed"},
		{"workdir", "scan", path, "--", "--add"},
		{"workdir", "scan", "--", path, "--add"},
	} {
		var code int
		errOut := stderrOf(t, func() { code = Run(args) })
		if code != 2 || !strings.Contains(errOut, "usage: flow workdir ") {
			t.Errorf("%v exit=%d stderr=%q", args, code, errOut)
		}
		if _, err := flowdb.GetWorkdir(db, path); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("%v changed workdirs: %v", args, err)
		}
	}
	if code := cmdWorkdir([]string{"add", "--name", "--", path, "--description", "literal flag value"}); code != 0 {
		t.Fatalf("valid workdir add exit=%d", code)
	}
	if row, err := flowdb.GetWorkdir(db, path); err != nil || row.Name.String != "--" {
		t.Fatalf("literal flag value lost: %v, %v", row, err)
	}
}

func TestUpdateRejectsOptionAsRef(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	for _, slug := range []string{"--fresh", "--misspelled", "task", "-literal", "---priority"} {
		if code := cmdAdd([]string{"task", "Example", "--slug", slug, "--work-dir", t.TempDir()}); code != 0 {
			t.Fatalf("add task exit=%d", code)
		}
	}
	for _, slug := range []string{"--mkdir", "project", "---priority"} {
		if code := cmdAdd([]string{"project", "Example", "--slug", slug, "--work-dir", t.TempDir()}); code != 0 {
			t.Fatalf("add project exit=%d", code)
		}
	}
	for _, args := range [][]string{
		{"update", "task", "--fresh", "--priority", "high", "task"},
		{"update", "task", "--misspelled", "--priority", "high", "task"},
		{"update", "project", "--mkdir", "--priority", "high", "project"},
	} {
		var code int
		errOut := stderrOf(t, func() { code = Run(args) })
		if code != 2 || !strings.Contains(errOut, "usage: flow "+strings.Join(args[:2], " ")) {
			t.Errorf("%v exit=%d stderr=%q", args, code, errOut)
		}
	}
	for _, slug := range []string{"task", "--fresh", "--misspelled"} {
		if item, err := flowdb.GetTask(db, slug); err != nil || item.Priority != "medium" {
			t.Errorf("task changed: %v, %v", item, err)
		}
	}
	for _, slug := range []string{"project", "--mkdir"} {
		if item, err := flowdb.GetProject(db, slug); err != nil || item.Priority != "medium" {
			t.Errorf("project changed: %v, %v", item, err)
		}
	}
	if code := cmdUpdate([]string{"task", "-literal", "--priority", "high"}); code != 0 {
		t.Errorf("valid dash-prefixed ref exit=%d", code)
	}
	for _, kind := range []string{"task", "project"} {
		if code := cmdUpdate([]string{kind, "---priority", "--priority", "high"}); code != 0 {
			t.Errorf("%s triple-hyphen ref exit=%d", kind, code)
		}
	}
}
