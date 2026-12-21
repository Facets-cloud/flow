package app

import (
	"strings"
	"testing"

	"flow/internal/harness"
)

func TestHarnessByNameOpencode(t *testing.T) {
	h, err := harnessByName("opencode")
	if err != nil || h.Name() != harness.NameOpencode {
		t.Fatalf("harnessByName(opencode)=%v, %v", h, err)
	}
	if !strings.Contains(registeredHarnessNames(), "opencode") {
		t.Errorf("registered names missing opencode: %s", registeredHarnessNames())
	}
	if err := harness.CheckModelOpts(h, "example/model", ""); err == nil {
		t.Error("opencode should reject --model until it implements ModelSelector")
	}
}

func TestHarnessForSpawnPrefersOpencodeAmbient(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	t.Setenv("CODEX_THREAD_ID", "")
	t.Setenv("PRAXIS_SESSION_ID", "")
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "")
	const sid = "ses_f306b15a4ffe4Wz02a3xyjpwmN"
	t.Setenv("OPENCODE_SESSION_ID", sid)
	previous := hookSessionID
	hookSessionID = ""
	t.Cleanup(func() { hookSessionID = previous })

	h, err := harnessForSpawn(nil)
	if err != nil || h.Name() != harness.NameOpencode {
		t.Fatalf("harnessForSpawn=%v, %v; want opencode", h, err)
	}
	if currentSessionID() != sid {
		t.Errorf("currentSessionID=%q, want %q", currentSessionID(), sid)
	}
}
