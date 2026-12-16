package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"flow/internal/flowdb"
	"flow/internal/harness"
)

// seedAutoChild makes parent + child, the child in a running auto run.
func seedAutoChild(t *testing.T) {
	t.Helper()
	setupFlowRoot(t)
	seedTask(t, "parent")
	seedTask(t, "child")
	db := openFlowDB(t)
	if _, err := db.Exec(`UPDATE tasks SET status='in-progress', session_id=? WHERE slug='parent'`, fakeSessionID("parent")); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE tasks SET parent_slug='parent' WHERE slug='child'`); err != nil {
		t.Fatal(err)
	}
	seedRunningAuto(t, "child", 4242)
}

// reportToParent inserts the child's `flow message user/parent` report.
func reportToParent(t *testing.T, at time.Time) {
	t.Helper()
	m := &flowdb.BusMessage{ID: newBusID(), CreatedAt: at.Format(time.RFC3339), Kind: "message",
		FromAssignee: busUser, FromTaskSlug: "child", ToAssignee: busUser, ToTaskSlug: "parent",
		Body: "pass done; see updates/x.md"}
	if err := flowdb.InsertBusMessage(openFlowDB(t), m); err != nil {
		t.Fatal(err)
	}
}

func parentInbox(t *testing.T) []string {
	t.Helper()
	msgs, err := pendingForIdentity(openFlowDB(t), busSender{Assignee: busUser, TaskSlug: "parent"})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range msgs {
		out = append(out, m.Body)
	}
	return out
}

// A re-dispatched auto child ends each pass by reporting to its parent and
// ending its turn without `flow done`. That is not a crash: the run
// finalizes idle, the parent gets no dead notice, and the child reads
// Waiting (not Down) once its process is gone. Real crashes still alert.
func TestAutoChildPassEnd(t *testing.T) {
	cases := []struct {
		name     string
		run      func(t *testing.T, sid string) error
		wantRun  string
		wantDead bool
	}{
		{name: "clean turn end after reporting", wantRun: autoRunIdle,
			run: func(t *testing.T, sid string) error {
				now := time.Now()
				reportToParent(t, now)
				writeEvents(t, sid, now, evAt(now, 0, evTurnStart), evAt(now, 0, evTurnEnd))
				return nil
			}},
		{name: "clean turn end without reporting", wantRun: "dead", wantDead: true,
			run: func(t *testing.T, sid string) error {
				now := time.Now()
				writeEvents(t, sid, now, evAt(now, 0, evTurnStart), evAt(now, 0, evTurnEnd))
				return nil
			}},
		{name: "report from an earlier run only", wantRun: "dead", wantDead: true,
			run: func(t *testing.T, sid string) error {
				now := time.Now()
				reportToParent(t, now.Add(-time.Hour))
				writeEvents(t, sid, now, evAt(now, 0, evTurnStart), evAt(now, 0, evTurnEnd))
				return nil
			}},
		{name: "turn failed after reporting", wantRun: "dead", wantDead: true,
			run: func(t *testing.T, sid string) error {
				now := time.Now()
				reportToParent(t, now)
				writeEvents(t, sid, now, evAt(now, 0, evTurnStart), failedAt(now, 0, "rate_limit", "limit"))
				return nil
			}},
		{name: "killed mid-turn after reporting", wantRun: "dead", wantDead: true,
			run: func(t *testing.T, sid string) error {
				now := time.Now()
				reportToParent(t, now)
				writeEvents(t, sid, now, evAt(now, 0, evTurnStart), toolAt(now, 0, evToolStart, "Bash", "t1"))
				return errors.New("signal: killed")
			}},
		{name: "harness exited non-zero after reporting", wantRun: "dead", wantDead: true,
			run: func(t *testing.T, sid string) error {
				now := time.Now()
				reportToParent(t, now)
				writeEvents(t, sid, now, evAt(now, 0, evTurnStart), evAt(now, 0, evTurnEnd))
				return errors.New("exit status 1")
			}},
		{name: "previous run's turn, none this run", wantRun: "dead", wantDead: true,
			run: func(t *testing.T, sid string) error {
				now := time.Now()
				reportToParent(t, now)
				writeEvents(t, sid, now, evAt(now, time.Hour, evTurnStart), evAt(now, time.Hour, evTurnEnd))
				return nil
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			seedAutoChild(t)
			stubAutoRunner(t, func(h harness.Harness, sid, prompt string, opts harness.LaunchOpts) error {
				return c.run(t, sid)
			})
			cmdAutoExec([]string{"child"})

			db := openFlowDB(t)
			child, err := flowdb.GetTask(db, "child")
			if err != nil {
				t.Fatal(err)
			}
			if got := child.AutoRunStatus.String; got != c.wantRun {
				t.Errorf("auto_run_status=%q, want %q", got, c.wantRun)
			}
			dead := false
			for _, b := range parentInbox(t) {
				if strings.Contains(b, "ended dead") {
					dead = true
				}
			}
			if dead != c.wantDead {
				t.Errorf("dead notice to parent=%v, want %v (inbox %q)", dead, c.wantDead, parentInbox(t))
			}

			pinLiveness(t, false, nil)
			st := evalTaskHarnessState(db, child, time.Now())
			want := StateDown
			if c.wantRun == autoRunIdle {
				want = StateWaiting
			}
			if st.State != want {
				t.Errorf("state=%s (%s), want %s", st.State, st.Detail, want)
			}
			if want == StateWaiting && !strings.Contains(st.Detail, "awaiting re-dispatch") {
				t.Errorf("detail=%q should say it awaits re-dispatch", st.Detail)
			}
		})
	}
}

// An idle-between-dispatches child reads Down again once that no longer
// holds: its parent closed (nobody will re-dispatch it), or the session
// ran again after the auto run (e.g. opened interactively) and died.
func TestIdleBetweenDispatchesFallsBackToDown(t *testing.T) {
	park := func(t *testing.T) (time.Time, string) {
		seedAutoChild(t)
		finished := time.Now().Add(-10 * time.Minute)
		db := openFlowDB(t)
		if _, err := db.Exec(`UPDATE tasks SET auto_run_status='idle', auto_run_pid=NULL, auto_run_finished=? WHERE slug='child'`,
			finished.Format(time.RFC3339)); err != nil {
			t.Fatal(err)
		}
		pinLiveness(t, false, nil)
		return finished, fakeSessionID("child")
	}
	eval := func(t *testing.T) taskHarnessState {
		db := openFlowDB(t)
		child, err := flowdb.GetTask(db, "child")
		if err != nil {
			t.Fatal(err)
		}
		return evalTaskHarnessState(db, child, time.Now())
	}

	t.Run("parked", func(t *testing.T) {
		_, sid := park(t)
		now := time.Now()
		writeEvents(t, sid, now, evAt(now, 15*time.Minute, evTurnStart), evAt(now, 11*time.Minute, evTurnEnd))
		if st := eval(t); st.State != StateWaiting {
			t.Errorf("state=%s (%s), want Waiting", st.State, st.Detail)
		}
		// Still resumable by `flow message --wake`: no process runs it.
		if claim, msg := claimWakeResume(openFlowDB(t), mustTask(t, "child")); claim == "" {
			t.Errorf("wake resume refused an idle child: %s", msg)
		}
	})
	t.Run("parent done", func(t *testing.T) {
		_, sid := park(t)
		now := time.Now()
		writeEvents(t, sid, now, evAt(now, 15*time.Minute, evTurnStart), evAt(now, 11*time.Minute, evTurnEnd))
		if _, err := openFlowDB(t).Exec(`UPDATE tasks SET status='done' WHERE slug='parent'`); err != nil {
			t.Fatal(err)
		}
		if st := eval(t); st.State != StateDown {
			t.Errorf("state=%s (%s), want Down", st.State, st.Detail)
		}
	})
	t.Run("session ran again after the run", func(t *testing.T) {
		_, sid := park(t)
		now := time.Now()
		writeEvents(t, sid, now, evAt(now, 15*time.Minute, evTurnStart), evAt(now, 11*time.Minute, evTurnEnd),
			evAt(now, 2*time.Minute, evTurnStart), evAt(now, time.Minute, evTurnEnd))
		if st := eval(t); st.State != StateDown {
			t.Errorf("state=%s (%s), want Down", st.State, st.Detail)
		}
	})
}

func mustTask(t *testing.T, slug string) *flowdb.Task {
	t.Helper()
	tk, err := flowdb.GetTask(openFlowDB(t), slug)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}
