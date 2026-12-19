package app

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"flow/internal/flowdb"
)

// writeEvents writes an event log for sid with events at offsets before now.
func writeEvents(t *testing.T, sid string, now time.Time, evs ...harnessEvent) {
	t.Helper()
	path := harnessEventsPath(sid)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, ev := range evs {
		j, _ := json.Marshal(ev)
		b.Write(j)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func evAt(now time.Time, ago time.Duration, kind string) harnessEvent {
	return harnessEvent{TS: now.Add(-ago).UTC().Format(time.RFC3339Nano), Kind: kind, PID: 4242}
}

func toolAt(now time.Time, ago time.Duration, kind, name, id string) harnessEvent {
	e := evAt(now, ago, kind)
	e.Tool, e.ToolID, e.PID = name, id, 0
	return e
}

func TestHarnessStateRules(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	defer db.Close()
	now := time.Now()
	alive := true
	oldAlive, oldFind := harnessAlive, harnessFindPID
	harnessAlive = func(int) bool { return alive }
	harnessFindPID = func(string) int { return 0 }
	t.Cleanup(func() { harnessAlive, harnessFindPID = oldAlive, oldFind })

	cases := []struct {
		name   string
		evs    []harnessEvent
		dead   bool
		setup  func(slug string)
		want   string
		detail string
	}{
		{name: "working model step", want: StateWorking, detail: "model step",
			evs: []harnessEvent{evAt(now, 10*time.Minute, evSessionStart), evAt(now, 30*time.Second, evTurnStart)}},
		{name: "stalled model step", want: StateStuck, detail: "model step 6m",
			evs: []harnessEvent{evAt(now, 6*time.Minute, evTurnStart)}},
		{name: "tool running", want: StateWorking, detail: "tool Bash",
			evs: []harnessEvent{evAt(now, 4*time.Minute, evTurnStart), toolAt(now, 3*time.Minute, evToolStart, "Bash", "a")}},
		{name: "tool stuck", want: StateStuck, detail: "tool Bash open 14m",
			evs: []harnessEvent{evAt(now, 15*time.Minute, evTurnStart), toolAt(now, 14*time.Minute, evToolStart, "Bash", "a")}},
		{name: "subagent active keeps Agent working", want: StateWorking, detail: "tool Agent",
			evs: []harnessEvent{evAt(now, 25*time.Minute, evTurnStart), toolAt(now, 24*time.Minute, evToolStart, "Agent", "a"),
				toolAt(now, 2*time.Minute, evToolStart, "Read", "b"), toolAt(now, time.Minute, evToolEnd, "Read", "b")}},
		{name: "tool end then model", want: StateWorking, detail: "model step",
			evs: []harnessEvent{evAt(now, 4*time.Minute, evTurnStart), toolAt(now, 3*time.Minute, evToolStart, "Bash", "a"),
				toolAt(now, time.Minute, evToolEnd, "Bash", "a")}},
		{name: "question open is waiting", want: StateWaiting, detail: "question open",
			evs: []harnessEvent{evAt(now, 40*time.Minute, evTurnStart), toolAt(now, 39*time.Minute, evToolStart, "AskUserQuestion", "q")}},
		{name: "idle after turn", want: StateIdle, detail: "idle",
			evs: []harnessEvent{evAt(now, 9*time.Minute, evTurnStart), evAt(now, 8*time.Minute, evTurnEnd)}},
		{name: "user-typed turn ended waits on user", want: StateWaiting, detail: "on the user",
			evs: []harnessEvent{func() harnessEvent { e := evAt(now, 9*time.Minute, evTurnStart); e.Origin = "user"; return e }(), evAt(now, 8*time.Minute, evTurnEnd)}},
		{name: "never prompted", want: StateIdle, detail: "never prompted",
			evs: []harnessEvent{evAt(now, 9*time.Minute, evSessionStart)}},
		{name: "process gone", want: StateDown, dead: true,
			evs: []harnessEvent{evAt(now, 9*time.Minute, evTurnStart)}},
		{name: "unread mail while idle", want: StateStuck, detail: "unread",
			evs: []harnessEvent{evAt(now, 9*time.Minute, evTurnStart), evAt(now, 8*time.Minute, evTurnEnd)},
			setup: func(slug string) {
				if _, err := db.Exec(`INSERT INTO bus_messages (id, created_at, kind, from_assignee, to_assignee, to_task_slug, body)
					VALUES (?, ?, 'message', 'user', 'user', ?, 'hi')`, "m-"+slug, now.Add(-5*time.Minute).Format(time.RFC3339), slug); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "fresh ask is waiting", want: StateWaiting, detail: "ask: ship A or B?",
			evs: []harnessEvent{evAt(now, 9*time.Minute, evTurnStart), evAt(now, 8*time.Minute, evTurnEnd)},
			setup: func(slug string) {
				if _, err := db.Exec(`INSERT INTO bus_messages (id, created_at, kind, from_assignee, from_task_slug, to_assignee, body)
					VALUES (?, ?, 'message', 'user', ?, 'user', 'ship A or B?')`, "a-"+slug, now.Add(-7*time.Minute).Format(time.RFC3339), slug); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "ask older than the last turn is stale", want: StateIdle,
			evs: []harnessEvent{evAt(now, 9*time.Minute, evTurnStart), evAt(now, 8*time.Minute, evTurnEnd)},
			setup: func(slug string) {
				if _, err := db.Exec(`INSERT INTO bus_messages (id, created_at, kind, from_assignee, from_task_slug, to_assignee, body)
					VALUES (?, ?, 'message', 'user', ?, 'user', 'old')`, "o-"+slug, now.Add(-20*time.Minute).Format(time.RFC3339), slug); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "waiting_on note", want: StateWaiting, detail: "waiting_on: DBA grant",
			evs: []harnessEvent{evAt(now, 9*time.Minute, evTurnStart), evAt(now, 8*time.Minute, evTurnEnd)},
			setup: func(slug string) {
				if _, err := db.Exec(`UPDATE tasks SET waiting_on='DBA grant' WHERE slug=?`, slug); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "done and idle", want: StateDone,
			evs: []harnessEvent{evAt(now, 9*time.Minute, evTurnStart), evAt(now, 8*time.Minute, evTurnEnd)},
			setup: func(slug string) {
				if _, err := db.Exec(`UPDATE tasks SET status='done', status_changed_at=? WHERE slug=?`, now.Add(-8*time.Minute).Format(time.RFC3339), slug); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "reopened after done", want: StateWorking, detail: "reopened after done",
			evs: []harnessEvent{evAt(now, 20*time.Minute, evTurnStart), evAt(now, 19*time.Minute, evTurnEnd), evAt(now, time.Minute, evTurnStart)},
			setup: func(slug string) {
				if _, err := db.Exec(`UPDATE tasks SET status='done', status_changed_at=? WHERE slug=?`, now.Add(-10*time.Minute).Format(time.RFC3339), slug); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "agy step", want: StateWorking, detail: "step",
			evs: []harnessEvent{evAt(now, 8*time.Minute, evTurnStart), evAt(now, 7*time.Minute, evStep)}},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			slug := "hs-" + strings.ReplaceAll(c.name, " ", "-")
			sid := "00000000-0000-0000-0000-" + strings.Repeat("0", 10) + string(rune('a'+i/10)) + string(rune('a'+i%10))
			mkBusTask(t, db, slug, sid)
			writeEvents(t, sid, now, c.evs...)
			if c.setup != nil {
				c.setup(slug)
			}
			alive = !c.dead
			tk, err := flowdb.GetTask(db, slug)
			if err != nil {
				t.Fatal(err)
			}
			got := evalTaskHarnessState(db, tk, now)
			if got.State != c.want || !strings.Contains(got.Detail, c.detail) {
				t.Errorf("state=%s detail=%q, want %s containing %q", got.State, got.Detail, c.want, c.detail)
			}
		})
	}
}

func TestHarnessStatusRecordTransitions(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	defer db.Close()
	oldAlive := harnessAlive
	harnessAlive = func(int) bool { return true }
	t.Cleanup(func() { harnessAlive = oldAlive })
	now := time.Now()
	sid := "11111111-0000-0000-0000-000000000001"
	mkBusTask(t, db, "rec", sid)
	writeEvents(t, sid, now, evAt(now, 10*time.Second, evTurnStart))
	if rc := cmdHarnessStatus([]string{"rec", "--record"}); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	writeEvents(t, sid, now, evAt(now, 10*time.Second, evTurnStart), evAt(now, time.Second, evTurnEnd))
	if rc := cmdHarnessStatus([]string{"rec", "--record"}); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	if rc := cmdHarnessStatus([]string{"rec", "--record"}); rc != 0 { // no change: no new line
		t.Fatalf("rc=%d", rc)
	}
	b, err := os.ReadFile(filepath.Join(harnessStateDir(), "transitions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 transitions, got %d:\n%s", len(lines), b)
	}
	var tr harnessTransition
	_ = json.Unmarshal([]byte(lines[1]), &tr)
	if tr.From != StateWorking || tr.To != StateIdle {
		t.Errorf("second transition %+v, want Working → Idle", tr)
	}
}

func TestRecordHarnessEventAppends(t *testing.T) {
	setupFlowRoot(t)
	oldPID := harnessPID
	harnessPID = func() int { return 777 }
	t.Cleanup(func() { harnessPID = oldPID })
	hookSessionID = "22222222-0000-0000-0000-000000000002"
	t.Cleanup(func() { hookSessionID = "" })
	recordHarnessEvent(evTurnStart, hookPayload{})
	recordHarnessEvent(evToolStart, hookPayload{ToolName: "Bash", ToolUseID: "t1"})
	recordHarnessEvent(evToolEnd, hookPayload{ToolName: "Bash", ToolUseID: "t1"})
	evs := readHarnessEvents(hookSessionID)
	if len(evs) != 3 || evs[0].PID != 777 || evs[1].PID != 0 || evs[1].Tool != "Bash" || evs[2].Kind != evToolEnd {
		t.Fatalf("events = %+v", evs)
	}
	r := replayHarnessEvents(evs)
	if !r.inTurn || len(r.open) != 0 {
		t.Errorf("replay: inTurn=%v open=%v", r.inTurn, r.open)
	}
}

func TestMessageWakeResumesOnlyDownSessions(t *testing.T) {
	setupFlowRoot(t)
	t.Setenv(wakeInlineEnv, "")
	db := openFlowDB(t)
	defer db.Close()
	t.Setenv(wakeOffEnv, "1") // no live push channel in tests
	now := time.Now()
	alive := false
	oldAlive, oldFind, oldResume := harnessAlive, harnessFindPID, doBackgroundResume
	harnessAlive = func(int) bool { return alive }
	harnessFindPID = func(string) int { return 0 }
	var resumed []string
	doBackgroundResume = func(slug, inject string) int {
		if inject != "" {
			t.Errorf("resume should deliver mail in its kickoff, got extra injection %q", inject)
		}
		resumed = append(resumed, slug)
		return 0
	}
	t.Cleanup(func() { harnessAlive, harnessFindPID, doBackgroundResume = oldAlive, oldFind, oldResume })

	mkBusTask(t, db, "down-one", "33333333-0000-0000-0000-000000000003")
	writeEvents(t, "33333333-0000-0000-0000-000000000003", now, evAt(now, time.Hour, evTurnEnd))
	if rc := cmdMessage([]string{"user/down-one", "hello", "--wake"}); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	if len(resumed) != 1 || resumed[0] != "down-one" {
		t.Fatalf("resumed=%v, want [down-one]", resumed)
	}

	alive = true
	mkBusTask(t, db, "live-one", "44444444-0000-0000-0000-000000000004")
	writeEvents(t, "44444444-0000-0000-0000-000000000004", now, evAt(now, time.Minute, evTurnEnd))
	if rc := cmdMessage([]string{"user/live-one", "hello", "--wake"}); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	alive = false
	mkBusTask(t, db, "done-one", "55555555-0000-0000-0000-000000000005")
	if _, err := db.Exec(`UPDATE tasks SET status='done' WHERE slug='done-one'`); err != nil {
		t.Fatal(err)
	}
	if rc := cmdMessage([]string{"user/done-one", "hello", "--wake"}); rc != 2 { // flow refuses mail to a done task
		t.Fatalf("rc=%d, want 2", rc)
	}
	if len(resumed) != 1 {
		t.Errorf("resumed=%v: live and done sessions must not be resumed", resumed)
	}
}

func TestToolInputSummaryAndTurnFacts(t *testing.T) {
	if got := toolInputSummary(json.RawMessage(`{"command":"terraform  apply -auto-approve","timeout":5}`)); got != "terraform apply" {
		t.Errorf("summary=%q", got)
	}
	if got := toolInputSummary(json.RawMessage(`{"cmd":["git","push"]}`)); got != "git push" {
		t.Errorf("codex argv summary=%q", got)
	}
	setupFlowRoot(t)
	db := openFlowDB(t)
	defer db.Close()
	oldAlive := harnessAlive
	harnessAlive = func(int) bool { return true }
	t.Cleanup(func() { harnessAlive = oldAlive })
	now := time.Now()
	sid := "66666666-0000-0000-0000-000000000006"
	mkBusTask(t, db, "facts", sid)
	ts := evAt(now, 3*time.Minute, evTurnStart)
	ts.Origin = "user"
	tool := toolAt(now, time.Minute, evToolStart, "Bash", "x")
	tool.Summary = "git push"
	writeEvents(t, sid, now, ts, tool)
	tk, _ := flowdb.GetTask(db, "facts")
	got := evalTaskHarnessState(db, tk, now)
	if got.TurnStartedAt == "" || got.LastUserTurnAt == "" || got.ToolInput != "git push" || got.ToolStartedAt == "" || got.TurnOrigin != "user" {
		t.Errorf("turn facts missing: %+v", got)
	}
}

// A secret in a tool call never reaches the event log or `status --json`,
// and the log is private (0600 in a 0700 dir).
func TestHarnessEventsNeverPersistSecrets(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	defer db.Close()
	oldPID, oldAlive := harnessPID, harnessAlive
	harnessPID = func() int { return 777 }
	harnessAlive = func(int) bool { return true }
	t.Cleanup(func() { harnessPID, harnessAlive = oldPID, oldAlive })
	sid := "77777777-0000-0000-0000-000000000007"
	hookSessionID = sid
	t.Cleanup(func() { hookSessionID = "" })
	mkBusTask(t, db, "secrets", sid)

	secrets := []string{"abc123SECRETbearer", "xoxp-1111-2222-abcdefSECRET", "ghp_ABCDEFGHIJKLMNOPQRSTUVwxyz",
		"sk-proj-SECRETabcdefghijklmnop", "hunter2SECRET"}
	cmds := []struct{ in, want string }{
		{`{"command":"curl -s -H \"Authorization: Bearer abc123SECRETbearer\" https://api.example.com/x"}`, "curl"},
		{`{"command":"SLACK_TOKEN=xoxp-1111-2222-abcdefSECRET python3 post.py"}`, "python3"},
		{`{"command":"echo ghp_ABCDEFGHIJKLMNOPQRSTUVwxyz | gh auth login --with-token"}`, "echo · gh auth login"},
		{`{"command":"export OPENAI_API_KEY=sk-proj-SECRETabcdefghijklmnop && git push origin main"}`, "export · git push origin"},
		{`{"cmd":["bash","-lc","mysql -phunter2SECRET -e 'select 1'"]}`, "mysql"},
		{`{"command":"terraform  apply -auto-approve"}`, "terraform apply"},
		{`{"url":"https://hooks.slack.com/services/T0/B0/xoxbSECRET?token=hunter2SECRET"}`, "hooks.slack.com"},
		{`{"file_path":"/Users/me/repo/main.go","content":"password=hunter2SECRET"}`, "/Users/me/repo/main.go"},
	}
	recordHarnessEvent(evTurnStart, hookPayload{})
	for i, c := range cmds {
		if got := toolInputSummary(json.RawMessage(c.in)); got != c.want {
			t.Errorf("summary(%s) = %q, want %q", c.in, got, c.want)
		}
		id := "t" + string(rune('a'+i))
		recordHarnessEvent(evToolStart, hookPayload{ToolName: "Bash", ToolUseID: id, ToolInput: json.RawMessage(c.in)})
	}
	path := harnessEventsPath(sid)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		if rc := cmdHarnessStatus([]string{"secrets", "--json"}); rc != 0 {
			t.Fatalf("rc=%d", rc)
		}
	})
	for _, s := range secrets {
		if strings.Contains(string(raw), s) {
			t.Errorf("event log holds secret %q:\n%s", s, raw)
		}
		if strings.Contains(out, s) {
			t.Errorf("status --json prints secret %q:\n%s", s, out)
		}
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("log mode %v, want 0600", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(filepath.Dir(path)); fi.Mode().Perm() != 0o700 {
		t.Errorf("events dir mode %v, want 0700", fi.Mode().Perm())
	}
}

// A log written before redaction (raw "input", mode 0644) is scrubbed on
// the first read: the input never surfaces and the file is rewritten 0600.
func TestHarnessEventsLegacyInputScrubbed(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	defer db.Close()
	oldAlive := harnessAlive
	harnessAlive = func(int) bool { return true }
	t.Cleanup(func() { harnessAlive = oldAlive })
	now := time.Now()
	sid := "88888888-0000-0000-0000-000000000008"
	mkBusTask(t, db, "legacy", sid)
	path := harnessEventsPath(sid)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := `{"ts":"` + now.Add(-time.Minute).UTC().Format(time.RFC3339Nano) + `","kind":"turn-start","pid":4242}` + "\n" +
		`{"ts":"` + now.Add(-10*time.Second).UTC().Format(time.RFC3339Nano) + `","kind":"tool-start","tool":"Bash","tool_id":"x","input":"curl -H Authorization: Bearer LEGACYSECRET"}` + "\n"
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	other := harnessEventsPath("99999999-0000-0000-0000-000000000009") // never read directly
	if err := os.WriteFile(other, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		if rc := cmdHarnessStatus([]string{"legacy", "--json"}); rc != 0 {
			t.Fatalf("rc=%d", rc)
		}
	})
	if strings.Contains(out, "LEGACYSECRET") {
		t.Errorf("status --json surfaced legacy input:\n%s", out)
	}
	if !strings.Contains(out, `"open_tool": "Bash"`) {
		t.Errorf("legacy events lost:\n%s", out)
	}
	for _, p := range []string{path, other} {
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), "LEGACYSECRET") || strings.Contains(string(b), `"input"`) {
			t.Errorf("%s still holds legacy input:\n%s", p, b)
		}
		if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v, want 0600", p, fi.Mode().Perm())
		}
	}
}

// An oversize log is compacted to a snapshot + tail that replays to the
// same state, and a replay never reads more than the cap.
func TestHarnessEventsCompaction(t *testing.T) {
	setupFlowRoot(t)
	oldMax, oldKeep, oldPID := harnessEventsMaxBytes, harnessEventsKeepTail, harnessPID
	harnessEventsMaxBytes, harnessEventsKeepTail = 4<<10, 10
	harnessPID = func() int { return 555 }
	t.Cleanup(func() { harnessEventsMaxBytes, harnessEventsKeepTail, harnessPID = oldMax, oldKeep, oldPID })
	sid := "aaaaaaaa-0000-0000-0000-00000000000a"
	hookSessionID = sid
	t.Cleanup(func() { hookSessionID = "" })

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	step := 0
	oldNow := harnessNow
	harnessNow = func() time.Time { step++; return base.Add(time.Duration(step) * time.Second) }
	t.Cleanup(func() { harnessNow = oldNow })

	rec := func(kind string, p hookPayload, origin string) {
		recordHarnessEventOrigin(kind, p, origin)
	}
	rec(evSessionStart, hookPayload{}, "")
	rec(evTurnStart, hookPayload{}, "user")
	// A long-open tool started early must survive compaction.
	rec(evToolStart, hookPayload{ToolName: "Agent", ToolUseID: "long", ToolInput: json.RawMessage(`{"command":"git push"}`)}, "")
	for i := 0; i < 200; i++ {
		id := "t" + strconv.Itoa(i)
		rec(evToolStart, hookPayload{ToolName: "Bash", ToolUseID: id}, "")
		rec(evToolEnd, hookPayload{ToolName: "Bash", ToolUseID: id}, "")
	}
	path := harnessEventsPath(sid)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() > harnessEventsMaxBytes {
		t.Fatalf("log not compacted: %d bytes > %d", fi.Size(), harnessEventsMaxBytes)
	}
	evs := readHarnessEvents(sid)
	if len(evs) == 0 || len(evs) > harnessEventsKeepTail+60 {
		t.Fatalf("replay read %d events", len(evs))
	}
	hasSnap := false
	for _, ev := range evs {
		hasSnap = hasSnap || ev.Kind == evSnapshot
	}
	if !hasSnap {
		t.Fatalf("no snapshot after compaction")
	}
	r := replayHarnessEvents(evs)
	if !r.inTurn || r.pid != 555 || r.turnOrigin != "user" || r.lastUserTurnAt.IsZero() ||
		len(r.open) != 1 || r.open[0].id != "long" || r.open[0].input != "git push" || r.last.Kind != evToolEnd {
		t.Errorf("compacted replay lost state: %+v", r)
	}
	if !r.turnStartAt.Equal(base.Add(2 * time.Second)) {
		t.Errorf("turnStartAt=%v", r.turnStartAt)
	}

	// A huge log that cannot be compacted (written behind the recorder's
	// back) is still read from its tail only.
	var b strings.Builder
	for i := 0; i < 2000; i++ {
		j, _ := json.Marshal(harnessEvent{TS: base.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano), Kind: evStep})
		b.Write(j)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(path), 0o500); err != nil { // compaction's rewrite fails
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(path), 0o700) })
	// (root ignores the dir mode and compacts; either way the read is bounded)
	if evs := readHarnessEvents(sid); len(evs) == 0 || len(evs) >= 2000 {
		t.Errorf("unbounded read: %d events", len(evs))
	}
}

// `flow list tasks --format tsv` carries state and state_detail columns.
func TestListTasksTSVStateDetail(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	defer db.Close()
	oldAlive := harnessAlive
	harnessAlive = func(int) bool { return true }
	t.Cleanup(func() { harnessAlive = oldAlive })
	now := time.Now()
	sid := "bbbbbbbb-0000-0000-0000-00000000000b"
	mkBusTask(t, db, "tsv-state", sid)
	writeEvents(t, sid, now, evAt(now, time.Minute, evTurnStart), toolAt(now, 30*time.Second, evToolStart, "Bash", "x"))
	out := captureStdout(t, func() {
		if rc := cmdList([]string{"tasks", "--format", "tsv"}); rc != 0 {
			t.Fatalf("rc=%d", rc)
		}
	})
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	header := strings.Split(lines[0], "\t")
	col := map[string]int{}
	for i, h := range header {
		col[h] = i
	}
	if _, ok := col["state_detail"]; !ok {
		t.Fatalf("no state_detail column: %v", header)
	}
	row := strings.Split(lines[1], "\t")
	if len(row) != len(header) {
		t.Fatalf("row has %d cols, header %d", len(row), len(header))
	}
	if row[col["state"]] != StateWorking || !strings.HasPrefix(row[col["state_detail"]], "tool Bash") {
		t.Errorf("state=%q detail=%q", row[col["state"]], row[col["state_detail"]])
	}
}

// FLOW_HARNESS_LIMITS applies to every surface: status, list and show agree.
func TestHarnessLimitsEnvSharedByStatusListShow(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	defer db.Close()
	oldAlive := harnessAlive
	harnessAlive = func(int) bool { return true }
	t.Cleanup(func() { harnessAlive = oldAlive })
	t.Setenv("FLOW_HARNESS_LIMITS", "model=10s")
	now := time.Now()
	sid := "cccccccc-0000-0000-0000-00000000000c"
	mkBusTask(t, db, "limits", sid)
	writeEvents(t, sid, now, evAt(now, 30*time.Second, evTurnStart)) // past 10s, well within the 5m default
	status := captureStdout(t, func() { _ = cmdHarnessStatus([]string{"limits", "--json"}) })
	list := captureStdout(t, func() { _ = cmdList([]string{"tasks", "--format", "json"}) })
	show := captureStdout(t, func() { _ = cmdShow([]string{"task", "limits"}) })
	for name, out := range map[string]string{"status": status, "list": list, "show": show} {
		if !strings.Contains(out, StateStuck) {
			t.Errorf("%s ignores FLOW_HARNESS_LIMITS (want %s):\n%s", name, StateStuck, out)
		}
	}
}

// Deferred FYIs and broadcasts never make an idle session Stuck; an
// actionable message does.
func TestHarnessStuckIgnoresDeferredFYI(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	defer db.Close()
	t.Setenv(wakeOffEnv, "1")
	oldAlive := harnessAlive
	harnessAlive = func(int) bool { return true }
	t.Cleanup(func() { harnessAlive = oldAlive })
	now := time.Now()
	sid := "dddddddd-0000-0000-0000-00000000000d"
	mkBusTask(t, db, "fyi-idle", sid)
	writeEvents(t, sid, now, evAt(now, time.Hour, evTurnStart), evAt(now, 50*time.Minute, evTurnEnd))
	for _, body := range []string{"fyi one", "fyi two"} {
		if rc := cmdMessage([]string{"user/fyi-idle", body}); rc != 0 {
			t.Fatalf("message rc=%d", rc)
		}
	}
	// Shape them as a watched broadcast and an FYI row (task mail is FYI
	// only as a broadcast today); both well past the mail limit.
	if _, err := db.Exec(`UPDATE bus_messages SET kind='broadcast' WHERE body='fyi two'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE bus_messages SET fyi=1 WHERE body='fyi one'`); err != nil {
		t.Fatal(err)
	}
	old := now.Add(-30 * time.Minute).UTC().Format(time.RFC3339)
	if _, err := db.Exec(`UPDATE bus_messages SET created_at=?`, old); err != nil {
		t.Fatal(err)
	}
	tk, _ := flowdb.GetTask(db, "fyi-idle")
	got := evalTaskHarnessState(db, tk, now)
	if got.State == StateStuck || got.MailUnread != 0 || got.MailFYI != 2 {
		t.Fatalf("FYI-only inbox: state=%s unread=%d fyi=%d (%s)", got.State, got.MailUnread, got.MailFYI, got.Detail)
	}
	if rc := cmdMessage([]string{"user/fyi-idle", "please act"}); rc != 0 {
		t.Fatal("message rc")
	}
	if _, err := db.Exec(`UPDATE bus_messages SET created_at=? WHERE body='please act'`, old); err != nil {
		t.Fatal(err)
	}
	got = evalTaskHarnessState(db, tk, now)
	if got.State != StateStuck || got.MailUnread != 1 {
		t.Fatalf("actionable mail: state=%s unread=%d (%s)", got.State, got.MailUnread, got.Detail)
	}
}

// Concurrent `status --record` runs record each transition exactly once.
func TestHarnessStatusRecordSerialized(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	defer db.Close()
	oldAlive := harnessAlive
	harnessAlive = func(int) bool { return true }
	t.Cleanup(func() { harnessAlive = oldAlive })
	now := time.Now()
	sid := "eeeeeeee-0000-0000-0000-00000000000e"
	mkBusTask(t, db, "rec-race", sid)
	writeEvents(t, sid, now, evAt(now, 10*time.Second, evTurnStart))
	oldWin := harnessRecordWindow
	harnessRecordWindow = func() { time.Sleep(20 * time.Millisecond) }
	t.Cleanup(func() { harnessRecordWindow = oldWin })
	var wg sync.WaitGroup
	_ = captureStdout(t, func() {
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if rc := cmdHarnessStatus([]string{"rec-race", "--record"}); rc != 0 {
					t.Errorf("rc=%d", rc)
				}
			}()
		}
		wg.Wait()
	})
	b, err := os.ReadFile(filepath.Join(harnessStateDir(), "transitions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if n := len(strings.Split(strings.TrimSpace(string(b)), "\n")); n != 1 {
		t.Fatalf("want 1 transition from 8 concurrent records, got %d:\n%s", n, b)
	}
}

// Concurrent --wake calls on a Down session resume it once; a stale claim
// (a waker that died) expires and a failed resume releases its claim.
func TestWakeResumeClaimsOncePerTask(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	defer db.Close()
	oldAlive, oldFind, oldResume, oldTTL := harnessAlive, harnessFindPID, doBackgroundResume, wakeResumeClaimTTL
	harnessAlive = func(int) bool { return false }
	harnessFindPID = func(string) int { return 0 }
	var mu sync.Mutex
	resumed, rc := 0, 0
	doBackgroundResume = func(slug, inject string) int {
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		resumed++
		return rc
	}
	t.Cleanup(func() {
		harnessAlive, harnessFindPID, doBackgroundResume, wakeResumeClaimTTL = oldAlive, oldFind, oldResume, oldTTL
	})
	now := time.Now()
	sid := "ffffffff-0000-0000-0000-00000000000f"
	mkBusTask(t, db, "wake-race", sid)
	writeEvents(t, sid, now, evAt(now, time.Hour, evTurnEnd))

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = wakeResume(db, &flowdb.BusMessage{ToTaskSlug: "wake-race", FromAssignee: busUser})
		}()
	}
	wg.Wait()
	if resumed != 1 {
		t.Fatalf("8 concurrent wakes resumed %d times, want 1", resumed)
	}
	if msg := wakeResume(db, &flowdb.BusMessage{ToTaskSlug: "wake-race", FromAssignee: busUser}); !strings.Contains(msg, "already resuming") || resumed != 1 {
		t.Fatalf("fresh claim not honoured: %q (resumed=%d)", msg, resumed)
	}
	wakeResumeClaimTTL = 0 // the claim is now stale
	rc = 1
	if msg := wakeResume(db, &flowdb.BusMessage{ToTaskSlug: "wake-race", FromAssignee: busUser}); !strings.Contains(msg, "resume failed") || resumed != 2 {
		t.Fatalf("stale claim blocked a resume: %q (resumed=%d)", msg, resumed)
	}
	wakeResumeClaimTTL, rc = time.Hour, 0
	if msg := wakeResume(db, &flowdb.BusMessage{ToTaskSlug: "wake-race", FromAssignee: busUser}); !strings.Contains(msg, "resumed wake-race") || resumed != 3 {
		t.Fatalf("a failed resume kept its claim: %q (resumed=%d)", msg, resumed)
	}
}

// failedAt is a turn-end an API error caused (Claude StopFailure).
func failedAt(now time.Time, ago time.Duration, errKind, msg string) harnessEvent {
	e := evAt(now, ago, evTurnEnd)
	e.PID, e.Error, e.ErrorMsg = 0, errKind, msg
	return e
}

// A turn killed by a usage limit fires StopFailure, not Stop. Before the
// recorder existed the turn never ended in the log and the session read
// Working for 5 minutes after every retry (each wake re-opened a turn that
// died at once), then Stuck on a "model step" — never the truth.
func TestHarnessStateFailedTurn(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	defer db.Close()
	now := time.Now()
	pinLiveness(t, true, nil)
	limitMsg := "You've hit your weekly limit · resets Dec 7 at 11:30am (Asia/Calcutta)"
	cases := []struct {
		name, want, detail string
		evs                []harnessEvent
		setup              func(slug string)
	}{
		{name: "usage limit ends the turn as Stuck", want: StateStuck, detail: "turn failed 1m ago: rate_limit (You've hit your weekly limit",
			evs: []harnessEvent{evAt(now, 2*time.Minute, evTurnStart), failedAt(now, time.Minute, "rate_limit", limitMsg)}},
		{name: "a retry that fails again stays Stuck", want: StateStuck, detail: "turn failed 10s ago: rate_limit",
			evs: []harnessEvent{evAt(now, 30*time.Minute, evTurnStart), failedAt(now, 30*time.Minute, "rate_limit", limitMsg),
				evAt(now, 11*time.Second, evTurnStart), failedAt(now, 10*time.Second, "rate_limit", limitMsg)}},
		{name: "failure outranks waiting_on", want: StateStuck, detail: "turn failed",
			evs: []harnessEvent{evAt(now, 2*time.Minute, evTurnStart), failedAt(now, time.Minute, "overloaded", "")},
			setup: func(slug string) {
				if _, err := db.Exec(`UPDATE tasks SET waiting_on='Rohit' WHERE slug=?`, slug); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "next turn clears the failure", want: StateWorking, detail: "model step",
			evs: []harnessEvent{evAt(now, 20*time.Minute, evTurnStart), failedAt(now, 19*time.Minute, "rate_limit", limitMsg),
				evAt(now, 10*time.Second, evTurnStart)}},
		{name: "a clean turn end after recovery is Idle", want: StateIdle, detail: "idle",
			evs: []harnessEvent{evAt(now, 20*time.Minute, evTurnStart), failedAt(now, 19*time.Minute, "rate_limit", limitMsg),
				evAt(now, 3*time.Minute, evTurnStart), evAt(now, 2*time.Minute, evTurnEnd)}},
		{name: "done task with a failed turn is Done", want: StateDone,
			evs: []harnessEvent{evAt(now, 2*time.Minute, evTurnStart), failedAt(now, time.Minute, "rate_limit", limitMsg)},
			setup: func(slug string) {
				if _, err := db.Exec(`UPDATE tasks SET status='done', status_changed_at=? WHERE slug=?`, now.Format(time.RFC3339), slug); err != nil {
					t.Fatal(err)
				}
			}},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			slug := "hf-" + strconv.Itoa(i)
			sid := "00000000-0000-0000-0000-0000000f00" + strconv.Itoa(10+i)
			mkBusTask(t, db, slug, sid)
			writeEvents(t, sid, now, c.evs...)
			if c.setup != nil {
				c.setup(slug)
			}
			tk, err := flowdb.GetTask(db, slug)
			if err != nil {
				t.Fatal(err)
			}
			got := evalTaskHarnessState(db, tk, now)
			if got.State != c.want || !strings.Contains(got.Detail, c.detail) {
				t.Errorf("state=%s detail=%q, want %s containing %q", got.State, got.Detail, c.want, c.detail)
			}
			if c.want == StateStuck && got.TurnError == "" {
				t.Errorf("turn_error not reported: %+v", got)
			}
		})
	}
}

// The failure survives log compaction (snapshot round trip).
func TestFailedTurnSurvivesSnapshot(t *testing.T) {
	now := time.Now()
	r := replayHarnessEvents([]harnessEvent{evAt(now, 2*time.Minute, evTurnStart), failedAt(now, time.Minute, "rate_limit", "limit")})
	back := replayHarnessEvents([]harnessEvent{snapshotOf(r)})
	if back.turnErr != "rate_limit" || back.turnErrMsg != "limit" || back.inTurn || back.pid != 4242 || !back.pidAt.Equal(r.pidAt) {
		t.Errorf("snapshot lost state: %+v", back)
	}
}

// `flow hook stop-failure` records a turn-end carrying the error; a plain
// Stop payload with an "error" key never does.
func TestHookStopFailureRecordsError(t *testing.T) {
	setupFlowRoot(t)
	t.Setenv(harnessEventsOffEnv, "")
	sid := "33333333-0000-0000-0000-000000000003"
	payload := `{"session_id":"` + sid + `","hook_event_name":"StopFailure","error":"rate_limit",` +
		`"last_assistant_message":"You've hit your weekly limit\n· resets Dec 7"}`
	if rc := runHookWithStdin(t, payload, "stop-failure"); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	evs := readHarnessEvents(sid)
	if len(evs) != 1 || evs[0].Kind != evTurnEnd || evs[0].Error != "rate_limit" ||
		evs[0].ErrorMsg != "You've hit your weekly limit · resets Dec 7" || evs[0].Origin != "" {
		t.Fatalf("events = %+v", evs)
	}
	// No error field: still a failure ("unknown").
	sid2 := "33333333-0000-0000-0000-000000000004"
	if rc := runHookWithStdin(t, `{"session_id":"`+sid2+`","hook_event_name":"StopFailure"}`, "stop-failure"); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	if evs := readHarnessEvents(sid2); len(evs) != 1 || evs[0].Error != "unknown" {
		t.Fatalf("events = %+v", evs)
	}
	hookSessionID = "33333333-0000-0000-0000-000000000005"
	t.Cleanup(func() { hookSessionID = "" })
	recordHarnessEvent(evTurnEnd, hookPayload{Error: "something"})
	if evs := readHarnessEvents(hookSessionID); len(evs) != 1 || evs[0].Error != "" {
		t.Fatalf("a plain turn-end recorded an error: %+v", evs)
	}
}

// pinLiveness pins harnessAlive / harnessFindPID / harnessProcInfo.
func pinLiveness(t *testing.T, alive bool, info func(int) (procInfo, bool)) {
	t.Helper()
	oldAlive, oldFind, oldInfo := harnessAlive, harnessFindPID, harnessProcInfo
	harnessAlive = func(int) bool { return alive }
	harnessFindPID = func(string) int { return 0 }
	if info == nil {
		info = func(int) (procInfo, bool) { return procInfo{}, false }
	}
	harnessProcInfo = info
	t.Cleanup(func() { harnessAlive, harnessFindPID, harnessProcInfo = oldAlive, oldFind, oldInfo })
}

// A recorded pid is proof of life only while it runs the process the hook
// saw: after the harness dies the kernel may hand its pid to anything (a
// background `python3 watch.py`, say), and kill(pid, 0) alone then reads
// the dead session as Working or Waiting forever.
func TestHarnessStatePIDReuseReadsDown(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	defer db.Close()
	now := time.Now()
	turnAt := now.Add(-time.Hour)
	cases := []struct {
		name   string
		start  time.Time
		known  bool
		want   string
		detail string
	}{
		{name: "same process", start: turnAt.Add(-2 * time.Hour), known: true, want: StateIdle},
		{name: "started within the slack", start: turnAt.Add(time.Second), known: true, want: StateIdle},
		{name: "pid reused after the recording", start: turnAt.Add(30 * time.Minute), known: true,
			want: StateDown, detail: "process 4242 gone (pid reused by Python)"},
		{name: "process table unknown", known: false, want: StateIdle},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pinLiveness(t, true, func(pid int) (procInfo, bool) {
				if pid != 4242 {
					t.Errorf("looked up pid %d", pid)
				}
				return procInfo{start: c.start, args: []string{"/opt/homebrew/Python.app/Contents/MacOS/Python", "-I", "watch.py"}}, c.known
			})
			slug := "hr-" + strconv.Itoa(i)
			sid := "00000000-0000-0000-0000-0000000e00" + strconv.Itoa(10+i)
			mkBusTask(t, db, slug, sid)
			writeEvents(t, sid, now, evAt(now, time.Hour, evTurnStart), evAt(now, 50*time.Minute, evTurnEnd))
			tk, err := flowdb.GetTask(db, slug)
			if err != nil {
				t.Fatal(err)
			}
			got := evalTaskHarnessState(db, tk, now)
			if got.State != c.want || !strings.Contains(got.Detail, c.detail) {
				t.Errorf("state=%s detail=%q, want %s containing %q", got.State, got.Detail, c.want, c.detail)
			}
		})
	}
}

// A stale tool-start (a background shell whose tool-end never came) does
// not keep a session Working past the tool limit.
func TestHarnessStateStaleOpenToolGoesStuck(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	defer db.Close()
	now := time.Now()
	pinLiveness(t, true, nil)
	mkBusTask(t, db, "hst-open", "00000000-0000-0000-0000-0000000d0001")
	writeEvents(t, "00000000-0000-0000-0000-0000000d0001", now, evAt(now, 2*time.Hour, evTurnStart),
		toolAt(now, 2*time.Hour, evToolStart, "Bash", "bg"))
	tk, _ := flowdb.GetTask(db, "hst-open")
	if got := evalTaskHarnessState(db, tk, now); got.State != StateStuck || !strings.Contains(got.Detail, "tool Bash open 2h00m") {
		t.Errorf("state=%s detail=%q, want Stuck on the open tool", got.State, got.Detail)
	}
}

func TestIsHarnessCommand(t *testing.T) {
	for _, c := range []struct {
		argv string
		want bool
	}{
		{"claude --resume 44482efa-6a45-47f0-b7c8-6464ebd33ade", true},
		{"claude bg-spare --bg-spare /tmp/x.sock", true},
		{"/Users/r/.local/share/claude/versions/2.1.337 --resume x", true},
		{"/opt/homebrew/bin/codex resume x", true},
		{"node /usr/local/lib/node_modules/@openai/codex/bin/codex.js resume x", true},
		{"agy --conversation x", true},
		{"/Applications/Antigravity.app/Contents/MacOS/Antigravity", true},
		{"prx --session x", true},
		{"python3 -I watch.py 44482efa-6a45-47f0-b7c8-6464ebd33ade", false},
		{"/Users/r/.claude/venv/bin/python watch.py x", false},
		{"/bin/zsh -c claude --resume x", false},
		{"tail -f /Users/r/.flow/harness/events/x.jsonl", false},
		{"node server.js", false},
		{"claudette x", false},
	} {
		if got := isHarnessCommand(strings.Fields(c.argv)); got != c.want {
			t.Errorf("isHarnessCommand(%q) = %v, want %v", c.argv, got, c.want)
		}
	}
}

// The argv fallback (no hook recorded a pid) ignores a non-harness
// process that carries the session id.
func TestIndexArgvSessionsSkipsNonHarness(t *testing.T) {
	sid := "44482efa-6a45-47f0-b7c8-6464ebd33ade"
	idx := map[string]int{}
	indexArgvSessions(idx, map[int]procInfo{
		100: {args: []string{"python3", "-I", "watch.py", sid}},
		200: {args: []string{"tail", "-f", sid}},
	})
	if pid, ok := idx[sid]; ok {
		t.Fatalf("watch.py/tail matched the session (pid %d)", pid)
	}
	indexArgvSessions(idx, map[int]procInfo{300: {args: []string{"claude", "--resume", strings.ToUpper(sid)}}})
	if idx[sid] != 300 {
		t.Fatalf("claude --resume not indexed: %v", idx)
	}
}

func TestParsePSStart(t *testing.T) {
	got, err := parsePSStart("Sat Dec  5 13:38:03 2026")
	if err != nil || got.Year() != 2026 || got.Day() != 5 || got.Hour() != 13 || got.Second() != 3 {
		t.Fatalf("parsePSStart = %v, %v", got, err)
	}
}

// The real process table parses: this test process is in it, started
// before now.
func TestHarnessProcTableFindsSelf(t *testing.T) {
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("no ps")
	}
	harnessProcs = nil
	p, ok := harnessProcTable()[os.Getpid()]
	if !ok {
		t.Fatal("own pid not in the process table")
	}
	if p.start.IsZero() || p.start.After(time.Now().Add(harnessPIDStartSlack)) || len(p.args) == 0 {
		t.Errorf("own row = %+v", p)
	}
}

// Claude's registry records procStart in UTC while ps prints local time:
// either reading of the same instant matches; another start does not.
func TestSameProcStart(t *testing.T) {
	start := time.Date(2026, 12, 5, 8, 6, 30, 0, time.UTC)
	local := start.In(time.Local).Format("Mon Jan _2 15:04:05 2006")
	for _, c := range []struct {
		reg  string
		want bool
	}{
		{"Sat Dec  5 08:06:30 2026", true}, // UTC, as Claude writes it
		{local, true},                      // local, as ps prints it
		{"Sat Dec  5 08:16:30 2026", false},
		{"garbage", true},
	} {
		if got := sameProcStart(c.reg, start); got != c.want {
			t.Errorf("sameProcStart(%q) = %v, want %v", c.reg, got, c.want)
		}
	}
}
