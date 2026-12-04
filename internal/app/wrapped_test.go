package app

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

var ist = time.FixedZone("IST", 5*3600+1800)

func wt(t *testing.T, ts string) time.Time {
	t.Helper()
	tm, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		t.Fatal(err)
	}
	return tm
}

func TestBuildWrappedAggregates(t *testing.T) {
	tasks := []wrappedTask{
		{created: wt(t, "2026-01-15T10:00:00+05:30"), done: true, project: "a", harness: "claude"},
		{created: wt(t, "2026-01-15T10:30:00+05:30"), project: "a", harness: "prx", delegated: true},
		{created: wt(t, "2026-01-15T02:10:00+05:30"), project: "a", harness: "praxis", autoRun: true},
		{created: wt(t, "2026-03-01T03:59:00+05:30"), project: "b", harness: "codex"},
		{created: wt(t, "2026-03-01T10:15:00+05:30"), done: true, project: "b", harness: ""},
		{created: wt(t, "2026-12-31T23:30:00+05:30"), project: "c", harness: "antigravity"},
		{created: wt(t, "2025-12-31T23:59:00+05:30"), project: "a", harness: "claude"}, // last year
		{created: wt(t, "2027-01-01T00:00:00+05:30"), project: "a", harness: "claude"}, // next year
		{created: wt(t, "2026-12-31T20:00:00Z"), project: "a", harness: "claude"},      // 2027-01-01 01:30 local
		{created: wt(t, "2025-12-31T19:00:00Z"), harness: "claude"},                    // 2026-01-01 00:30 local
	}
	msgs := []time.Time{wt(t, "2026-05-01T10:00:00+05:30"), wt(t, "2026-12-31T23:00:00+05:30"), wt(t, "2025-06-01T10:00:00+05:30")}
	p := buildWrapped(tasks, msgs, 2026, ist)

	check := func(name string, got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %#v, want %#v", name, got, want)
		}
	}
	check("v", p.V, 1)
	check("tasks", p.Tasks, 7)
	check("done", p.Done, 2)
	check("activeDays", p.ActiveDays, 4)
	check("biggestDay", p.BiggestDay, wrappedDay{Date: "Jan 15", Tasks: 3})
	check("months", p.Months, [12]int{4, 0, 2, 0, 0, 0, 0, 0, 0, 0, 0, 1})
	check("peakHour", p.PeakHour, 10)
	check("peakDay", p.PeakDay, "Thursday")
	check("projects", p.Projects, [][]any{{"a", 3}, {"b", 2}, {"c", 1}})
	check("harness", p.Harness, [][]any{{"Claude Code", 3}, {"Praxis", 2}, {"Antigravity", 1}, {"Codex", 1}})
	check("autoRuns", p.AutoRuns, 1)
	check("delegated", p.Delegated, 1)
	check("agentMessages", p.AgentMessages, 2)
	check("night", p.Night, wrappedNight{Tasks: 3, Latest: "3:59 AM"})
	check("persona", p.Persona.Name, "The Deep Diver")
	if p.Persona.Line == "" {
		t.Error("persona line empty")
	}

	// A bus table without created_at: every message counts.
	check("agentMessages (no timestamps)", buildWrapped(tasks, make([]time.Time, 5), 2026, ist).AgentMessages, 5)
}

func TestBuildWrappedTopFiveProjects(t *testing.T) {
	var tasks []wrappedTask
	for i, slug := range []string{"p1", "p2", "p3", "p4", "p5", "p6"} {
		for j := 0; j <= 6-i; j++ {
			tasks = append(tasks, wrappedTask{created: wt(t, "2026-06-01T11:00:00+05:30"), project: slug, harness: "claude"})
		}
	}
	p := buildWrapped(tasks, nil, 2026, ist)
	if len(p.Projects) != 5 || p.Projects[0][0] != "p1" || p.Projects[4][0] != "p5" {
		t.Errorf("projects = %v, want top 5 p1..p5", p.Projects)
	}
}

func TestBuildWrappedPersona(t *testing.T) {
	gen := func(n int, ts string, f func(i int, w *wrappedTask)) []wrappedTask {
		out := make([]wrappedTask, n)
		for i := range out {
			out[i] = wrappedTask{created: wt(t, ts), harness: "claude"}
			if f != nil {
				f(i, &out[i])
			}
		}
		return out
	}
	allDelegated := func(_ int, w *wrappedTask) { w.delegated = true }
	cases := []struct {
		name  string
		tasks []wrappedTask
		want  string
	}{
		// Night Shift wins over every later rule.
		{"late evening", gen(10, "2026-02-02T23:00:00+05:30", allDelegated), "Night Shift"},
		{"small hours", gen(10, "2026-02-02T02:00:00+05:30", nil), "Night Shift"},
		{"conductor", gen(10, "2026-02-02T11:00:00+05:30", func(i int, w *wrappedTask) { w.delegated = i < 3 }), "The Conductor"},
		{"deep diver", gen(10, "2026-02-02T11:00:00+05:30", func(i int, w *wrappedTask) {
			if i < 4 {
				w.project = "a"
			}
		}), "The Deep Diver"},
		{"juggler", gen(80, "2026-02-02T11:00:00+05:30", func(i int, w *wrappedTask) { w.project = string(rune('a' + i/10)) }), "The Juggler"},
		{"steady", gen(10, "2026-02-02T11:00:00+05:30", func(i int, w *wrappedTask) { w.delegated = i < 2 }), "The Steady Shipper"},
	}
	for _, c := range cases {
		p := buildWrapped(c.tasks, nil, 2026, ist)
		if p.Persona.Name != c.want || p.Persona.Line != personaLines[c.want] {
			t.Errorf("%s: persona = %+v, want %s", c.name, p.Persona, c.want)
		}
	}
	if personaLines["The Conductor"] != "You don't do the work. You run the orchestra that does." {
		t.Error("Conductor line drifted from payload contract")
	}
}

func TestWrappedURLRoundTrip(t *testing.T) {
	t.Setenv("FLOW_WRAPPED_URL", "")
	p := buildWrapped([]wrappedTask{{created: wt(t, "2026-04-04T09:00:00+05:30"), project: "x", harness: "claude"}}, nil, 2026, ist)
	p.Name = "Ada"
	u, err := wrappedURL(p, "")
	if err != nil {
		t.Fatal(err)
	}
	prefix := defaultWrappedURL + "/story.html#d="
	if !strings.HasPrefix(u, prefix) {
		t.Fatalf("url = %q, want prefix %q", u, prefix)
	}
	enc := strings.TrimPrefix(u, prefix)
	if strings.ContainsAny(enc, "=+/") {
		t.Errorf("fragment %q is not unpadded base64url", enc)
	}
	raw, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(p)
	if string(raw) != string(want) {
		t.Errorf("round trip mismatch:\n got %s\nwant %s", raw, want)
	}

	t.Setenv("FLOW_WRAPPED_URL", "https://example.test/w/")
	if u, _ := wrappedURL(p, ""); !strings.HasPrefix(u, "https://example.test/w/story.html#d=") {
		t.Errorf("env base ignored: %q", u)
	}
	if u, _ := wrappedURL(p, "http://localhost:8000"); !strings.HasPrefix(u, "http://localhost:8000/story.html#d=") {
		t.Errorf("--url base ignored: %q", u)
	}
}

// seedWrapped makes a temp flow root holding n tasks in 2026, with a
// legacy deleted_at / session_provider column pair, and stubs the
// browser so a test that opens it fails.
func seedWrapped(t *testing.T, n int) (root string, db *sql.DB, opened *[]string) {
	t.Helper()
	root, db = showListEditDB(t)
	oldLocal := time.Local
	time.Local = ist
	t.Cleanup(func() { time.Local = oldLocal })
	var calls []string
	oldOpen := openURL
	openURL = func(u string) error { calls = append(calls, u); return nil }
	t.Cleanup(func() { openURL = oldOpen })
	oldGit := gitUserName
	gitUserName = func() string { return "Grace Hopper" }
	t.Cleanup(func() { gitUserName = oldGit })
	t.Setenv("FLOW_WRAPPED_URL", "")

	for _, stmt := range []string{
		`ALTER TABLE tasks ADD COLUMN deleted_at TEXT`,
		`ALTER TABLE tasks ADD COLUMN session_provider TEXT`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	insertProject(t, db, "proj-x", "Project X", "/secret/workdir/path", "medium")
	for i := 0; i < n; i++ {
		slug := "task-" + string(rune('a'+i))
		var parent, harness, provider, autoRun any
		if i > 0 && i%2 == 0 {
			parent = "task-a"
		}
		switch i % 3 {
		case 0:
			harness = "prx"
		case 1:
			provider = "codex" // legacy row: NULL harness, provider set
		}
		if i%4 == 0 {
			autoRun = "completed"
		}
		if _, err := db.Exec(`INSERT INTO tasks (slug, name, project_slug, status, priority, work_dir,
			session_id, harness, session_provider, parent_slug, auto_run_status, created_at, updated_at)
			VALUES (?, 'SECRET-TASK-NAME', 'proj-x', 'done', 'medium', '/secret/workdir/path', ?, ?, ?, ?, ?, ?, ?)`,
			slug, fakeSessionID(slug), harness, provider, parent, autoRun,
			"2026-07-0"+string(rune('1'+i%9))+"T11:00:00+05:30", "2026-07-01T11:00:00+05:30"); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, "tasks", slug)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "brief.md"), []byte("TOP-SECRET-BRIEF"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root, db, &calls
}

func TestCmdWrappedPrint(t *testing.T) {
	_, db, opened := seedWrapped(t, 13)
	// A soft-deleted task is not counted.
	if _, err := db.Exec(`UPDATE tasks SET deleted_at = '2026-08-01T00:00:00Z' WHERE slug = 'task-m'`); err != nil {
		t.Fatal(err)
	}
	var rc int
	out := captureStdoutOnly(t, func() { rc = cmdWrapped([]string{"--year", "2026", "--print"}) })
	if rc != 0 {
		t.Fatalf("rc=%d out=%s", rc, out)
	}
	var p wrappedPayload
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatalf("--print is not JSON: %v\n%s", err, out)
	}
	if p.Tasks != 12 || p.Done != 12 || p.Name != "Grace" || p.PeakHour != 11 {
		t.Errorf("payload = %+v", p)
	}
	// i in 0..11: delegated at even i>0 (5), autoRun at i%4==0 (3).
	if p.Delegated != 5 || p.AutoRuns != 3 {
		t.Errorf("delegated=%d autoRuns=%d, want 5, 3", p.Delegated, p.AutoRuns)
	}
	// i%3: 0 → prx (4), 1 → codex via session_provider (4), 2 → NULL → claude (4).
	if got := p.Harness; len(got) != 3 || got[0][0] != "Claude Code" || got[1][0] != "Codex" || got[2][0] != "Praxis" {
		t.Errorf("harness = %v", got)
	}
	if len(*opened) != 0 {
		t.Errorf("--print opened a browser: %v", *opened)
	}
}

func TestCmdWrappedPayloadPrivacy(t *testing.T) {
	_, _, opened := seedWrapped(t, 12)
	var rc int
	out := captureStdoutOnly(t, func() { rc = cmdWrapped([]string{"--year", "2026", "--no-open", "--name", "Ada"}) })
	if rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	u := strings.TrimSpace(out)
	_, enc, ok := strings.Cut(u, "#d=")
	if !ok {
		t.Fatalf("no fragment in %q", u)
	}
	raw, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	want := []string{"activeDays", "agentMessages", "autoRuns", "biggestDay", "delegated", "done", "harness",
		"months", "name", "night", "peakDay", "peakHour", "persona", "projects", "tasks", "v", "year"}
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("top-level keys = %v, want %v", keys, want)
	}
	for _, secret := range []string{"SECRET-TASK-NAME", "TOP-SECRET-BRIEF", "/secret/workdir/path", "task-a", "Project X"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("payload leaks %q: %s", secret, raw)
		}
	}
	if len(*opened) != 0 {
		t.Errorf("--no-open opened a browser: %v", *opened)
	}
}

func TestCmdWrappedOpensURL(t *testing.T) {
	_, _, opened := seedWrapped(t, 10)
	var rc int
	captureStdoutOnly(t, func() { rc = cmdWrapped([]string{"--year", "2026", "--url", "http://localhost:9"}) })
	if rc != 0 || len(*opened) != 1 || !strings.HasPrefix((*opened)[0], "http://localhost:9/story.html#d=") {
		t.Errorf("rc=%d opened=%v", rc, *opened)
	}
}

func TestCmdWrappedTooFewTasks(t *testing.T) {
	_, _, opened := seedWrapped(t, 9)
	var rc int
	out := captureStdoutOnly(t, func() { rc = cmdWrapped([]string{"--year", "2026"}) })
	if rc != 0 || !strings.Contains(out, "not enough") {
		t.Errorf("rc=%d out=%q", rc, out)
	}
	if len(*opened) != 0 {
		t.Errorf("opened a browser with < 10 tasks: %v", *opened)
	}
}
