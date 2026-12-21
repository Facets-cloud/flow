package app

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func readSettings(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read settings: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("parse settings: %v\nraw: %s", err, raw)
	}
	return m
}

func hookEventReferencesCommand(hooks map[string]any, event, command string) bool {
	entries, _ := hooks[event].([]any)
	return countMatchingHookEntries(entries, command) >= 1
}

func countMatchingHookEntries(entries []any, command string) int {
	n := 0
	for _, entry := range entries {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		inner, _ := m["hooks"].([]any)
		for _, h := range inner {
			hm, ok := h.(map[string]any)
			if !ok {
				continue
			}
			if cmd, _ := hm["command"].(string); cmd == command {
				n++
				break
			}
		}
	}
	return n
}

func expectedCommand(event string) string {
	switch event {
	case "SessionStart":
		return "flow hook session-start"
	case "UserPromptSubmit":
		return "flow hook user-prompt-submit"
	case "PreToolUse":
		return "flow hook pre-tool-use"
	case "Stop":
		return "flow hook stop"
	}
	return ""
}

// withTempHome redirects $HOME to a tempdir for the duration of the test.
func withTempHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	oldHome := os.Getenv("HOME")
	os.Setenv("HOME", dir)
	t.Cleanup(func() { os.Setenv("HOME", oldHome) })
	return dir
}

func TestSkillInstallWritesFile(t *testing.T) {
	home := withTempHome(t)

	rc := cmdSkill([]string{"install"})
	if rc != 0 {
		t.Fatalf("install rc=%d", rc)
	}
	path := filepath.Join(home, ".claude", "skills", "flow", "SKILL.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(data), "name: flow") {
		t.Errorf("installed skill missing frontmatter 'name: flow'")
	}
	if !strings.Contains(string(data), "---") {
		t.Errorf("installed skill missing YAML frontmatter delimiters")
	}
}

func TestSkillInstallErrorsOnExisting(t *testing.T) {
	withTempHome(t)
	if rc := cmdSkill([]string{"install"}); rc != 0 {
		t.Fatalf("first install rc=%d", rc)
	}
	if rc := cmdSkill([]string{"install"}); rc == 0 {
		t.Errorf("second install without --force should fail, got rc=%d", rc)
	}
}

func TestSkillInstallForceOverwrites(t *testing.T) {
	home := withTempHome(t)
	path := filepath.Join(home, ".claude", "skills", "flow", "SKILL.md")

	// Pre-create something different.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("something else"), 0o644); err != nil {
		t.Fatal(err)
	}

	if rc := cmdSkill([]string{"install", "--force"}); rc != 0 {
		t.Fatalf("install --force rc=%d", rc)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) == "something else" {
		t.Error("install --force did not overwrite existing file")
	}
}

func TestSkillUpdateIsForceInstall(t *testing.T) {
	withTempHome(t)
	if rc := cmdSkill([]string{"install"}); rc != 0 {
		t.Fatalf("first install rc=%d", rc)
	}
	// `update` should succeed even though file exists.
	if rc := cmdSkill([]string{"update"}); rc != 0 {
		t.Errorf("update rc=%d, want 0", rc)
	}
}

func TestSkillUninstallRemovesDir(t *testing.T) {
	home := withTempHome(t)
	if rc := cmdSkill([]string{"install"}); rc != 0 {
		t.Fatalf("install rc=%d", rc)
	}
	dir := filepath.Join(home, ".claude", "skills", "flow")
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("skill dir missing after install: %v", err)
	}
	if rc := cmdSkill([]string{"uninstall"}); rc != 0 {
		t.Fatalf("uninstall rc=%d", rc)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("skill dir still present after uninstall: %v", err)
	}
}

func TestSkillUninstallIdempotent(t *testing.T) {
	withTempHome(t)
	// Nothing installed — uninstall should still succeed.
	if rc := cmdSkill([]string{"uninstall"}); rc != 0 {
		t.Errorf("uninstall on empty home rc=%d", rc)
	}
}

// TestSkillInstallWritesBothHooks verifies install wires up BOTH the
// SessionStart hook and the UserPromptSubmit drift/close-out hook into
// ~/.claude/settings.json.
func TestSkillUnknownSubcommand(t *testing.T) {
	if rc := cmdSkill([]string{"wat"}); rc != 2 {
		t.Errorf("unknown subcommand rc=%d, want 2", rc)
	}
	if rc := cmdSkill(nil); rc != 2 {
		t.Errorf("missing subcommand rc=%d, want 2", rc)
	}
}

// TestSkillReferencesAreReachable pins the split's no-orphan property:
// every references/<x>.md file must be pointed at from the resident core
// (SKILL.md) so the model always knows the file exists and when to load
// it. A reference nobody points to is dead weight the model never reads.
func TestSkillReferencesAreReachable(t *testing.T) {
	main, err := fs.ReadFile(skillFiles(), "SKILL.md")
	if err != nil {
		t.Fatalf("read SKILL.md: %v", err)
	}
	core := string(main)
	refs, err := fs.Glob(skillFiles(), "references/*.md")
	if err != nil {
		t.Fatalf("glob references: %v", err)
	}
	for _, r := range refs {
		if !strings.Contains(core, r) {
			t.Errorf("reference %q is not pointed at from SKILL.md — orphaned", r)
		}
	}

	rootRef := regexp.MustCompile(`references/[a-zA-Z0-9_-]+[.]md`)
	relativeLink := regexp.MustCompile(`\]\(([a-zA-Z0-9_./-]+[.]md)(?:#[^)]*)?\)`)
	for _, name := range append([]string{"SKILL.md"}, refs...) {
		contents, err := fs.ReadFile(skillFiles(), name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for _, target := range rootRef.FindAllString(string(contents), -1) {
			if _, err := fs.Stat(skillFiles(), target); err != nil {
				t.Errorf("%s points to %s: %v", name, target, err)
			}
		}
		for _, link := range relativeLink.FindAllStringSubmatch(string(contents), -1) {
			if _, err := fs.Stat(skillFiles(), path.Join(path.Dir(name), link[1])); err != nil {
				t.Errorf("%s links to %s: %v", name, link[1], err)
			}
		}
	}
}

// TestSkillCoreIsLean guards the trim: SKILL.md is loaded resident by the
// Skill tool and re-billed as cached tokens on every turn, so its size is
// the dominant cost. This ceiling prevents a future edit from silently
// re-inflating the resident core back toward the pre-split ~110 KB. The
// reference files carry no such ceiling — they're paid only when read.
func TestSkillCoreIsLean(t *testing.T) {
	main, err := fs.ReadFile(skillFiles(), "SKILL.md")
	if err != nil {
		t.Fatalf("read SKILL.md: %v", err)
	}
	const ceiling = 36941 // bytes, including 2 KiB of headroom
	if len(main) > ceiling {
		t.Errorf("SKILL.md is %d bytes, over the %d-byte lean-core ceiling; "+
			"move rarely-used workflows into references/ instead of growing the resident core", len(main), ceiling)
	}
}

func TestPlaybookRunBootstrapMentionsPersistAdjustments(t *testing.T) {
	prompt := buildPlaybookRunBootstrapPrompt("p--2026-04-30-10-30", "p", false)
	for _, want := range []string{
		"adjusts the playbook",
		"AskUserQuestion",
		"Persist to playbook",
		"playbooks/p/brief.md",
		"frozen snapshot",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("playbook-run bootstrap prompt missing %q; got:\n%s", want, prompt)
		}
	}
}
