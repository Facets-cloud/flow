package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flow/internal/flowdb"
)

func bindTestSession(t *testing.T, sid string) {
	t.Helper()
	for _, k := range []string{
		"CLAUDE_CODE_SESSION_ID",
		"CODEX_THREAD_ID",
		"PRAXIS_SESSION_ID",
		"ANTIGRAVITY_CONVERSATION_ID",
	} {
		t.Setenv(k, "")
	}
	if sid != "" {
		t.Setenv("CLAUDE_CODE_SESSION_ID", sid)
	}
}

func TestCmdProgressValidAndClearing(t *testing.T) {
	root, db := showListEditDB(t)
	insertTask(t, db, "prog-task", "Progress Task", "in-progress", "high", filepath.Join(root, "repo"), nil)
	sid := fakeSessionID("prog-task")
	if _, err := db.Exec(`UPDATE tasks SET session_id = ?, updated_at = '2026-01-01T00:00:00Z' WHERE slug = 'prog-task'`, sid); err != nil {
		t.Fatal(err)
	}
	bindTestSession(t, sid)

	for _, tc := range []struct {
		args     []string
		wantPct  int64
		wantNote string
		hasNote  bool
	}{
		{args: []string{"0", "starting implementation"}, wantPct: 0, wantNote: "starting implementation", hasNote: true},
		{args: []string{"25", "database changes complete"}, wantPct: 25, wantNote: "database changes complete", hasNote: true},
		{args: []string{"50"}, wantPct: 50, hasNote: false}, // omitted note clears previous note
		{args: []string{"100", "implementation and tests verified"}, wantPct: 100, wantNote: "implementation and tests verified", hasNote: true},
	} {
		out := captureStdout(t, func() {
			if rc := cmdProgress(tc.args); rc != 0 {
				t.Fatalf("cmdProgress(%v) = %d, want 0", tc.args, rc)
			}
		})
		if !strings.Contains(out, "prog-task") {
			t.Errorf("cmdProgress(%v) stdout = %q, want task slug", tc.args, out)
		}
		got, err := flowdb.GetTask(db, "prog-task")
		if err != nil {
			t.Fatal(err)
		}
		if !got.Progress.Valid || got.Progress.Int64 != tc.wantPct {
			t.Errorf("after %v: Progress = %+v, want %d", tc.args, got.Progress, tc.wantPct)
		}
		if tc.hasNote {
			if !got.ProgressNote.Valid || got.ProgressNote.String != tc.wantNote {
				t.Errorf("after %v: ProgressNote = %+v, want %q", tc.args, got.ProgressNote, tc.wantNote)
			}
		} else if got.ProgressNote.Valid {
			t.Errorf("after %v: ProgressNote should be cleared (NULL), got %q", tc.args, got.ProgressNote.String)
		}
		if got.UpdatedAt == "2026-01-01T00:00:00Z" {
			t.Errorf("after %v: updated_at was not refreshed", tc.args)
		}
	}
}

func TestCmdProgressValidationErrors(t *testing.T) {
	root, db := showListEditDB(t)
	insertTask(t, db, "val-task", "Val Task", "in-progress", "medium", filepath.Join(root, "repo"), nil)
	sid := fakeSessionID("val-task")
	if _, err := db.Exec(`UPDATE tasks SET session_id = ? WHERE slug = 'val-task'`, sid); err != nil {
		t.Fatal(err)
	}
	bindTestSession(t, sid)

	badCases := [][]string{
		{},
		{"-1"},
		{"--", "-1"},
		{"101"},
		{"50.5"},
		{"abc"},
		{"50", "   "},
		{"50", ""},
		{"50", "note", "extra"},
	}
	for _, args := range badCases {
		if rc := cmdProgress(args); rc != 2 {
			t.Errorf("cmdProgress(%v) = %d, want 2", args, rc)
		}
	}

	got, err := flowdb.GetTask(db, "val-task")
	if err != nil {
		t.Fatal(err)
	}
	if got.Progress.Valid || got.ProgressNote.Valid {
		t.Errorf("invalid calls mutated progress: %+v %+v", got.Progress, got.ProgressNote)
	}
}

func TestCmdProgressNoSessionTask(t *testing.T) {
	_, _ = showListEditDB(t)
	bindTestSession(t, "")
	if rc := cmdProgress([]string{"50", "working"}); rc != 1 {
		t.Errorf("unbound cmdProgress = %d, want 1", rc)
	}
}

func TestProgressInStatusAndRecord(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	defer db.Close()
	now := time.Now()
	oldAlive, oldFind := harnessAlive, harnessFindPID
	harnessAlive = func(int) bool { return true }
	harnessFindPID = func(string) int { return 0 }
	t.Cleanup(func() { harnessAlive, harnessFindPID = oldAlive, oldFind })

	wd := t.TempDir()
	if _, err := db.Exec(`INSERT INTO tasks (slug, name, status, priority, work_dir, session_id, progress, progress_note, created_at, updated_at)
		VALUES ('p-tool', 'P Tool', 'in-progress', 'medium', ?, 'sess-ptool', 50, 'building cards', ?, ?)`,
		wd, now.Format(time.RFC3339), now.Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO tasks (slug, name, status, priority, work_dir, session_id, progress, progress_note, created_at, updated_at)
		VALUES ('p-done', 'P Done', 'done', 'medium', ?, 'sess-pdone', 50, 'database changes complete', ?, ?)`,
		wd, now.Format(time.RFC3339), now.Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO tasks (slug, name, status, priority, work_dir, session_id, progress, created_at, updated_at)
		VALUES ('p-nonote', 'P NoNote', 'done', 'medium', ?, 'sess-pnonote', 25, ?, ?)`,
		wd, now.Format(time.RFC3339), now.Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO tasks (slug, name, status, priority, work_dir, session_id, created_at, updated_at)
		VALUES ('p-none', 'P None', 'done', 'medium', ?, 'sess-pnone', ?, ?)`,
		wd, now.Format(time.RFC3339), now.Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}

	writeEvents(t, "sess-ptool", now, evAt(now, 17*time.Minute, evTurnStart), toolAt(now, 16*time.Minute, evToolStart, "Bash", "1"))

	tTool, _ := flowdb.GetTask(db, "p-tool")
	stTool := evalTaskHarnessState(db, tTool, now)
	if stTool.State != StateStuck {
		t.Errorf("p-tool State = %q, want %q", stTool.State, StateStuck)
	}
	if !strings.HasPrefix(stTool.Detail, "50% · building cards · tool Bash") {
		t.Errorf("p-tool Detail = %q, want prefix '50%% · building cards · tool Bash'", stTool.Detail)
	}

	tDone, _ := flowdb.GetTask(db, "p-done")
	stDone := evalTaskHarnessState(db, tDone, now)
	if stDone.State != StateDone || stDone.Detail != "50% · database changes complete" {
		t.Errorf("p-done = (%q, %q), want (Done, '50%% · database changes complete')", stDone.State, stDone.Detail)
	}

	tNoNote, _ := flowdb.GetTask(db, "p-nonote")
	stNoNote := evalTaskHarnessState(db, tNoNote, now)
	if stNoNote.State != StateDone || stNoNote.Detail != "25%" {
		t.Errorf("p-nonote = (%q, %q), want (Done, '25%%')", stNoNote.State, stNoNote.Detail)
	}

	tNone, _ := flowdb.GetTask(db, "p-none")
	stNone := evalTaskHarnessState(db, tNone, now)
	if stNone.State != StateDone || stNone.Detail != "" {
		t.Errorf("p-none = (%q, %q), want (Done, '')", stNone.State, stNone.Detail)
	}

	// --record updates stored detail when progress changes without state changing.
	_ = captureStdout(t, func() {
		if rc := cmdHarnessStatus([]string{"--record", "p-done"}); rc != 0 {
			t.Fatalf("first --record rc=%d", rc)
		}
	})
	if _, err := db.Exec(`UPDATE tasks SET progress = 75, progress_note = 'cards wired' WHERE slug = 'p-done'`); err != nil {
		t.Fatal(err)
	}
	_ = captureStdout(t, func() {
		if rc := cmdHarnessStatus([]string{"--record", "p-done"}); rc != 0 {
			t.Fatalf("second --record rc=%d", rc)
		}
	})
	raw, err := os.ReadFile(filepath.Join(harnessStateDir(), "states.json"))
	if err != nil {
		t.Fatal(err)
	}
	var stored map[string]storedHarnessState
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if stored["p-done"].Detail != "75% · cards wired" {
		t.Errorf("stored Detail after --record = %q, want '75%% · cards wired'", stored["p-done"].Detail)
	}
}

func TestProgressInListTasks(t *testing.T) {
	root, db := showListEditDB(t)
	insertTask(t, db, "t-prog", "With Prog", "in-progress", "high", filepath.Join(root, "x"), nil)
	insertTask(t, db, "t-zero", "With Zero", "in-progress", "medium", filepath.Join(root, "x"), nil)
	insertTask(t, db, "t-none", "No Prog", "in-progress", "low", filepath.Join(root, "x"), nil)
	if _, err := db.Exec(`UPDATE tasks SET progress = 50, progress_note = 'building cards' WHERE slug = 't-prog'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE tasks SET progress = 0 WHERE slug = 't-zero'`); err != nil {
		t.Fatal(err)
	}

	tableOut := captureStdout(t, func() {
		if rc := cmdList([]string{"tasks", "--no-color"}); rc != 0 {
			t.Fatalf("table rc=%d", rc)
		}
	})
	if !strings.Contains(tableOut, "50% · building cards") {
		t.Errorf("table output missing progress note: %s", tableOut)
	}
	if !strings.Contains(tableOut, "0%") {
		t.Errorf("table output missing 0%%: %s", tableOut)
	}

	jsonOut := captureStdout(t, func() {
		if rc := cmdList([]string{"tasks", "--format", "json"}); rc != 0 {
			t.Fatalf("json rc=%d", rc)
		}
	})
	var rows []map[string]any
	if err := json.Unmarshal([]byte(jsonOut), &rows); err != nil {
		t.Fatalf("unmarshal list json: %v\n%s", err, jsonOut)
	}
	bySlug := map[string]map[string]any{}
	for _, r := range rows {
		bySlug[r["slug"].(string)] = r
	}
	if bySlug["t-prog"]["progress"] != float64(50) || bySlug["t-prog"]["progress_note"] != "building cards" {
		t.Errorf("t-prog json = %#v", bySlug["t-prog"])
	}
	if v, ok := bySlug["t-zero"]["progress"]; !ok || v != float64(0) {
		t.Errorf("t-zero json progress = (%v, %v), want (0, true)", v, ok)
	}
	if _, ok := bySlug["t-none"]["progress"]; ok {
		t.Errorf("t-none json should omit unreported progress, got %#v", bySlug["t-none"]["progress"])
	}

	tsvOut := captureStdout(t, func() {
		if rc := cmdList([]string{"tasks", "--format", "tsv"}); rc != 0 {
			t.Fatalf("tsv rc=%d", rc)
		}
	})
	lines := strings.Split(strings.TrimRight(tsvOut, "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("tsv lines = %d, want 4:\n%s", len(lines), tsvOut)
	}
	if !strings.HasSuffix(lines[0], "\tprogress\tprogress_note") {
		t.Errorf("tsv header = %q", lines[0])
	}
	if !strings.HasSuffix(lines[1], "\t50\tbuilding cards") {
		t.Errorf("tsv t-prog = %q", lines[1])
	}
	if !strings.HasSuffix(lines[2], "\t0\t") {
		t.Errorf("tsv t-zero = %q", lines[2])
	}
	if !strings.HasSuffix(lines[3], "\t\t") {
		t.Errorf("tsv t-none = %q", lines[3])
	}
}

func TestProgressInShowTask(t *testing.T) {
	root, db := showListEditDB(t)
	insertTask(t, db, "show-prog", "Show Prog", "in-progress", "high", filepath.Join(root, "x"), nil)
	insertTask(t, db, "show-none", "Show None", "backlog", "medium", filepath.Join(root, "x"), nil)
	if _, err := db.Exec(`UPDATE tasks SET progress = 50, progress_note = 'building cards' WHERE slug = 'show-prog'`); err != nil {
		t.Fatal(err)
	}

	humanProg := captureStdout(t, func() {
		if rc := cmdShow([]string{"task", "show-prog"}); rc != 0 {
			t.Fatalf("show prog rc=%d", rc)
		}
	})
	if !strings.Contains(humanProg, "progress:      50% · building cards") {
		t.Errorf("human show missing progress line:\n%s", humanProg)
	}

	humanNone := captureStdout(t, func() {
		if rc := cmdShow([]string{"task", "show-none"}); rc != 0 {
			t.Fatalf("show none rc=%d", rc)
		}
	})
	if strings.Contains(humanNone, "progress:") {
		t.Errorf("human show should omit progress when unreported:\n%s", humanNone)
	}

	jProg := decodeShowJSON(t, "show-prog", "--json")
	if jProg["schema"] != float64(1) {
		t.Errorf("schema = %v, want 1", jProg["schema"])
	}
	if jProg["progress"] != float64(50) || jProg["progress_note"] != "building cards" {
		t.Errorf("show json progress = %v / %v", jProg["progress"], jProg["progress_note"])
	}

	jNone := decodeShowJSON(t, "show-none", "--json")
	if v, ok := jNone["progress"]; !ok || v != nil {
		t.Errorf("unreported progress = (%v, %v), want (nil, true)", v, ok)
	}
	if v, ok := jNone["progress_note"]; !ok || v != nil {
		t.Errorf("unreported progress_note = (%v, %v), want (nil, true)", v, ok)
	}
}

func TestAutoBootstrapPromptIncludesProgress(t *testing.T) {
	for _, tc := range []struct {
		name       string
		parentSlug string
	}{
		{name: "non-parented", parentSlug: ""},
		{name: "parented", parentSlug: "driver-task"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := buildAutoBootstrapPrompt("child-task", "regular", "", tc.parentSlug)
			if !strings.Contains(p, "flow progress") {
				t.Errorf("prompt missing flow progress instruction:\n%s", p)
			}
			if !strings.Contains(p, "100") {
				t.Errorf("prompt missing 100%% verification rule:\n%s", p)
			}
			if tc.parentSlug != "" && !strings.Contains(p, "flow message user/"+tc.parentSlug) {
				t.Errorf("parented prompt lost parent message instruction:\n%s", p)
			}
		})
	}
}

func TestCmdProgressRejectsMultilineNotes(t *testing.T) {
	root, db := showListEditDB(t)
	insertTask(t, db, "multiline-task", "Multiline Task", "in-progress", "medium", filepath.Join(root, "repo"), nil)

	const originalUpdatedAt = "2026-01-01T00:00:00Z"

	sid := fakeSessionID("multiline-task")
	if _, err := db.Exec(`
		UPDATE tasks
		SET session_id = ?, progress = 25, progress_note = 'existing milestone', updated_at = ?
		WHERE slug = 'multiline-task'`,
		sid, originalUpdatedAt); err != nil {
		t.Fatal(err)
	}
	bindTestSession(t, sid)

	badNotes := []struct {
		name string
		note string
	}{
		{name: "newline", note: "building\ncards"},
		{name: "carriage return newline", note: "building\r\ncards"},
		{name: "tab", note: "building\tcards"},
		{name: "escape", note: "building\x1b[31mcards"},
		{name: "vertical tab", note: "building\vcards"},
		{name: "form feed", note: "building\fcards"},
		{name: "unicode line separator", note: "building\u2028cards"},
		{name: "unicode paragraph separator", note: "building\u2029cards"},
		{name: "null byte", note: "building\x00cards"},
	}

	for _, tc := range badNotes {
		t.Run(tc.name, func(t *testing.T) {
			if rc := cmdProgress([]string{"50", tc.note}); rc != 2 {
				t.Errorf("cmdProgress with note %q = %d, want 2", tc.note, rc)
			}

			got, err := flowdb.GetTask(db, "multiline-task")
			if err != nil {
				t.Fatal(err)
			}

			if !got.Progress.Valid || got.Progress.Int64 != 25 {
				t.Errorf("invalid note changed progress: got %+v, want 25", got.Progress)
			}
			if !got.ProgressNote.Valid || got.ProgressNote.String != "existing milestone" {
				t.Errorf("invalid note changed progress_note: got %+v, want %q",
					got.ProgressNote, "existing milestone")
			}
			if got.UpdatedAt != originalUpdatedAt {
				t.Errorf("invalid note changed updated_at: got %q, want %q",
					got.UpdatedAt, originalUpdatedAt)
			}
		})
	}
}
