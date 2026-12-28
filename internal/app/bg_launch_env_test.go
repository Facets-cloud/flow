package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"flow/internal/harness"
	"flow/internal/harness/claude"
	"flow/internal/harness/prx"
)

// The real runners, captured before TestMain and individual tests stub them.
var (
	realClaudeBGRunner = claude.BGCommandRunner
	realPrxBGRunner    = prx.BGCommandRunner
)

// bgEnvStub stands in for both `prx` and `claude`: it dumps the environment
// it was really given, then answers as the harness CLI would.
const bgEnvStub = `#!/bin/sh
case "$*" in
agents*)
	env > "$BG_ENV_DUMP.list"
	echo '[{"id":"0a1b2c3d","sessionId":"sid-1","kind":"background"}]' ;;
"run agents"*)
	env > "$BG_ENV_DUMP.list"
	echo '[]' ;;
run*)
	env > "$BG_ENV_DUMP"
	echo '{"sessionId":"sid-1","pid":1}' ;;
*)
	env > "$BG_ENV_DUMP"
	echo 'backgrounded · 0a1b2c3d · t' ;;
esac
`

// A background session started from inside another task's session must not
// receive that task's identity. This runs a stub binary through the real
// command runners, so it checks what the launched process gets.
func TestBackgroundLaunchDropsCallerSessionEnv(t *testing.T) {
	launches := map[string]func(harness.BackgroundLauncher, string) error{
		"spawn": func(bg harness.BackgroundLauncher, dir string) error {
			_, err := bg.SpawnBackground(dir, "t", "hello", harness.LaunchOpts{})
			return err
		},
		"resume": func(bg harness.BackgroundLauncher, dir string) error {
			_, err := bg.ResumeBackground(dir, "t", "sid-1", "hello", harness.LaunchOpts{})
			return err
		},
	}
	for _, name := range []harness.Name{harness.NamePrx, harness.NameClaude} {
		for op, launch := range launches {
			t.Run(string(name)+"/"+op, func(t *testing.T) {
				oldClaude, oldPrx := claude.BGCommandRunner, prx.BGCommandRunner
				claude.BGCommandRunner, prx.BGCommandRunner = realClaudeBGRunner, realPrxBGRunner
				t.Cleanup(func() { claude.BGCommandRunner, prx.BGCommandRunner = oldClaude, oldPrx })

				h, err := harnessByName(string(name))
				if err != nil {
					t.Fatal(err)
				}
				tmp, workDir := t.TempDir(), t.TempDir()
				if err := os.WriteFile(filepath.Join(tmp, h.Binary()), []byte(bgEnvStub), 0o755); err != nil {
					t.Fatal(err)
				}
				dump := filepath.Join(tmp, "env")
				keep := map[string]string{
					"PATH":        tmp + ":/usr/bin:/bin",
					"HOME":        tmp,
					"FLOW_ROOT":   filepath.Join(tmp, "flow"),
					"BG_ENV_DUMP": dump,
				}
				for k, v := range keep {
					t.Setenv(k, v)
				}
				drop := []string{autoRunEnvVar, ownerTickEnvVar}
				for _, hh := range allHarnesses() {
					drop = append(drop, hh.SessionIDEnvVar())
				}
				for _, k := range drop {
					t.Setenv(k, "caller")
				}

				if err := launch(h.(harness.BackgroundLauncher), workDir); err != nil {
					t.Fatal(err)
				}
				got := readEnvDump(t, dump)
				for _, k := range drop {
					if v, ok := got[k]; ok {
						t.Errorf("launched process received the caller's %s=%s", k, v)
					}
				}
				for k, want := range keep {
					if got[k] != want {
						t.Errorf("%s = %q, want %q", k, got[k], want)
					}
				}
				if got["PWD"] != workDir {
					t.Errorf("PWD = %q, want the task work_dir %q", got["PWD"], workDir)
				}
			})
		}
	}
}

func readEnvDump(t *testing.T, path string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			env[k] = v
		}
	}
	return env
}
