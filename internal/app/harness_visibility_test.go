package app

import (
	"bytes"
	"flow/internal/harness/claude"
	"os"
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

func TestLastObservedModelFromBoundSession(t *testing.T) {
	root, db := showListEditDB(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	work := filepath.Join(root, "work")
	sid := "01a23697-6663-7420-b0bc-e20555be7dd1"
	insertTask(t, db, "codex-model", "codex", "backlog", "medium", work, nil)
	if _, e := db.Exec(`UPDATE tasks SET harness='codex',model='configured-model',session_id=?,session_started='2026-12-02T17:20:31+05:30' WHERE slug='codex-model'`, sid); e != nil {
		t.Fatal(e)
	}
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	dir := filepath.Join(home, "codex", "sessions", "2026", "12", "02")
	if e := os.MkdirAll(dir, 0755); e != nil {
		t.Fatal(e)
	}
	data := `{"type":"turn_context","payload":{"model":"older"}}
{"type":"turn_context","payload":{"model":"gpt-6.1-terra"}}
{"type":"event_msg","payload":{"type":"other"}}
`
	if e := os.WriteFile(filepath.Join(dir, "rollout-2026-12-02T17-20-21-"+sid+".jsonl"), []byte(data), 0600); e != nil {
		t.Fatal(e)
	}
	out := captureStdout(t, func() { cmdShow([]string{"task", "codex-model"}) })
	if !strings.Contains(out, "model:                 gpt-6.1-terra (last observed)") {
		t.Fatalf("codex: %s", out)
	}
	insertTask(t, db, "claude-model", "claude", "backlog", "medium", work, nil)
	if _, e := db.Exec(`UPDATE tasks SET harness='claude',session_id=? WHERE slug='claude-model'`, "11111111-1111-4111-8111-111111111111"); e != nil {
		t.Fatal(e)
	}
	cdir := filepath.Join(home, ".claude", "projects", claude.EncodeCwd(work))
	if e := os.MkdirAll(cdir, 0755); e != nil {
		t.Fatal(e)
	}
	cdata := `{"type":"assistant","message":{"model":"claude-opus-5-5"}}
{"type":"assistant","message":{"model":"<synthetic>"}}
{"type":"user","message":{"model":"ignore"}}
`
	if e := os.WriteFile(filepath.Join(cdir, "11111111-1111-4111-8111-111111111111.jsonl"), []byte(cdata), 0600); e != nil {
		t.Fatal(e)
	}
	out = captureStdout(t, func() { cmdShow([]string{"task", "claude-model"}) })
	if !strings.Contains(out, "model:                 claude-opus-5-5 (last observed)") {
		t.Fatalf("claude: %s", out)
	}
	out = captureStdout(t, func() { cmdShow([]string{"task", "claude-model", "--json"}) })
	if !strings.Contains(out, `"observed_model": "claude-opus-5-5"`) {
		t.Fatalf("observed model JSON: %s", out)
	}

}

func TestModelTailIsBoundedAndSkipsIncompleteRecords(t *testing.T) {
	p := filepath.Join(t.TempDir(), "session.jsonl")
	old := `{"type":"assistant","message":{"model":"old"}}` + "\n"
	filler := strings.Repeat("x", modelTailLimit+100) + "\n"
	partial := `{"type":"assistant","message":{"model":"unfinished"}`
	if e := os.WriteFile(p, []byte(old+filler+partial), 0600); e != nil {
		t.Fatal(e)
	}
	if got := modelFromTail(p, "claude"); got != "" {
		t.Fatalf("read outside tail or incomplete: %q", got)
	}
	data := filler + `{"type":"assistant","message":{"model":"claude-opus-5-5"}}` + "\n" + partial
	if e := os.WriteFile(p, []byte(data), 0600); e != nil {
		t.Fatal(e)
	}
	if got := modelFromTail(p, "claude"); got != "claude-opus-5-5" {
		t.Fatalf("got %q", got)
	}
}

func TestModelTailFallsBackToLargerBoundedWindow(t *testing.T) {
	p := filepath.Join(t.TempDir(), "session.jsonl")
	data := `{"type":"assistant","message":{"model":"claude-opus-5-5"}}` + "\n" + strings.Repeat("{\"type\":\"user\"}\n", 5000)
	if e := os.WriteFile(p, []byte(data), 0600); e != nil {
		t.Fatal(e)
	}
	if got := modelFromTail(p, "claude"); got != "claude-opus-5-5" {
		t.Fatalf("got %q", got)
	}
}

type countingModelReader struct {
	r    *bytes.Reader
	read int
}

func (r *countingModelReader) ReadAt(p []byte, off int64) (int, error) {
	n, e := r.r.ReadAt(p, off)
	r.read += n
	return n, e
}
func TestModelTailTotalReadBudget(t *testing.T) {
	valid := `{"type":"assistant","message":{"model":"claude-opus-5-5"}}` + "\n"
	data := strings.Repeat("x", modelTailLimit) + "\n" + valid + strings.Repeat("{\"type\":\"user\"}\n", 5000)
	r := &countingModelReader{r: bytes.NewReader([]byte(data))}
	if got := modelFromReader(r, int64(len(data)), "claude"); got != "claude-opus-5-5" {
		t.Fatalf("model=%q", got)
	}
	if r.read > modelTailLimit {
		t.Fatalf("read %d bytes exceeds limit %d", r.read, modelTailLimit)
	}
}

func TestModelTailFastPathReadsAtMost64KiB(t *testing.T) {
	valid := `{"type":"assistant","message":{"model":"claude-opus-5-5"}}` + "\n"
	data := strings.Repeat("x", modelTailLimit) + "\n" + valid
	r := &countingModelReader{r: bytes.NewReader([]byte(data))}
	if got := modelFromReader(r, int64(len(data)), "claude"); got != "claude-opus-5-5" {
		t.Fatalf("model=%q", got)
	}
	if r.read > 64*1024 {
		t.Fatalf("fast path read %d bytes", r.read)
	}
}
