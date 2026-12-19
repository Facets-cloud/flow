package antigravity

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"flow/internal/trust"
)

// CheckBackgroundTrust requires the exact workspace Antigravity will open.
// Antigravity 1.5.32 prompts separately for a child of a trusted directory.
func CheckBackgroundTrust(cwd string) error {
	dir, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	root, err := appDataDir()
	if err != nil {
		return err
	}
	settings := filepath.Join(root, "settings.json")
	var config struct {
		TrustedWorkspaces []string `json:"trustedWorkspaces"`
	}
	data, err := os.ReadFile(settings)
	if err == nil {
		if err := json.Unmarshal(data, &config); err != nil {
			return fmt.Errorf("read %s: %w", settings, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !slices.Contains(config.TrustedWorkspaces, dir) {
		return fmt.Errorf("workspace is not trusted; open Antigravity interactively in %s and approve workspace trust", dir)
	}
	return nil
}

// TrustWorkspace adds the exact workspace. Trusting the tasks parent during
// init would not cover its children, so wait until a launch has a workspace.
func (a *agy) TrustWorkspace(flowRoot, workDir string) (bool, error) {
	dir, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		return false, nil
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return false, err
	}
	parent, ok := trust.FlowOwnedRoot(flowRoot, dir)
	if !ok || dir == parent {
		return false, nil
	}

	root, err := appDataDir()
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return false, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return false, err
	}
	settings := filepath.Join(root, "settings.json")
	if target, err := filepath.EvalSymlinks(settings); err == nil {
		settings = target
	} else if _, statErr := os.Lstat(settings); !errors.Is(statErr, os.ErrNotExist) {
		return false, err
	}
	hash := sha256.Sum256([]byte(settings))
	lock, err := os.OpenFile(filepath.Join(os.TempDir(), fmt.Sprintf("flow-agy-trust-%x.lock", hash[:8])), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return false, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return false, err
	}

	data, err := os.ReadFile(settings)
	mode := os.FileMode(0o600)
	switch {
	case err == nil:
		info, err := os.Stat(settings)
		if err != nil {
			return false, err
		}
		mode = info.Mode().Perm()
	case errors.Is(err, os.ErrNotExist):
		data = []byte("{}\n")
	default:
		return false, err
	}
	updated, err := appendTrustedWorkspace(data, dir)
	if err != nil || updated == nil {
		return false, err
	}

	tmp, err := os.CreateTemp(filepath.Dir(settings), ".settings.flow-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err := tmp.Write(updated); err != nil {
		return false, err
	}
	if err := tmp.Chmod(mode); err != nil {
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	if err := os.Rename(tmp.Name(), settings); err != nil {
		return false, err
	}
	return true, nil
}

// appendTrustedWorkspace splices the new entry into the original JSON so
// unknown settings, their formatting, and existing entries stay intact.
func appendTrustedWorkspace(data []byte, dir string) ([]byte, error) {
	if !json.Valid(data) {
		return nil, fmt.Errorf("settings.json is not valid JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return nil, fmt.Errorf("settings.json must contain an object")
	}
	found, hasKeys := false, false
	var offset int64
	var addition []byte
	value, _ := json.Marshal(dir)
	for dec.More() {
		hasKeys = true
		key, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		if key != "trustedWorkspaces" {
			continue
		}
		if found {
			return nil, fmt.Errorf("settings.json has duplicate trustedWorkspaces keys")
		}
		found = true
		var workspaces []string
		if len(raw) == 0 || raw[0] != '[' {
			return nil, fmt.Errorf("trustedWorkspaces must be an array")
		}
		if err := json.Unmarshal(raw, &workspaces); err != nil {
			return nil, err
		}
		if !slices.Contains(workspaces, dir) {
			offset = dec.InputOffset() - 1
			if len(workspaces) > 0 {
				addition = append(addition, ',')
			}
			addition = append(addition, value...)
		}
	}
	if !found {
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		offset = dec.InputOffset() - 1
		if hasKeys {
			addition = append(addition, ',')
		}
		addition = append(addition, []byte(`"trustedWorkspaces":[`)...)
		addition = append(addition, value...)
		addition = append(addition, ']')
	}
	if len(addition) == 0 {
		return nil, nil
	}
	updated := make([]byte, 0, len(data)+len(addition))
	updated = append(updated, data[:offset]...)
	updated = append(updated, addition...)
	return append(updated, data[offset:]...), nil
}
