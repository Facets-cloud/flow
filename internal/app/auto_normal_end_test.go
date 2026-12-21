package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"flow/internal/harness"
)

// endRunner stubs the headless harness: it writes the run's hook events
// (as the real hooks would) and returns err as the harness exit.
func endRunner(t *testing.T, err error, evs ...string) {
	t.Helper()
	stubAutoRunner(t, func(h harness.Harness, sessionID, prompt string, opts harness.LaunchOpts) error {
		now := time.Now()
		var hs []harnessEvent
		for i, k := range evs {
			e := harnessEvent{TS: now.Add(time.Duration(i) * time.Millisecond).UTC().Format(time.RFC3339Nano), Kind: k}
			if k == "turn-end-error" {
				e.Kind, e.Error = evTurnEnd, "rate_limit"
			}
			hs = append(hs, e)
		}
		if len(hs) > 0 {
			writeEvents(t, sessionID, now, hs...)
		}
		return err
	})
}

// A run that exits 0 after a normal turn end, without `flow done`, is the
// normal end of an ongoing task's run: recorded 'ended', no human mail.
func TestAutoRunNormalEndIsQuiet(t *testing.T) {
	root := setupFlowRoot(t)
	seedDeadPingTask(t, root, "ongoing")
	endRunner(t, nil, evTurnStart, evToolStart, evToolEnd, evTurnEnd)

	if rc := cmdAutoExec([]string{"ongoing"}); rc != 0 {
		t.Fatalf("rc=%d", rc)
	}
	if rows := deadPingRows(t); len(rows) != 0 {
		t.Fatalf("normal end mailed: %+v", rows)
	}
	got := taskStatus(t, "ongoing")
	if got.AutoRunStatus.String != "ended" || !got.AutoRunFinished.Valid || got.AutoRunPID.Valid {
		t.Errorf("auto_run=%q finished=%v pid=%v, want ended+finished+no pid",
			got.AutoRunStatus.String, got.AutoRunFinished, got.AutoRunPID)
	}
	if !got.AutoRunLog.Valid || got.AutoRunLog.String == "" {
		t.Error("auto_run_log lost")
	}
}

// Every abnormal ending still reads 'dead' and mails the human.
func TestAutoRunAbnormalEndMails(t *testing.T) {
	cases := []struct {
		name string
		err  error
		evs  []string
	}{
		{"non-zero exit after a turn end", errors.New("exit status 1"), []string{evTurnStart, evTurnEnd}},
		{"killed by a signal mid-turn", errors.New("signal: killed"), []string{evTurnStart, evToolStart}},
		{"exit 0 but no final turn", nil, []string{evTurnStart, evToolStart}},
		{"exit 0 with no events at all", nil, nil},
		{"exit 0 after a failed turn", nil, []string{evTurnStart, "turn-end-error"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := setupFlowRoot(t)
			seedDeadPingTask(t, root, "crashy")
			endRunner(t, c.err, c.evs...)
			cmdAutoExec([]string{"crashy"})
			if got := taskStatus(t, "crashy"); got.AutoRunStatus.String != "dead" {
				t.Errorf("auto_run=%q, want dead", got.AutoRunStatus.String)
			}
			rows := deadPingRows(t)
			if len(rows) != 1 || rows[0].toS != "" || !strings.Contains(rows[0].body, "died without finishing") {
				t.Errorf("want one human dead notice, got %+v", rows)
			}
		})
	}
}

// A turn end left over from an earlier run is no proof this run ended
// normally.
func TestAutoRunStaleTurnEndIsAbnormal(t *testing.T) {
	root := setupFlowRoot(t)
	seedDeadPingTask(t, root, "stale")
	old := time.Now().Add(-time.Hour)
	writeEvents(t, fakeSessionID("stale"), old, evAt(old, 0, evTurnStart), evAt(old, -time.Second, evTurnEnd))
	stubAutoRunner(t, func(harness.Harness, string, string, harness.LaunchOpts) error { return nil })
	cmdAutoExec([]string{"stale"})
	if got := taskStatus(t, "stale"); got.AutoRunStatus.String != "dead" {
		t.Errorf("auto_run=%q, want dead", got.AutoRunStatus.String)
	}
}

// A parented child that ends cleanly without closing: no human mail, but
// the parent hears it stopped. A child that crashes keeps the dead notice.
func TestAutoRunChildEndNotifiesParentOnly(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"clean", nil, "exited cleanly"},
		{"crash", errors.New("exit status 2"), "ended dead"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := setupFlowRoot(t)
			db := openFlowDB(t)
			mkBusTask(t, db, "papa", "sid-papa")
			seedDeadPingTask(t, root, "kid")
			if _, err := db.Exec(`UPDATE tasks SET parent_slug='papa' WHERE slug='kid'`); err != nil {
				t.Fatal(err)
			}
			endRunner(t, c.err, evTurnStart, evTurnEnd)
			cmdAutoExec([]string{"kid"})
			rows := deadPingRows(t)
			if len(rows) != 1 || rows[0].toS != "papa" || !strings.Contains(rows[0].body, c.want) {
				t.Fatalf("want one parent notice containing %q, got %+v", c.want, rows)
			}
		})
	}
}

func TestRunEndedNormally(t *testing.T) {
	setupFlowRoot(t)
	sid := "00000000-0000-0000-0000-0000000a0001"
	start := time.Now()
	writeEvents(t, sid, start, evAt(start, -time.Second, evTurnStart), evAt(start, -2*time.Second, evTurnEnd))
	if !runEndedNormally(nil, sid, start) {
		t.Error("clean exit after a turn end should be normal")
	}
	if runEndedNormally(errors.New("exit status 1"), sid, start) {
		t.Error("non-zero exit must be abnormal")
	}
	if runEndedNormally(nil, "", start) {
		t.Error("no session id must be abnormal")
	}
}
