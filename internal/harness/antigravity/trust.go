package antigravity

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
