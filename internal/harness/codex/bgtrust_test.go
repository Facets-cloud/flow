package codex

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"flow/internal/harness"
)

func TestCheckBackgroundTrustAcceptsSymlinkPath(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	resolved := filepath.Join(root, "workspace")
	raw := filepath.Join(root, "alias")
	if err := os.Mkdir(resolved, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(resolved, raw); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))

	for _, tc := range []struct {
		name, trustedPath string
	}{
		{"resolved", resolved},
		{"unresolved", raw},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, err := json.Marshal(tc.trustedPath)
			if err != nil {
				t.Fatal(err)
			}
			script := fmt.Sprintf(`#!/bin/sh
read -r request
printf '%%s\n' '{"id":1,"result":{}}'
read -r notification
read -r request
cat <<'REPLY'
{"id":2,"result":{"config":{"projects":{%s:{"trust_level":"trusted"}}}}}
REPLY
read -r request
printf '%%s\n' '{"id":3,"result":{"data":[{"hooks":[{"enabled":true,"trustStatus":"trusted","command":"flow hook session-start"},{"enabled":true,"trustStatus":"trusted","command":"flow hook stop"}]}]}}'
`, path)
			if err := os.WriteFile(filepath.Join(root, "codex"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			if err := CheckBackgroundTrust(raw, harness.LaunchOpts{}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
