package claude

import (
	"os"
	"path/filepath"
	"testing"

	"flow/internal/harness"
)

// Detection (LegacyHooksPresent) and removal (uninstallHook) must agree on
// every command spelling: a spelling one accepts and the other rejects is
// an entry that either evades the guard or can never be stripped.
func TestLegacyDetectionAgreesWithRemoval(t *testing.T) {
	const want = "flow hook stop"
	cases := []struct {
		name, cmdJSON string
		match         bool
	}{
		{"exact", `"flow hook stop"`, true},
		{"edge whitespace", `"  flow hook stop\n"`, true},
		{"inner whitespace", `"flow  hook\tstop"`, true},
		{"json escape", `"flow hook stop"`, true},
		{"different command", `"flow hook stopper"`, false},
		{"wrapped", `"echo flow hook stop"`, false},
		{"prefix only", `"flow hook"`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			sp := filepath.Join(home, ".claude", "settings.json")
			_ = os.MkdirAll(filepath.Dir(sp), 0o755)
			body := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":` + tc.cmdJSON + `}]}]}}`
			if err := os.WriteFile(sp, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			c := &claude{}
			present, err := c.LegacyHooksPresent([]harness.LegacyHook{{Event: "Stop", Command: want}})
			if err != nil {
				t.Fatal(err)
			}
			// Wrong event never matches: scope is per (event, command).
			if other, _ := c.LegacyHooksPresent([]harness.LegacyHook{{Event: "SessionStart", Command: want}}); other {
				t.Error("a Stop entry must not count under SessionStart")
			}
			removed, err := c.UninstallStopHook(want)
			if err != nil {
				t.Fatal(err)
			}
			if present != tc.match || removed != tc.match {
				t.Errorf("present=%v removed=%v, want both %v", present, removed, tc.match)
			}
			after, err := c.LegacyHooksPresent([]harness.LegacyHook{{Event: "Stop", Command: want}})
			if err != nil || after {
				t.Errorf("after removal: present=%v err=%v", after, err)
			}
		})
	}
}

func TestLegacyHooksPresentMissingFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	present, err := (&claude{}).LegacyHooksPresent([]harness.LegacyHook{{Event: "Stop", Command: "flow hook stop"}})
	if err != nil || present {
		t.Errorf("missing settings.json: present=%v err=%v, want false nil", present, err)
	}
}
