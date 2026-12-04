package app

import (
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
	want := "You are the DRIVER for driver-slug. Stay available for user input; delegate work to auto children unless it is very trivial (a quick read/lookup)."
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

func TestPlainTaskGetsNoDriverPromptReminder(t *testing.T) {
	setupFlowRoot(t)
	seedTask(t, "plain-slug")
	setPromptRole(t, "plain-slug", "worker")
	bindSession(t, "plain-slug", "sid-plain-slug")
	out := promptReminder(t)
	if strings.Contains(out, "You are the DRIVER for plain-slug.") {
		t.Errorf("plain task got a driver reminder:\n%s", out)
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
