package app

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestShowHarnessAndModelFromStoredMetadata(t *testing.T) {
	root, db := showListEditDB(t)
	insertTask(t, db, "unbound", "unbound", "backlog", "medium", filepath.Join(root, "work"), nil)
	insertTask(t, db, "legacy", "legacy", "backlog", "medium", filepath.Join(root, "work"), nil)
	insertTask(t, db, "codex-task", "codex", "backlog", "medium", filepath.Join(root, "work"), nil)
	if _, e := db.Exec(`UPDATE tasks SET session_id='11111111-1111-4111-8111-111111111111' WHERE slug='legacy'`); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(`UPDATE tasks SET harness='codex',model='gpt-6.1-terra',session_id='01a23697-6663-7420-b0bc-e20555be7dd1' WHERE slug='codex-task'`); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct{ slug, harness, model string }{{"unbound", "unknown", "unknown"}, {"legacy", "claude", "unknown"}, {"codex-task", "codex", "gpt-6.1-terra"}} {
		out := captureStdout(t, func() { cmdShow([]string{"task", tc.slug}) })
		if !strings.Contains(out, "harness:               "+tc.harness) || !strings.Contains(out, "model:                 "+tc.model) {
			t.Errorf("%s output: %s", tc.slug, out)
		}
	}
}
func TestListHarnessIsOptIn(t *testing.T) {
	root, db := showListEditDB(t)
	insertTask(t, db, "sample", "sample", "backlog", "medium", filepath.Join(root, "work"), nil)
	for _, args := range [][]string{{"tasks", "--harness"}, {"tasks", "--harness", "--format", "json"}, {"tasks", "--harness", "--format", "tsv"}} {
		out := captureStdout(t, func() {
			if cmdList(args) != 0 {
				t.Error("list failed")
			}
		})
		if !strings.Contains(strings.ToLower(out), "harness") || !strings.Contains(out, "unknown") {
			t.Errorf("%v: %s", args, out)
		}
	}
	out := captureStdout(t, func() { cmdList([]string{"tasks"}) })
	if strings.Contains(out, "HARNESS") {
		t.Errorf("unexpected default column %s", out)
	}
}
