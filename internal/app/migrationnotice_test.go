package app

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"flow/internal/flowdb"
)

func writeMigrationNotice(t *testing.T, root, body string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, flowdb.MigrationNoticeFile), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A notice a hook-triggered upgrade saved reaches the human through the
// next session start's context, once.
func TestSessionStartSurfacesMigrationNotice(t *testing.T) {
	root := setupFlowRoot(t)
	t.Setenv(autoRunEnvVar, "")
	writeMigrationNotice(t, root, "flow: could not back up flow.db before migrating (disk full)\n")

	out := captureStdoutOnly(t, func() { emitSessionStartContext("base context") })
	var got struct {
		HookSpecificOutput struct {
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	ctx := got.HookSpecificOutput.AdditionalContext
	if !strings.Contains(ctx, "could not back up flow.db") || !strings.Contains(ctx, "Tell the user") || !strings.Contains(ctx, "base context") {
		t.Errorf("context = %q, want the notice, the instruction and the base context", ctx)
	}
	if _, err := os.Stat(filepath.Join(root, flowdb.MigrationNoticeFile)); !os.IsNotExist(err) {
		t.Errorf("notice file still present after session start (err=%v)", err)
	}
}

// Headless auto runs leave the notice for a human-facing command.
func TestSessionStartKeepsNoticeInAutoRun(t *testing.T) {
	root := setupFlowRoot(t)
	t.Setenv(autoRunEnvVar, "1")
	writeMigrationNotice(t, root, "flow migration: demoting 1 task(s)\n")
	out := captureStdoutOnly(t, func() { emitSessionStartContext("base") })
	if strings.Contains(out, "demoting") {
		t.Errorf("auto-run context carried the notice: %q", out)
	}
	if _, err := os.Stat(filepath.Join(root, flowdb.MigrationNoticeFile)); err != nil {
		t.Errorf("notice consumed by an auto run: %v", err)
	}
}

// An interactive command prints a saved notice to stderr and clears it.
func TestInteractiveCommandPrintsMigrationNotice(t *testing.T) {
	root := setupFlowRoot(t)
	writeMigrationNotice(t, root, "flow migration: demoting 1 task(s)\n  t1 (was in-progress)\n")
	read := captureStderr(t)
	Run([]string{"list", "projects"})
	if stderr := read(); !strings.Contains(stderr, "t1 (was in-progress)") {
		t.Errorf("stderr = %q, want the notice", stderr)
	}
	read = captureStderr(t)
	Run([]string{"list", "projects"})
	if stderr := read(); strings.Contains(stderr, "demoting") {
		t.Errorf("notice printed twice: %q", stderr)
	}
}

// End to end: the session-start hook is the first open of a pre-versioning
// DB whose baseline demotes a task. Its stderr is discarded, so the
// demotion must come back in the same hook's context.
func TestHookTriggeredUpgradeReportsDemotion(t *testing.T) {
	root := setupFlowRoot(t)
	t.Setenv(autoRunEnvVar, "")
	t.Cleanup(func() { flowdb.Warnings, flowdb.DeferNotices = nil, false })
	dump, err := os.ReadFile(filepath.Join("..", "flowdb", "testdata", "schemas", "v0.1.0-alpha.6.sql"))
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(root, "flow.db")
	if err := os.Remove(dbPath); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(string(dump) + `;UPDATE tasks SET status='in-progress' WHERE slug='t1'`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	var out string
	withHookStdin(t, `{"session_id":"sid-unbound","source":"startup"}`, func() {
		out = captureStdoutOnly(t, func() { cmdHook([]string{"session-start"}) })
	})
	hookSessionID, hookPrompt, hookPromptKnown = "", "", false
	if !strings.Contains(out, "demoting 1 task") || !strings.Contains(out, "t1 (was in-progress)") {
		t.Errorf("session-start output = %q, want the demotion notice", out)
	}
}
