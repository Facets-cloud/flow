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
		if !strings.Contains(inject, "flow inbox pop") {
			t.Errorf("inject %q lacks the inbox instruction", inject)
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
	if got := toolInputSummary(json.RawMessage(`{"command":"terraform  apply -auto-approve","timeout":5}`)); got != "terraform apply -auto-approve" {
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
	tool.Input = "git push"
	writeEvents(t, sid, now, ts, tool)
	tk, _ := flowdb.GetTask(db, "facts")
	got := evalTaskHarnessState(db, tk, now)
	if got.TurnStartedAt == "" || got.LastUserTurnAt == "" || got.ToolInput != "git push" || got.ToolStartedAt == "" || got.TurnOrigin != "user" {
		t.Errorf("turn facts missing: %+v", got)
	}
}
