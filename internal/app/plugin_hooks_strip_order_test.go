package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"flow/internal/harness"
)

// Round-2 review of the plugin-hooks change: two duplicate-execution
// windows around the legacy strip.

// interleaveInStrip runs fn between the strip's removal of the last legacy
// entry and its return — the window in which a hook copy's guard can see a
// clean settings.json. It also reports whether the grace stamp was already
// on disk when the removal started.
func interleaveInStrip(t *testing.T, fn func()) (stampedBeforeRemoval bool) {
	t.Helper()
	old := removeLegacyHooks
	removeLegacyHooks = func(h harness.Harness, quiet bool) int {
		stampedBeforeRemoval = legacyStripRecent()
		n := old(h, quiet)
		if present, err := legacyClaudeEntriesPresent(); err != nil || present {
			t.Fatalf("removal left entries: present=%v err=%v", present, err)
		}
		fn()
		return n
	}
	t.Cleanup(func() { removeLegacyHooks = old })
	if ok, why := stripLegacyClaudeHooks(true, ""); !ok {
		t.Fatalf("strip: %s", why)
	}
	return stampedBeforeRemoval
}

// Interleaving 1: the plugin copy claimed while the entries were present;
// its legacy twin reaches its guard right after the last entry is removed.
// It must still see the grace window and lose.
func TestStripGraceStampedBeforeRemoval_TwinClaimedBefore(t *testing.T) {
	home := stripAnnounceEnv(t)
	setHook(t, "s-r2a", `{"stop":"a"}`)
	p := hookPayload{HookEventName: "Stop"}
	if hookLoses("stop", hookSrcPlugin, p) {
		t.Fatal("first copy (entries present) must run")
	}
	var legacyLost bool
	stamped := interleaveInStrip(t, func() { legacyLost = hookLoses("stop", "", p) })
	if !stamped {
		t.Error("grace stamp must be written before settings.json is touched")
	}
	if !legacyLost {
		t.Error("legacy copy arriving after the removal (before strip returns) must lose: both copies would run")
	}
	assertLegacyStripped(t, home)
}

// Interleaving 2: neither copy reached its guard before the strip; both
// arrive in the window after the removal. Exactly one runs, whichever
// order they come in.
func TestStripGraceStampedBeforeRemoval_BothInWindow(t *testing.T) {
	for _, pluginFirst := range []bool{true, false} {
		t.Run(map[bool]string{true: "plugin-first", false: "legacy-first"}[pluginFirst], func(t *testing.T) {
			stripAnnounceEnv(t)
			setHook(t, "s-r2b", `{"stop":"b"}`)
			p := hookPayload{HookEventName: "Stop"}
			first, second := hookSrcPlugin, ""
			if !pluginFirst {
				first, second = second, first
			}
			var firstLost, secondLost bool
			interleaveInStrip(t, func() {
				firstLost = hookLoses("stop", first, p)
				secondLost = hookLoses("stop", second, p)
			})
			if firstLost || !secondLost {
				t.Errorf("pluginFirst=%v: want exactly the first copy to run, got firstLost=%v secondLost=%v",
					pluginFirst, firstLost, secondLost)
			}
		})
	}
}

// editedLegacyFixture holds flow's legacy commands hand-edited into
// equivalent but not byte-identical forms (extra/edge whitespace, a JSON
//
//	escape), next to the user's own hooks.
const editedLegacyFixture = `{
  "hooks": {
    "SessionStart": [
      {"hooks": [{"type": "command", "command": "flow hook session-start"}]},
      {"hooks": [{"type": "command", "command": " flow inbox wait  --rewake", "asyncRewake": true}]}
    ],
    "UserPromptSubmit": [
      {"hooks": [{"type": "command", "command": "my-custom-tool --watch"}, {"type": "command", "command": "flow hook\tuser-prompt-submit"}]}
    ],
    "Stop": [
      {"hooks": [{"type": "command", "command": "  flow  hook stop  "}]},
      {"hooks": [{"type": "command", "command": "user-stop"}]}
    ]
  }
}
`

// Interleaving 3 (detection vs removal): an edited-but-equivalent legacy
// entry keeps the guard claiming (so the two copies dedup) AND is removed
// by the strip — detection and removal share one parsed matcher.
func TestEditedLegacyEntriesDetectedAndStripped(t *testing.T) {
	home := stripAnnounceEnv(t)
	sp := filepath.Join(home, ".claude", "settings.json")
	if err := os.WriteFile(sp, []byte(editedLegacyFixture), 0o644); err != nil {
		t.Fatal(err)
	}
	if present, err := legacyClaudeEntriesPresent(); err != nil || !present {
		t.Fatalf("edited legacy entries must be detected: present=%v err=%v", present, err)
	}
	setHook(t, "s-r2c", `{"stop":"c"}`)
	p := hookPayload{HookEventName: "Stop"}
	if hookLoses("stop", "", p) || !hookLoses("stop", hookSrcPlugin, p) {
		t.Error("with edited legacy entries present the guard must dedup the two copies")
	}

	stubLiveClaude(t, "sess-e")
	if out, _ := sessionStart(t, "sess-e", true); out == "" {
		t.Error("plugin SessionStart must still emit its context")
	}
	got := legacySettings(t, home)
	for _, gone := range []string{"session-start", "--rewake", "user-prompt-submit", "hook stop"} {
		if strings.Contains(got, gone) {
			t.Errorf("edited legacy entry %q survived the strip: %s", gone, got)
		}
	}
	for _, keep := range []string{"my-custom-tool --watch", "user-stop"} {
		if !strings.Contains(got, keep) {
			t.Errorf("strip must keep the user's %q: %s", keep, got)
		}
	}
	if present, err := legacyClaudeEntriesPresent(); err != nil || present {
		t.Errorf("after the strip nothing may be detected: present=%v err=%v", present, err)
	}
	if n := len(stripFYIs(t)); n != 1 {
		t.Errorf("want one strip FYI, got %d", n)
	}
}

// A settings.json that does not parse is "could not look": the guard
// claims and the strip refuses, rather than treating it as clean.
func TestLegacyDetectionUnparsableSettings(t *testing.T) {
	home := stripAnnounceEnv(t)
	sp := filepath.Join(home, ".claude", "settings.json")
	if err := os.WriteFile(sp, []byte(`{"hooks": {"Stop": [`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := legacyClaudeEntriesPresent(); err == nil {
		t.Error("unparsable settings.json must be an error, not clean")
	}
	setHook(t, "s-r2d", `{"stop":"d"}`)
	p := hookPayload{HookEventName: "Stop"}
	if hookLoses("stop", "", p) || !hookLoses("stop", hookSrcPlugin, p) {
		t.Error("unparsable settings: the guard must claim")
	}
	if ok, _ := stripLegacyClaudeHooks(true, ""); ok {
		t.Error("strip must refuse an unparsable settings.json")
	}
}
