package opencode

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"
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

func environmentWithout(key string) []string {
	prefix := key + "="
	var out []string
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, prefix) {
			out = append(out, entry)
		}
	}
	return out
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
	flowPath := filepath.Join(binDir, "flow")
	if err := os.WriteFile(flowPath, []byte(fakeFlow), 0o755); err != nil {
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
	for _, tc := range []struct {
		name string
		env  []string
	}{
		{name: "FLOW_BIN", env: append(os.Environ(), "FLOW_BIN="+flowPath)},
		{name: "PATH", env: append(environmentWithout("FLOW_BIN"), "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("node", runnerPath, pluginPath)
			cmd.Env = tc.env
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("installed plugin failed to inject context: %v\n%s", err, output)
			}
		})
	}
}

func TestFlowContextPluginRetriesFailedSessionStart(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is required to execute the installed plugin")
	}
	pluginPath := installTestFlowContextPlugin(t)
	testDir := t.TempDir()
	flowPath := filepath.Join(testDir, "flow")
	counterFile := filepath.Join(testDir, "attempts")
	fakeFlow := `#!/bin/sh
if [ "$2" != "session-start" ]; then exit 0; fi
count=$(cat "$FLOW_TEST_COUNTER" 2>/dev/null || echo 0)
count=$((count + 1))
echo "$count" > "$FLOW_TEST_COUNTER"
if [ "$count" -eq 1 ]; then exit 1; fi
printf '%s' '{"hookSpecificOutput":{"additionalContext":"SESSION_CONTEXT"}}'
`
	if err := os.WriteFile(flowPath, []byte(fakeFlow), 0o755); err != nil {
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
if (!contextHook) throw new Error("context hook not registered")
await contextHook({ sessionID: "ses_test", messages: [] })
const retry = { sessionID: "ses_test", messages: [] }
await contextHook(retry)
const injected = retry.messages[0]?.content?.[0]?.text ?? ""
if (!injected.includes("SESSION_CONTEXT")) {
  throw new Error("session-start context was not retried")
}
`
	runnerPath := filepath.Join(testDir, "runner.mjs")
	if err := os.WriteFile(runnerPath, []byte(runner), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("node", runnerPath, pluginPath)
	cmd.Env = append(os.Environ(), "FLOW_BIN="+flowPath, "FLOW_TEST_COUNTER="+counterFile)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("session-start retry failed: %v\n%s", err, output)
	}
}

func TestFlowContextPluginHandlesEarlyChildExit(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is required to execute the installed plugin")
	}
	pluginPath := installTestFlowContextPlugin(t)
	testDir := t.TempDir()
	flowPath := filepath.Join(testDir, "flow")
	if err := os.WriteFile(flowPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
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
if (!contextHook) throw new Error("context hook not registered")
const event = {
  sessionID: "ses_test",
  messages: [{ role: "user", content: [{ type: "text", text: "x".repeat(16 * 1024 * 1024) }] }],
}
await contextHook(event)
`
	runnerPath := filepath.Join(testDir, "runner.mjs")
	if err := os.WriteFile(runnerPath, []byte(runner), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", runnerPath, pluginPath)
	cmd.Env = append(os.Environ(), "FLOW_BIN="+flowPath)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("plugin crashed after early child exit: %v\n%s", err, output)
	}
}

func TestFlowContextPluginTimeoutSettles(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is required to execute the installed plugin")
	}
	pluginPath := installTestFlowContextPlugin(t)
	testDir := t.TempDir()
	binDir := filepath.Join(testDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	flowPath := filepath.Join(binDir, "flow")
	pidFile := filepath.Join(testDir, "child.pid")
	fakeFlow := `#!/usr/bin/env node
const { spawn } = require("node:child_process")
const { appendFileSync } = require("node:fs")
process.on("SIGTERM", () => {})
const child = spawn("sleep", ["60"], { stdio: ["ignore", "inherit", "ignore"] })
appendFileSync(process.env.FLOW_TEST_CHILD_PID_FILE, String(child.pid) + "\n")
setInterval(() => {}, 1000)
`
	if err := os.WriteFile(flowPath, []byte(fakeFlow), 0o755); err != nil {
		t.Fatal(err)
	}
	defer func() {
		data, _ := os.ReadFile(pidFile)
		for _, field := range strings.Fields(string(data)) {
			pid, _ := strconv.Atoi(field)
			if pid > 0 {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	}()
	runner := `import { readFile } from "node:fs/promises"
const nativeSetTimeout = globalThis.setTimeout
globalThis.setTimeout = (callback, delay, ...args) => nativeSetTimeout(callback, delay === 15000 ? 2000 : delay, ...args)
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
if (!contextHook) throw new Error("context hook not registered")
await contextHook({ sessionID: "ses_test", messages: [] })
`
	runnerPath := filepath.Join(testDir, "runner.mjs")
	if err := os.WriteFile(runnerPath, []byte(runner), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", runnerPath, pluginPath)
	cmd.Env = append(os.Environ(), "FLOW_BIN="+flowPath, "FLOW_TEST_CHILD_PID_FILE="+pidFile)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("plugin did not settle after timeout: %v\n%s", err, output)
	}
}
