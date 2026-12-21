package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flow/internal/flowdb"
)

func TestReminderTickKeepsMigrationNotice(t *testing.T) {
	root := setupFlowRoot(t)
	openFlowDB(t)
	writeMigrationNotice(t, root, "pending notice\n")
	if Run([]string{"__remind-tick"}) != 0 {
		t.Error("scheduled tick failed")
	}
	if selfUpgradeTrigger("__remind-tick") {
		t.Error("scheduled tick can trigger binary upgrade")
	}
	if _, err := os.Stat(filepath.Join(root, flowdb.MigrationNoticeFile)); err != nil {
		t.Fatal(err)
	}
}

func TestReminderClockSeparatesRootsAndUpdatesPATH(t *testing.T) {
	home := t.TempDir()
	binDir := t.TempDir()
	log := filepath.Join(home, "launchctl.log")
	t.Setenv("CLOCK_LOG", log)
	if err := os.WriteFile(filepath.Join(binDir, "launchctl"), []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$CLOCK_LOG\"\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	root := t.TempDir()
	for _, dir := range []string{root, t.TempDir()} {
		if err := installLaunchdReminder(home, dir, "/opt/flow"); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir+":/usr/bin")
	if err := installLaunchdReminder(home, root, "/opt/flow"); err != nil {
		t.Fatal(err)
	}
	// Installing again with the same PATH must leave the loaded job alone.
	if err := installLaunchdReminder(home, root, "/opt/flow"); err != nil {
		t.Fatal(err)
	}
	paths, err := filepath.Glob(filepath.Join(home, "Library", "LaunchAgents", "*.plist"))
	if err != nil || len(paths) != 2 {
		t.Errorf("want two launch agents, got %v, %v", paths, err)
	}
	commands, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(commands), "bootout ") != 3 {
		t.Errorf("want three reloads: %s", commands)
	}
	for _, path := range paths {
		wantUpdated := filepath.Base(path) == reminderClockLabel(root)+".plist"
		data, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(data), "<string>__remind-tick</string>") || strings.Contains(string(data), ":/usr/bin") != wantUpdated {
			t.Errorf("unexpected job at %s: %s (%v)", path, data, err)
		}
	}
}

func TestLaunchdReminderReloadWaitsForTick(t *testing.T) {
	home, root, binDir := t.TempDir(), t.TempDir(), t.TempDir()
	probe := filepath.Join(home, "printed")
	t.Setenv("CLOCK_PROBE", probe)
	t.Setenv("PATH", binDir)
	script := "#!/bin/sh\nif [ \"$1\" = print ]; then : > \"$CLOCK_PROBE\"; fi\n"
	if err := os.WriteFile(filepath.Join(binDir, "launchctl"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	unlock, err := lockFile(filepath.Join(root, "reminder-tick.lock"))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func(result chan<- error) { result <- installLaunchdReminder(home, root, "/opt/flow") }(done)
	defer func() {
		if unlock != nil {
			unlock()
		}
		if done != nil {
			<-done
		}
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(probe); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("installer never probed the loaded job")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case err := <-done:
		done = nil
		t.Fatalf("reload finished while the tick lock was held: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	unlock()
	unlock = nil
	err = <-done
	done = nil
	if err != nil {
		t.Fatal(err)
	}
}

func TestReminderClockDisabledInTests(t *testing.T) {
	root := setupFlowRoot(t)
	t.Setenv("PATH", t.TempDir())
	if err := ensureReminderClock(root); err != nil {
		t.Fatalf("unstubbed test attempted to install a job: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "reminder-install.lock")); !os.IsNotExist(err) {
		t.Fatalf("scheduler installer ran in tests: %v", err)
	}
}
