package claude

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEncodeCwdWithSpace(t *testing.T) {
	const cwd = "/tmp/has space"
	const want = "-tmp-has-space"
	if got := EncodeCwd(cwd); got != want {
		t.Errorf("EncodeCwd(%q) = %q, want %q", cwd, got, want)
	}
}

func TestValidateSessionWithSpaceInWorkDir(t *testing.T) {
	const cwd = "/tmp/has space"
	const sessionID = "658bf2be-5ae3-4842-a8a4-e0d0b785514d"
	home := t.TempDir()
	t.Setenv("HOME", home)

	projectDir := filepath.Join(home, ".claude", "projects", "-tmp-has-space")
	if err := os.MkdirAll(projectDir, 0o700); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(projectDir, sessionID+".jsonl")
	if err := os.WriteFile(transcript, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := New().ValidateSession(cwd, sessionID); err != nil {
		t.Errorf("ValidateSession(%q, %q) = %v, want nil", cwd, sessionID, err)
	}
}
