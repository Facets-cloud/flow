package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func installFakeCcusage(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	p := filepath.Join(d, "ccusage")
	log := filepath.Join(d, "calls")
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then echo 'ccusage 20.1.2'; exit; fi
printf '%s\n' "$*" >> "$FAKE_CC_LOG"
case " $* " in *" --id "*) printf '%s' "$FAKE_CC_DETAIL";; *) printf '%s' "$FAKE_CC_BULK";; esac
`
	if e := os.WriteFile(p, []byte(script), 0755); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PATH", d+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_CC_LOG", log)
	t.Setenv("FLOW_CCUSAGE_PATH", "")
	return log
}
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
			t.Errorf("missing %q: %s", want, out)
		}
	}
	out = captureStdout(t, func() { cmdList([]string{"tasks", "--cost"}) })
	if !strings.Contains(out, "EST. COST") || !strings.Contains(out, "unknown") {
		t.Errorf("list: %s", out)
	}
	out = captureStdout(t, func() { cmdList([]string{"tasks"}) })
	if strings.Contains(out, "EST. COST") {
		t.Error("cost not opt in")
	}
}
func TestCostCcusageFixture(t *testing.T) {
	root, db := showListEditDB(t)
	insertTask(t, db, "multi", "multi", "backlog", "medium", filepath.Join(root, "work"), nil)
	insertTask(t, db, "missing", "missing", "backlog", "medium", filepath.Join(root, "work"), nil)
	sid := "01a23697-6663-7420-b0bc-e20555be7dd1"
	if _, e := db.Exec(`UPDATE tasks SET harness='codex',session_id=? WHERE slug='multi'`, sid); e != nil {
		t.Fatal(e)
	}
	log := installFakeCcusage(t)
	models := `{"gpt-6.1-terra":{"inputTokens":2,"outputTokens":1},"gpt-6.1-sol":{"inputTokens":4,"outputTokens":1}}`
	t.Setenv("FAKE_CC_DETAIL", `{"sessionId":"2026/rollout-`+sid+`","totalCost":2.25,"models":`+models+`}`)
	t.Setenv("FAKE_CC_BULK", `{"sessions":[{"sessionId":"2026/rollout-`+sid+`","costUSD":2.25,"models":`+models+`}]}`)
	out := captureStdout(t, func() { cmdShow([]string{"task", "multi"}) })
	for _, want := range []string{"~$2.250", "ccusage 20.1.2", "not actual billing"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q: %s", want, out)
		}
	}
	if strings.Index(out, "  gpt-6.1-sol:") > strings.Index(out, "  gpt-6.1-terra:") {
		t.Errorf("unsorted: %s", out)
	}
	out = captureStdout(t, func() { cmdList([]string{"tasks", "--cost", "--format", "json"}) })
	var rows []map[string]any
	if e := json.Unmarshal([]byte(out), &rows); e != nil {
		t.Fatal(e)
	}
	for _, r := range rows {
		switch r["slug"] {
		case "multi":
			if r["estimated_cost_usd"] != 2.25 {
				t.Errorf("cost %v", r)
			}
		case "missing":
			if r["estimated_cost_usd"] != nil || r["cost_unknown_reason"] != "no bound session" {
				t.Errorf("unknown %v", r)
			}
		}
	}
	out = captureStdout(t, func() { cmdList([]string{"tasks", "--cost", "--format", "tsv"}) })
	if !strings.Contains(out, "estimated_cost_usd") || strings.Contains(out, "~$") {
		t.Errorf("tsv %s", out)
	}
	b, _ := os.ReadFile(log)
	if strings.Count(string(b), "codex session --json") != 2 {
		t.Errorf("one bulk call per list: %s", b)
	}
}
