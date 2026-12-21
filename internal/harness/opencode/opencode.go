package opencode

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"flow/internal/harness"
	"flow/internal/spawner"
)

var (
	RandReader   io.Reader = rand.Reader
	APIRunner              = runAPI
	PSRunner               = runPS
	ExportRunner           = runExport
	WriteScript            = writeScript
)

const sessionIDAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
const apiTimeout = 30 * time.Second

//go:embed flow-context.js
var flowContextPlugin string

var sessionIDRe = regexp.MustCompile(`^ses_[A-Za-z0-9]+$`)
var runningSessionRe = regexp.MustCompile(`(?:--session[=\s]|-s\s|/api/session/)(ses_[A-Za-z0-9]+)\b`)

type opencode struct{}

var _ harness.Harness = (*opencode)(nil)

func New() harness.Harness { return &opencode{} }

func (o *opencode) Name() harness.Name      { return harness.NameOpencode }
func (o *opencode) Binary() string          { return "opencode" }
func (o *opencode) SessionIDEnvVar() string { return "OPENCODE_SESSION_ID" }

func (o *opencode) NewSessionID(workDir string, _ harness.LaunchOpts) (string, error) {
	id, err := mintSessionID()
	if err != nil {
		return "", err
	}
	body := map[string]any{"id": id, "title": "flow"}
	if workDir != "" {
		body["location"] = map[string]any{"directory": workDir}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("encode opencode session.create: %w", err)
	}
	if _, err := APIRunner("session.create", "-d", string(payload)); err != nil {
		return "", fmt.Errorf("create opencode session: %w", err)
	}
	return id, nil
}

func mintSessionID() (string, error) {
	buf := make([]byte, 0, 26)
	scratch := make([]byte, 32)
	for len(buf) < 26 {
		if _, err := io.ReadFull(RandReader, scratch); err != nil {
			return "", fmt.Errorf("mint opencode session id: %w", err)
		}
		for _, b := range scratch {
			if b >= 248 {
				continue
			}
			buf = append(buf, sessionIDAlphabet[int(b)%len(sessionIDAlphabet)])
			if len(buf) == 26 {
				break
			}
		}
	}
	return "ses_" + string(buf), nil
}

func (o *opencode) ValidateSessionID(s string) error {
	if !sessionIDRe.MatchString(s) {
		return fmt.Errorf("not a valid opencode session id (ses_…): %q", s)
	}
	return nil
}

func (o *opencode) ValidateSession(_, _ string) error { return nil }

func (o *opencode) LaunchCmd(sessionID, prompt string, opts harness.LaunchOpts) string {
	if opts.Inject != "" {
		prompt += "\n\n" + harness.InjectionMarker + "\n" + opts.Inject
	}
	return o.cmd(sessionID, prompt, opts)
}

func (o *opencode) ResumeCmd(sessionID string, opts harness.LaunchOpts) string {
	prompt := ""
	if opts.Inject != "" {
		prompt = harness.InjectionMarker + "\n" + opts.Inject
	}
	return o.cmd(sessionID, prompt, opts)
}

func (o *opencode) cmd(sessionID, prompt string, opts harness.LaunchOpts) string {
	base := "opencode"
	if opts.SkipPermissions {
		base += " --auto"
	}
	if prompt == "" {
		return base + " --session " + sessionID
	}
	payload, err := json.Marshal(map[string]string{"text": prompt})
	if err != nil {
		return base + " --session " + sessionID
	}
	body := fmt.Sprintf(`#!/bin/bash
rm -- "$0"
FLOW_OC_PAYLOAD=$(mktemp /tmp/flow-oc-inject.XXXXXX)
cat > "$FLOW_OC_PAYLOAD" <<'FLOW_OC_EOF'
%s
FLOW_OC_EOF
opencode api post /api/session/%s/prompt --data "$(cat "$FLOW_OC_PAYLOAD")" || { echo "flow: prompt injection failed" >&2; rm -f "$FLOW_OC_PAYLOAD"; exit 1; }
rm -f "$FLOW_OC_PAYLOAD" && exec %s --session %s
`, payload, sessionID, base, sessionID)
	path, err := WriteScript(body)
	if err != nil {
		return "echo 'flow: could not create launch script' >&2; exit 1"
	}
	return "bash " + spawner.ShellQuote(path)
}

func (o *opencode) SkipPermissionsRun(prompt string, _ harness.LaunchOpts) error {
	cmd := exec.Command("opencode", "run", "--auto", prompt)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Run()
}

func (o *opencode) AutoRunArgv(sessionID, prompt string, opts harness.LaunchOpts) []string {
	if opts.Inject != "" {
		prompt += "\n\n" + harness.InjectionMarker + "\n" + opts.Inject
	}
	return []string{"opencode", "run", "--auto", "--session", sessionID, prompt}
}

func (o *opencode) LiveSessionIDs() (map[string]int, error) {
	out, err := PSRunner()
	if err != nil {
		return nil, err
	}
	live := map[string]int{}
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.Contains(strings.ToLower(line), "opencode") {
			continue
		}
		if m := runningSessionRe.FindStringSubmatch(line); m != nil {
			id := strings.ToLower(m[1])
			live[id]++
		}
	}
	return live, nil
}

func runPS() ([]byte, error) { return exec.Command("ps", "-axo", "pid,command").Output() }

func (o *opencode) SkillInstallPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("no home dir: %w", err)
	}
	return filepath.Join(home, ".config", "opencode", "skills", "flow", "SKILL.md"), nil
}

func (o *opencode) SkillVersionPath() (string, error) {
	p, err := o.SkillInstallPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "VERSION"), nil
}

func flowContextPluginPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("no home dir: %w", err)
	}
	return filepath.Join(home, ".config", "opencode", "plugins", "flow-context", "index.js"), nil
}

func installFlowContextPlugin() error {
	p, err := flowContextPluginPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(p), err)
	}
	return os.WriteFile(p, []byte(flowContextPlugin), 0o644)
}

func uninstallFlowContextPlugin() error {
	p, err := flowContextPluginPath()
	if err != nil {
		return err
	}
	return os.RemoveAll(filepath.Dir(p))
}

func (o *opencode) InstallSkill(files fs.FS) error {
	p, err := o.SkillInstallPath()
	if err != nil {
		return err
	}
	base := filepath.Dir(p)
	if err := fs.WalkDir(files, ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		content, err := fs.ReadFile(files, rel)
		if err != nil {
			return fmt.Errorf("read embedded %s: %w", rel, err)
		}
		target := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("create %s: %w", filepath.Dir(target), err)
		}
		return os.WriteFile(target, content, 0o644)
	}); err != nil {
		return err
	}
	return installFlowContextPlugin()
}

func (o *opencode) UninstallSkill() error {
	p, err := o.SkillInstallPath()
	if err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Dir(p)); err != nil {
		return err
	}
	return uninstallFlowContextPlugin()
}

func (o *opencode) InstallSessionStartHook(string) (bool, error)       { return false, nil }
func (o *opencode) UninstallSessionStartHook(string) (bool, error)     { return false, nil }
func (o *opencode) InstallUserPromptSubmitHook(string) (bool, error)   { return false, nil }
func (o *opencode) UninstallUserPromptSubmitHook(string) (bool, error) { return false, nil }
func (o *opencode) InstallPostToolUseHook(string) (bool, error)        { return false, nil }
func (o *opencode) UninstallPostToolUseHook(string) (bool, error)      { return false, nil }
func (o *opencode) InstallPreToolUseHook(string) (bool, error)         { return false, nil }
func (o *opencode) UninstallPreToolUseHook(string) (bool, error)       { return false, nil }
func (o *opencode) InstallStopHook(string) (bool, error)               { return false, nil }
func (o *opencode) UninstallStopHook(string) (bool, error)             { return false, nil }

func writeScript(body string) (string, error) {
	f, err := os.CreateTemp("", "flow-oc-launch-*.sh")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(f.Name(), []byte(body), 0o600); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func runAPI(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), apiTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "opencode", append([]string{"api"}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if s := strings.TrimSpace(stderr.String()); s != "" {
			return nil, fmt.Errorf("%w: %s", err, s)
		}
		return nil, err
	}
	return stdout.Bytes(), nil
}
