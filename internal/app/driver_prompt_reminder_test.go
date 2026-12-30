package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func promptReminder(t *testing.T) string {
	t.Helper()
	return captureStdout(t, func() {
		if rc := cmdHookUserPromptSubmit(nil); rc != 0 {
			t.Fatalf("hook rc=%d", rc)
		}
	})
}

func setPromptRole(t *testing.T, slug, role string) {
	t.Helper()
	path := filepath.Join(os.Getenv("FLOW_ROOT"), "tasks", slug, "brief.md")
	if err := os.WriteFile(path, []byte("# "+slug+"\n\nRole: "+role+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDriverPromptReminderFromBriefOnEveryPrompt(t *testing.T) {
	setupFlowRoot(t)
	seedTask(t, "driver-slug")
	setPromptRole(t, "driver-slug", "driver, follow references/driver.md")
	bindSession(t, "driver-slug", "sid-driver-slug")
	want := "You are the DRIVER for driver-slug"
	for i := 0; i < 2; i++ {
		out := promptReminder(t)
		if !strings.Contains(out, want) {
			t.Errorf("prompt %d missing reminder %q:\n%s", i+1, want, out)
		}
	}
}

func TestDriverPromptReminderWhenTaskHasChildren(t *testing.T) {
	setupFlowRoot(t)
	seedTask(t, "parent-slug")
	seedTask(t, "child-slug")
	setPromptRole(t, "parent-slug", "worker")
	if _, err := openFlowDB(t).Exec(`UPDATE tasks SET parent_slug='parent-slug' WHERE slug='child-slug'`); err != nil {
		t.Fatal(err)
	}
	bindSession(t, "parent-slug", "sid-parent-slug")
	out := promptReminder(t)
	if !strings.Contains(out, "You are the DRIVER for parent-slug.") {
		t.Errorf("task with a child must get the reminder:\n%s", out)
	}
}

func TestDriverPromptReminderMatchesSessionStart(t *testing.T) {
	for _, tc := range []struct {
		name       string
		wantDriver bool
	}{
		{name: "plain", wantDriver: true},
		{name: "auto"},
		{name: "playbook"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupFlowRoot(t)
			slug := "bound-task"
			seedTask(t, slug)
			bindSession(t, slug, "sid-bound-task")
			if tc.name == "plain" {
				writeTaskBriefDM(t, slug, agreedBrief)
			} else {
				setPromptRole(t, slug, "driver")
			}
			if tc.name == "auto" {
				t.Setenv(autoRunEnvVar, slug)
			}
			if tc.name == "playbook" {
				db := openFlowDB(t)
				if _, err := db.Exec("UPDATE tasks SET kind='playbook_run' WHERE slug=?", slug); err != nil {
					t.Fatal(err)
				}
			}
			prompt := promptReminder(t)
			if got := strings.Contains(prompt, fmt.Sprintf(driverPromptReminder, slug)); got != tc.wantDriver {
				t.Errorf("driver reminder = %v, want %v: %s", got, tc.wantDriver, prompt)
			}
			if got := strings.Contains(prompt, "Stay within the brief."); got == tc.wantDriver {
				t.Errorf("brief-only anchor = %v, want %v: %s", got, !tc.wantDriver, prompt)
			}
		})
	}
}

func TestDriverPromptReminderUsesAntigravityInjection(t *testing.T) {
	setupFlowRoot(t)
	seedTask(t, "agy-driver")
	setPromptRole(t, "agy-driver", "driver")
	bindSession(t, "agy-driver", "agy-driver")
	withHookStdin(t, `{"conversationId":"agy-driver","invocationNum":0,"lastUserInput":"continue"}`, func() {
		out := promptReminder(t)
		if !strings.Contains(out, `"injectSteps"`) || !strings.Contains(out, "You are the DRIVER for agy-driver.") {
			t.Errorf("Antigravity injection missing reminder:\n%s", out)
		}
	})
}

func TestHeadlessClaudeBoundHooksStayWithinBrief(t *testing.T) {
	setupFlowRoot(t)
	seedTask(t, "bound-worker")
	bindSession(t, "bound-worker", "sid-bound-worker")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "sdk-cli")

	if out := sessionStartOutput(t); !strings.Contains(out, "bound-worker") || strings.Contains(out, driverRoleMarker) {
		t.Errorf("SessionStart must load the worker brief without driver guidance:\n%s", out)
	}
	if out := promptReminder(t); !strings.Contains(out, "Stay within the brief.") || strings.Contains(out, "You are the DRIVER") {
		t.Errorf("UserPromptSubmit must keep the worker on the brief:\n%s", out)
	}
}
