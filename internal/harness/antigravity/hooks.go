package antigravity

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// flow's hooks reach agy through a flow-owned plugin that agy discovers
// on its own: ~/.gemini/config/plugins/flow/ holding plugin.json and
// hooks.json at the plugin root (agy reads no hooks/hooks.json there).
// The user's own ~/.gemini/config/hooks.json is never touched.
//
// agy's hooks.json maps a hook NAME to its events; flow keeps everything
// under one name, "flow". Event mapping from flow's Claude-shaped set:
//
//	SessionStart     → SessionStart  (agy fires it for NEW conversations only, not on resume)
//	UserPromptSubmit → PreInvocation (fires before every model call; the
//	                   handler acts once per turn, see app/hook_antigravity.go)
//	PreToolUse       → PreInvocation (agy's PreToolUse can only gate a tool, not add
//	                   context; PreInvocation runs between tool calls, which is where
//	                   flow's mid-turn inbox nudge needs to land)
//	Stop             → Stop
//	PostToolUse      → not installed (retired in flow)
//
// SessionStart, PreInvocation and Stop take a flat list of handlers.

const (
	pluginName = "flow"
	hookName   = "flow"
	// hookTimeout (seconds) covers flow.db's busy timeout; agy's default
	// is 30.
	hookTimeout = 60
)

// PluginDir is where flow's agy plugin lives.
func PluginDir() (string, error) {
	d, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "plugins", pluginName), nil
}

func hooksPath() (string, error) {
	d, err := PluginDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "hooks.json"), nil
}

// pluginManifest is the plugin.json flow writes.
const pluginManifest = `{
  "name": "flow",
  "homepage": "https://github.com/Facets-cloud/flow"
}
`

func readHooks() (map[string]any, error) {
	p, err := hooksPath()
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", p, err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", p, err)
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

func writeHooks(m map[string]any) error {
	dir, err := PluginDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	manifest := filepath.Join(dir, "plugin.json")
	if _, err := os.Stat(manifest); os.IsNotExist(err) {
		if err := os.WriteFile(manifest, []byte(pluginManifest), 0o644); err != nil {
			return fmt.Errorf("write %s: %w", manifest, err)
		}
	}
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal hooks.json: %w", err)
	}
	p := filepath.Join(dir, "hooks.json")
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(out, '\n'), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, p); err != nil {
		return fmt.Errorf("replace %s: %w", p, err)
	}
	return nil
}

func handlerCommand(h any) string {
	m, _ := h.(map[string]any)
	s, _ := m["command"].(string)
	return s
}

// installHook adds command under agy event ev of the "flow" hook.
func installHook(ev, command string) (bool, error) {
	m, err := readHooks()
	if err != nil {
		return false, err
	}
	spec, _ := m[hookName].(map[string]any)
	if spec == nil {
		spec = map[string]any{}
	}
	list, _ := spec[ev].([]any)
	for _, h := range list {
		if handlerCommand(h) == command {
			return false, nil
		}
	}
	spec[ev] = append(list, map[string]any{"type": "command", "command": command, "timeout": hookTimeout})
	m[hookName] = spec
	return true, writeHooks(m)
}

// uninstallHook removes command from agy event ev. When no flow hook is
// left, the whole plugin dir goes.
func uninstallHook(ev, command string) (bool, error) {
	p, err := hooksPath()
	if err != nil {
		return false, err
	}
	if _, err := os.Stat(p); os.IsNotExist(err) {
		return false, nil
	}
	m, err := readHooks()
	if err != nil {
		return false, err
	}
	spec, _ := m[hookName].(map[string]any)
	list, _ := spec[ev].([]any)
	kept := make([]any, 0, len(list))
	for _, h := range list {
		if handlerCommand(h) != command {
			kept = append(kept, h)
		}
	}
	if len(kept) == len(list) {
		return false, nil
	}
	if len(kept) == 0 {
		delete(spec, ev)
	} else {
		spec[ev] = kept
	}
	if len(spec) == 0 {
		delete(m, hookName)
	}
	if len(m) == 0 {
		dir, err := PluginDir()
		if err != nil {
			return false, err
		}
		for _, f := range []string{"hooks.json", "plugin.json"} {
			if err := os.Remove(filepath.Join(dir, f)); err != nil && !os.IsNotExist(err) {
				return false, fmt.Errorf("remove %s: %w", f, err)
			}
		}
		_ = os.Remove(dir) // only if empty
		return true, nil
	}
	return true, writeHooks(m)
}

// HookInstalled reports whether command is registered under agy event ev.
func HookInstalled(ev, command string) bool {
	m, err := readHooks()
	if err != nil {
		return false
	}
	spec, _ := m[hookName].(map[string]any)
	list, _ := spec[ev].([]any)
	for _, h := range list {
		if handlerCommand(h) == command {
			return true
		}
	}
	return false
}

func (a *agy) InstallSessionStartHook(command string) (bool, error) {
	return installHook("SessionStart", command)
}
func (a *agy) UninstallSessionStartHook(command string) (bool, error) {
	return uninstallHook("SessionStart", command)
}
func (a *agy) InstallUserPromptSubmitHook(command string) (bool, error) {
	return installHook("PreInvocation", command)
}
func (a *agy) UninstallUserPromptSubmitHook(command string) (bool, error) {
	return uninstallHook("PreInvocation", command)
}

// PostToolUse is retired in flow; agy gets nothing.
func (a *agy) InstallPostToolUseHook(string) (bool, error) { return false, nil }
func (a *agy) UninstallPostToolUseHook(command string) (bool, error) {
	return uninstallHook("PostToolUse", command)
}
func (a *agy) InstallPreToolUseHook(command string) (bool, error) {
	return installHook("PreInvocation", command)
}
func (a *agy) UninstallPreToolUseHook(command string) (bool, error) {
	return uninstallHook("PreInvocation", command)
}
func (a *agy) InstallStopHook(command string) (bool, error) {
	return installHook("Stop", command)
}
func (a *agy) UninstallStopHook(command string) (bool, error) {
	return uninstallHook("Stop", command)
}
