package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTaskCostSurfaces(t *testing.T) {
	root, db := showListEditDB(t)
	insertTask(t, db, "cost-test", "Cost", "backlog", "medium", filepath.Join(root, "work"), nil)
	out := captureStdout(t, func() {
		if cmdShow([]string{"task", "cost-test"}) != 0 {
			t.Fatal("show failed")
		}
	})
	for _, want := range []string{"harness:", "model:", "cost:", "unknown (no bound session)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
	out = captureStdout(t, func() {
		if cmdList([]string{"tasks", "--cost"}) != 0 {
			t.Error("list --cost failed")
		}
	})
	if !strings.Contains(out, "EST. COST") || !strings.Contains(out, "unknown") {
		t.Errorf("cost list: %s", out)
	}
	out = captureStdout(t, func() { cmdList([]string{"tasks"}) })
	if strings.Contains(out, "EST. COST") {
		t.Errorf("cost must be opt-in: %s", out)
	}
}

func TestTaskCostCodexFixture(t *testing.T) {
	root, db := showListEditDB(t)
	insertTask(t, db, "codex-cost", "Cost", "backlog", "medium", filepath.Join(root, "work"), nil)
	sid := "01a23697-6663-7420-b0bc-e20555be7dd1"
	if _, err := db.Exec(`UPDATE tasks SET harness='codex',session_id=? WHERE slug='codex-cost'`, sid); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "codex", "sessions", "2026", "12", "02")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	data := `{"type":"turn_context","payload":{"model":"gpt-6.1-terra"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000000,"cached_input_tokens":200000,"output_tokens":100000}}}}
`
	if err := os.WriteFile(filepath.Join(dir, "rollout-"+sid+".jsonl"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex"))
	out := captureStdout(t, func() { cmdShow([]string{"task", "codex-cost"}) })
	for _, want := range []string{"gpt-6.1-terra", "~$0.655", "not actual billing"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q: %s", want, out)
		}
	}
	out = captureStdout(t, func() { cmdList([]string{"tasks", "--cost", "--format", "json"}) })
	if !strings.Contains(out, `"estimated_cost_usd":`) {
		t.Errorf("missing cost: %s", out)
	}
}

func TestCostMachineFormatsAndSortedModels(t *testing.T) {
	root, db := showListEditDB(t)
	insertTask(t, db, "multi", "multi", "backlog", "medium", filepath.Join(root, "work"), nil)
	insertTask(t, db, "missing", "missing", "backlog", "medium", filepath.Join(root, "work"), nil)
	sid := "01a23697-6663-7420-b0bc-e20555be7dd1"
	if _, err := db.Exec(`UPDATE tasks SET harness='codex', session_id=? WHERE slug='multi'`, sid); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "codex", "sessions")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	data := `{"type":"turn_context","payload":{"model":"gpt-6.1-terra"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000000,"output_tokens":100000}}}}
{"type":"turn_context","payload":{"model":"gpt-6.1-sol"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":2000000,"output_tokens":200000}}}}
`
	if err := os.WriteFile(filepath.Join(dir, "rollout-"+sid+".jsonl"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex"))
	for i := 0; i < 30; i++ {
		out := captureStdout(t, func() { cmdShow([]string{"task", "multi"}) })
		if strings.Index(out, "  gpt-6.1-sol:") > strings.Index(out, "  gpt-6.1-terra:") {
			t.Fatalf("unstable model order: %s", out)
		}
	}
	out := captureStdout(t, func() { cmdList([]string{"tasks", "--cost", "--format", "json"}) })
	var rows []map[string]any
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		switch r["slug"] {
		case "multi":
			if _, ok := r["estimated_cost_usd"].(float64); !ok {
				t.Errorf("numeric cost missing: %v", r)
			}
		case "missing":
			if r["estimated_cost_usd"] != nil || r["cost_unknown_reason"] != "no bound session" {
				t.Errorf("unknown cost: %v", r)
			}
		}
	}
	out = captureStdout(t, func() { cmdList([]string{"tasks", "--cost", "--format", "tsv"}) })
	if !strings.Contains(out, "estimated_cost_usd") || strings.Contains(out, "~$") || !strings.Contains(out, "no bound session") {
		t.Errorf("tsv: %s", out)
	}
}
