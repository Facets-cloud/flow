package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flow/internal/flowdb"
)

func TestBareMessageResolvesOpenTask(t *testing.T) {
	setupFlowRoot(t)
	t.Setenv(wakeOffEnv, "1")
	db := openFlowDB(t)
	mkBusTask(t, db, "target", "")
	out := captureStdout(t, func() {
		if rc := cmdMessage([]string{"target", "check again", "--wake"}); rc != 0 {
			t.Errorf("task message exit %d", rc)
		}
	})
	taskMail, err := flowdb.PendingForTask(db, "target")
	if err != nil || len(taskMail) != 1 || taskMail[0].Body != "check again" ||
		!strings.Contains(out, "messaged session user/target") || !strings.Contains(out, "wake: not resumed") {
		t.Errorf("task mail=%v err=%v output=%q", taskMail, err, out)
	}
}

func TestAddAndAutoRejectFlagsInNamePosition(t *testing.T) {
	setupFlowRoot(t)
	for _, kind := range []string{"task", "project", "playbook", "owner", "auto"} {
		t.Run(kind, func(t *testing.T) {
			args := []string{"add", kind}
			if kind == "auto" {
				args = []string{"auto"}
			}
			args = append(args, "--slug", "example-"+kind, "--work-dir", t.TempDir(), "Example")
			if rc := Run(args); rc != 2 {
				t.Fatalf("exit=%d, want usage error", rc)
			}
		})
	}
}

func TestReminderNotifiesHumanWhenTaskCannotResume(t *testing.T) {
	for _, kind := range []string{"in", "when"} {
		t.Run(kind, func(t *testing.T) {
			var tick func()
			if kind == "when" {
				db, dir := armTestCheck(t, "cat flag 2>/dev/null || true")
				if err := os.WriteFile(filepath.Join(dir, "flag"), []byte("DONE\n"), 0600); err != nil {
					t.Fatal(err)
				}
				tick = func() { forceCheckTick(t, db) }
			} else {
				setupFlowRoot(t)
				stubReminderClock(t)
				t.Setenv(wakeOffEnv, "1")
				db := openFlowDB(t)
				mkBusTask(t, db, "check", "")
				if rc := Run([]string{"remind", "in", "1m", "--task", "check", "--with", "check again"}); rc != 0 {
					t.Fatalf("set reminder exit %d", rc)
				}
				if _, err := db.Exec("UPDATE reminders SET ring_at = ?", time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)); err != nil {
					t.Fatal(err)
				}
				tick = func() {
					if rc := Run([]string{"__remind-tick"}); rc != 0 {
						t.Fatalf("tick exit %d", rc)
					}
				}
			}
			tick()
			tick()
			rows, err := flowdb.PendingForHuman(openFlowDB(t), busUser)
			if err != nil || len(rows) != 1 {
				t.Fatalf("human messages=%v err=%v, want one notice", rows, err)
			}
			for _, part := range []string{`"check"`, "check again", "task is not active"} {
				if !strings.Contains(rows[0].Body, part) {
					t.Errorf("missing %q in %q", part, rows[0].Body)
				}
			}
		})
	}
}

func TestAutoAndReminderRequireBindingInAnAgentChat(t *testing.T) {
	for _, tc := range []struct {
		name, env            string
		bound, owner, refuse bool
	}{
		{name: "terminal"},
		{name: "codex", env: "CODEX_THREAD_ID", refuse: true},
		{name: "claude", env: "CLAUDE_CODE_SESSION_ID", refuse: true},
		{name: "antigravity", env: "ANTIGRAVITY_CONVERSATION_ID", refuse: true},
		{name: "bound", env: "CODEX_THREAD_ID", bound: true},
		{name: "owner", env: "CODEX_THREAD_ID", owner: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupFlowRoot(t)
			stubReminderClock(t)
			t.Setenv(wakeOffEnv, "1")
			db := openFlowDB(t)
			mkBusTask(t, db, "target", "")
			mkBusTask(t, db, "existing", "other-session")
			if tc.bound {
				mkBusTask(t, db, "current", "current-session")
			}
			if tc.env != "" {
				t.Setenv(tc.env, "current-session")
			}
			if tc.owner {
				t.Setenv(ownerTickEnvVar, "1")
			}
			brief := filepath.Join(t.TempDir(), "brief.md")
			if err := os.WriteFile(brief, []byte("Check the result."), 0600); err != nil {
				t.Fatal(err)
			}
			calls, _, _, _, _ := stubAutoLauncher(t, 4242)
			var auto, remind int
			out := stderrOf(t, func() {
				auto = Run([]string{"auto", "Child", "--brief", brief, "--harness", "claude"})
				remind = Run([]string{"remind", "in", "1m", "--task", "target", "--with", "check again"})
			})
			if tc.refuse {
				if auto == 0 || remind == 0 || *calls != 0 {
					t.Errorf("auto exit=%d reminder exit=%d launches=%d, want both refused", auto, remind, *calls)
				}
				for _, part := range []string{"flow add task", "flow do --here", "retry"} {
					if strings.Count(out, part) != 2 {
						t.Errorf("want %q in both errors, got %q", part, out)
					}
				}
				assertNoReminders(t)
				if rc := Run([]string{"remind", "in", "1m", "--task", "existing", "--with", "check again"}); rc != 0 {
					t.Errorf("reminder for existing session exit=%d", rc)
				}
			} else if auto != 0 || remind != 0 {
				t.Errorf("auto exit=%d reminder exit=%d stderr=%q", auto, remind, out)
			}
		})
	}
}

func TestBareMessageRejectsUnknownNames(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	for _, slug := range []string{"task", "release", "releases", "release-x", "closed"} {
		mkBusTask(t, db, slug, "")
	}
	if err := flowdb.AddPeer(db, &flowdb.Peer{Name: "release-y", Connector: "fixture", At: "test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE tasks SET assignee='release-z', archived_at=? WHERE slug='closed'", flowdb.NowISO()); err != nil {
		t.Fatal(err)
	}
	for _, flags := range [][]string{nil, {"--wake"}, {"--urgent"}, {"--options", "Yes|No"}} {
		var rc int
		out := stderrOf(t, func() {
			rc = cmdMessage(append([]string{"releasee", "check again"}, flags...))
		})
		if rc != 2 || !strings.Contains(out, "nobody by that name") ||
			!strings.Contains(out, "user/release") || strings.Count(out, "flow message ") != 3 {
			t.Errorf("flags=%v exit=%d stderr=%q", flags, rc, out)
		}
	}
	var rc int
	out := stderrOf(t, func() { rc = cmdMessage([]string{"taks", "check again"}) })
	if rc != 2 || !strings.Contains(out, `flow message user/task "..."`) {
		t.Errorf("transposed name exit=%d stderr=%q", rc, out)
	}

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM bus_messages").Scan(&count); err != nil || count != 0 {
		t.Fatalf("stored messages=%d err=%v", count, err)
	}
}

func TestBareMessageRejectsClosedTasksWithRecovery(t *testing.T) {
	setupFlowRoot(t)
	db := openFlowDB(t)
	mkBusTask(t, db, "finished", "finished-session")
	mkBusTask(t, db, "archived", "")
	if _, err := db.Exec("UPDATE tasks SET status='done', assignee='teammate' WHERE slug='finished'"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE tasks SET archived_at=? WHERE slug='archived'", flowdb.NowISO()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		slug string
		want []string
	}{
		{"finished", []string{"done", "flow update task finished --status in-progress", `flow message teammate/finished "..." --wake`}},
		{"archived", []string{"archived", "flow unarchive archived", "flow do archived", `flow message user/archived "..." --wake`}},
	} {
		var rc int
		out := stderrOf(t, func() { rc = cmdMessage([]string{tc.slug, "check again", "--wake"}) })
		if rc != 2 {
			t.Errorf("%s exit=%d stderr=%q", tc.slug, rc, out)
		}
		for _, part := range tc.want {
			if !strings.Contains(out, part) {
				t.Errorf("%s missing %q in %q", tc.slug, part, out)
			}
		}
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM bus_messages").Scan(&count); err != nil || count != 0 {
		t.Fatalf("stored messages=%d err=%v", count, err)
	}
}

func TestMessageShowsNextStepForUndeliveredTaskMail(t *testing.T) {
	setupFlowRoot(t)
	t.Setenv(wakeOffEnv, "1")
	db := openFlowDB(t)
	const sid = "00000000-0000-4000-8000-000000000001"
	mkBusTask(t, db, "down", sid)
	mkBusTask(t, db, "backlog", "")
	oldAlive, oldFind := harnessAlive, harnessFindPID
	t.Cleanup(func() { harnessAlive, harnessFindPID = oldAlive, oldFind })
	harnessAlive = func(int) bool { return false }
	harnessFindPID = func(string) int { return 0 }
	now := time.Now()
	writeEvents(t, sid, now, evAt(now, time.Hour, evTurnEnd))

	for _, tc := range []struct {
		slug string
		wake bool
		want string
	}{
		{"down", false, `flow message user/down "..." --wake`},
		{"backlog", false, "flow do backlog"},
		{"backlog", true, "flow do backlog"},
	} {
		out := captureStdout(t, func() {
			args := []string{tc.slug, "check again"}
			if tc.wake {
				args = append(args, "--wake")
			}
			if rc := cmdMessage(args); rc != 0 {
				t.Errorf("message %s exit=%d", tc.slug, rc)
			}
		})
		if !strings.Contains(out, "Not delivered yet") || !strings.Contains(out, tc.want) ||
			(tc.slug == "backlog" && strings.Contains(out, `"..." --wake`)) {
			t.Errorf("%+v output=%q", tc, out)
		}
	}
}
