package antigravity

import (
	"os"
	"path/filepath"
	"testing"

	"flow/internal/harness"
)

func TestTrustWorkspaceAppendsOnce(t *testing.T) {
	home := withHome(t)
	root := t.TempDir()
	cwd := filepath.Join(root, "tasks", "demo", "workspace")
	settings := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	for _, dir := range []string{cwd, filepath.Dir(settings)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const original = "{\n  \"other\" : { \"number\": 12345678901234567890 },\n  \"trustedWorkspaces\": [\"/keep\"]\n}\n"
	if err := os.WriteFile(settings, []byte(original), 0o640); err != nil {
		t.Fatal(err)
	}
	truster, ok := New().(harness.WorkspaceTruster)
	if !ok {
		t.Fatal("Antigravity does not implement workspace trust")
	}
	for _, wantChanged := range []bool{true, false} {
		changed, err := truster.TrustWorkspace(root, cwd)
		if err != nil || changed != wantChanged {
			t.Fatalf("changed = %t, err = %v; want %t", changed, err, wantChanged)
		}
	}
	canonical, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"other\" : { \"number\": 12345678901234567890 },\n  \"trustedWorkspaces\": [\"/keep\",\"" + canonical + "\"]\n}\n"
	got, err := os.ReadFile(settings)
	if err != nil || string(got) != want {
		t.Fatalf("settings = %s, err = %v; want %s", got, err, want)
	}
}

func TestTrustWorkspaceSkipsIneligibleFolders(t *testing.T) {
	home := withHome(t)
	root := t.TempDir()
	tasks := filepath.Join(root, "tasks")
	outside := t.TempDir()
	repo := filepath.Join(tasks, "repo", "workspace")
	escape := filepath.Join(tasks, "escape")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, escape); err != nil {
		t.Fatal(err)
	}
	truster, ok := New().(harness.WorkspaceTruster)
	if !ok {
		t.Fatal("Antigravity does not implement workspace trust")
	}
	for _, dir := range []string{outside, repo, escape, tasks} {
		if changed, err := truster.TrustWorkspace(root, dir); changed || err != nil {
			t.Fatalf("%s: changed = %t, err = %v", dir, changed, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".gemini")); !os.IsNotExist(err) {
		t.Fatalf("ineligible folders touched configuration: %v", err)
	}
}
