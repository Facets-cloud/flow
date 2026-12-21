package opencode

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func installTestFlowContextPlugin(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := New().InstallSkill(fstest.MapFS{}); err != nil {
		t.Fatalf("InstallSkill: %v", err)
	}
	return filepath.Join(home, ".config", "opencode", "plugins", "flow-context", "index.js")
}

func TestSkillInstallInstallsFlowContextPlugin(t *testing.T) {
	pluginPath := installTestFlowContextPlugin(t)
	content, err := os.ReadFile(pluginPath)
	if err != nil {
		t.Fatalf("read installed flow context plugin: %v", err)
	}
	if len(content) == 0 {
		t.Fatal("installed flow context plugin is empty")
	}
}

func TestSkillUninstallRemovesFlowContextPlugin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pluginDir := filepath.Join(home, ".config", "opencode", "plugins", "flow-context")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "index.js"), []byte("export default {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(home, ".config", "opencode", "skills", "flow")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := New().UninstallSkill(); err != nil {
		t.Fatalf("UninstallSkill: %v", err)
	}
	if _, err := os.Stat(pluginDir); !os.IsNotExist(err) {
		t.Fatalf("flow context plugin still exists after uninstall: %v", err)
	}
}

func TestFlowContextPluginInjectsFlowHookContext(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is required to execute the installed plugin")
	}
	pluginPath := installTestFlowContextPlugin(t)
	testDir := t.TempDir()
	binDir := filepath.Join(testDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeFlow := `#!/bin/sh
case "$2" in
  session-start) printf '%s' '{"hookSpecificOutput":{"additionalContext":"SESSION_CONTEXT"}}' ;;
  user-prompt-submit) printf '%s' '{"hookSpecificOutput":{"additionalContext":"TURN_CONTEXT"}}' ;;
esac
`
	if err := os.WriteFile(filepath.Join(binDir, "flow"), []byte(fakeFlow), 0o755); err != nil {
		t.Fatal(err)
	}
	runner := `import { readFile } from "node:fs/promises"
const source = await readFile(process.argv[2], "utf8")
const { default: plugin } = await import("data:text/javascript;base64," + Buffer.from(source).toString("base64"))
let contextHook
const ctx = {
  session: {
    hook: async (name, callback) => {
      if (name === "context") contextHook = callback
    },
  },
}
await plugin.setup(ctx)
const event = {
  sessionID: "ses_test",
  messages: [{ role: "user", content: [{ type: "text", text: "hello" }] }],
}
await contextHook(event)
const injected = event.messages[0]?.content?.[0]?.text ?? ""
if (!injected.includes("SESSION_CONTEXT") || !injected.includes("TURN_CONTEXT")) {
  throw new Error("Flow hook context was not injected")
}
`
	runnerPath := filepath.Join(testDir, "runner.mjs")
	if err := os.WriteFile(runnerPath, []byte(runner), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("node", runnerPath, pluginPath)
	cmd.Env = append(os.Environ(), "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("installed plugin failed to inject context: %v\n%s", err, output)
	}
}
