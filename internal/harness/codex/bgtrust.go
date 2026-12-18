package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"flow/internal/harness"
)

// CheckBackgroundTrust asks the installed Codex to resolve its effective
// config and hook hashes before opening an unattended TUI. The stdio probe
// starts no thread or turn and does not approve or rewrite any config.
func CheckBackgroundTrust(cwd string, opts harness.LaunchOpts) error {
	rawDir, err := filepath.Abs(cwd)
	if err != nil {
		return err
	}
	dir, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "codex", append([]string{"app-server"}, trustArgv(opts.TrustDir)...)...)
	cmd.Dir = dir
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()
	enc, dec := json.NewEncoder(input), json.NewDecoder(output)
	request := func(id int, method string, params, result any) error {
		if err := enc.Encode(map[string]any{"id": id, "method": method, "params": params}); err != nil {
			return err
		}
		for {
			var reply struct {
				ID     int
				Result json.RawMessage
				Error  *struct{ Code int }
			}
			if err := dec.Decode(&reply); err != nil {
				return err
			}
			if reply.ID != id {
				continue
			}
			if reply.Error != nil {
				return fmt.Errorf("Codex %s returned error %d", method, reply.Error.Code)
			}
			return json.Unmarshal(reply.Result, result)
		}
	}

	var initialized json.RawMessage
	if err := request(1, "initialize", map[string]any{
		"clientInfo":   map[string]string{"name": "flow", "version": "1"},
		"capabilities": map[string]bool{"experimentalApi": true},
	}, &initialized); err != nil {
		return fmt.Errorf("could not verify Codex trust: %w", err)
	}
	if err := enc.Encode(map[string]string{"method": "initialized"}); err != nil {
		return err
	}

	var config struct {
		Config struct {
			Projects map[string]struct {
				TrustLevel string `json:"trust_level"`
			}
		}
	}
	if err := request(2, "config/read", map[string]string{"cwd": dir}, &config); err != nil {
		return fmt.Errorf("could not verify workspace trust: %w", err)
	}
	trusted := config.Config.Projects[dir].TrustLevel
	if trusted == "" {
		trusted = config.Config.Projects[rawDir].TrustLevel
	}
	if trusted == "" {
		git := exec.CommandContext(ctx, "git", "rev-parse", "--show-toplevel")
		git.Dir = dir
		if root, err := git.Output(); err == nil {
			trusted = config.Config.Projects[strings.TrimSpace(string(root))].TrustLevel
		}
	}
	if trusted != "trusted" {
		return fmt.Errorf("workspace is not trusted; open Codex interactively in %s and approve workspace trust", dir)
	}

	var hooks struct {
		Data []struct {
			Hooks []struct {
				Enabled     bool
				TrustStatus string
				Command     string
			}
			Errors []json.RawMessage
		}
	}
	if err := request(3, "hooks/list", map[string][]string{"cwds": {dir}}, &hooks); err != nil {
		return fmt.Errorf("could not verify hook trust: %w", err)
	}
	if len(hooks.Data) != 1 || len(hooks.Data[0].Errors) != 0 {
		return fmt.Errorf("Codex could not load the workspace's hooks")
	}
	start, stop := false, false
	for _, hook := range hooks.Data[0].Hooks {
		if !hook.Enabled {
			continue
		}
		if hook.TrustStatus != "trusted" && hook.TrustStatus != "managed" {
			return fmt.Errorf("Codex hooks are untrusted or modified; use /hooks in an interactive Codex session to review them")
		}
		start = start || hook.Command == harness.SessionStartHookCommand
		stop = stop || hook.Command == harness.StopHookCommand
	}
	if !start || !stop {
		return fmt.Errorf("flow's Codex hooks are missing or disabled; install the flow skill and enable its hooks")
	}
	return nil
}
