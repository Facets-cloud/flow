package app

import (
	"path/filepath"
	"strings"
	"testing"

	"flow/internal/harness/antigravity"
	"flow/internal/harness/claude"
	"flow/internal/harness/codex"
	"flow/internal/ps"
)

// One `flow list tasks` scans the process table once, whatever mix of
// harnesses it lists, and the next command scans again.
func TestListTasksScansProcessTableOnce(t *testing.T) {
	root, db := showListEditDB(t)
	sids := map[string]string{
		"claude":      "11111111-1111-4111-8111-111111111111",
		"codex":       "22222222-2222-4222-8222-222222222222",
		"antigravity": "33333333-3333-4333-8333-333333333333",
	}
	for h, sid := range sids {
		insertTask(t, db, "t-"+h, h, "in-progress", "high", filepath.Join(root, h), nil)
		if _, err := db.Exec(`UPDATE tasks SET harness=?, session_id=? WHERE slug=?`, h, sid, "t-"+h); err != nil {
			t.Fatal(err)
		}
	}

	// Every harness reads through ps.Table, as in production.
	oldScan, oldClaude, oldCodex, oldAgy := ps.Scan, claude.PSRunner, codex.PSRunner, antigravity.PSRunner
	oldProcs, oldAt, oldIndex := harnessProcs, harnessProcsAt, harnessPIDIndex
	t.Cleanup(func() {
		ps.Scan, claude.PSRunner, codex.PSRunner, antigravity.PSRunner = oldScan, oldClaude, oldCodex, oldAgy
		harnessProcs, harnessProcsAt, harnessPIDIndex = oldProcs, oldAt, oldIndex
	})
	claude.PSRunner, codex.PSRunner, antigravity.PSRunner = ps.Table, ps.Table, ps.Table
	scans := 0
	ps.Scan = func() ([]byte, error) {
		scans++
		const at = " Sat Dec  5 13:38:03 2026 "
		return []byte("  101" + at + "claude --resume " + sids["claude"] + "\n" +
			"  102" + at + "codex resume " + sids["codex"] + "\n" +
			"  103" + at + "/usr/local/bin/agy --conversation " + sids["antigravity"] + "\n"), nil
	}

	for run := 1; run <= 2; run++ {
		harnessProcs, harnessPIDIndex = nil, nil // a new process starts empty
		out := captureStdout(t, func() {
			if rc := cmdList([]string{"tasks", "--no-color"}); rc != 0 {
				t.Fatalf("rc=%d", rc)
			}
		})
		if scans != run {
			t.Fatalf("after %d command(s): %d process scans", run, scans)
		}
		if n := strings.Count(out, "[live]"); n != len(sids) {
			t.Errorf("%d of %d tasks marked live:\n%s", n, len(sids), out)
		}
	}
}

// A crashed auto run is still settled to dead in the DB by the listing,
// although its rows are read inside a read transaction.
func TestListTasksSettlesDeadAutoRun(t *testing.T) {
	root, db := showListEditDB(t)
	insertTask(t, db, "crashed", "Crashed", "in-progress", "high", filepath.Join(root, "x"), nil)
	if _, err := db.Exec(`UPDATE tasks SET auto_run_status='running', auto_run_pid=18148 WHERE slug='crashed'`); err != nil {
		t.Fatal(err)
	}
	oldAlive := processAlive
	processAlive = func(int) bool { return false }
	t.Cleanup(func() { processAlive = oldAlive })

	captureStdout(t, func() {
		if rc := cmdList([]string{"tasks", "--no-color"}); rc != 0 {
			t.Fatalf("rc=%d", rc)
		}
	})
	var status string
	if err := db.QueryRow(`SELECT auto_run_status FROM tasks WHERE slug='crashed'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "dead" {
		t.Errorf("auto_run_status = %q, want dead", status)
	}
}
