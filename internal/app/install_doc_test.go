package app

import (
	"os"
	"strings"
	"testing"
)

// TestInstallDocIsAgentReady pins the shape of INSTALL.md — the file a
// coding agent follows when the user pastes "Install flow from
// https://github.com/Facets-cloud/flow". It must name the one-line
// installer, the PATH check, `flow init`, both verification commands,
// both OSes, and the sudo rule, and stay short enough to be followed
// verbatim.
func TestInstallDocIsAgentReady(t *testing.T) {
	b, err := os.ReadFile("../../INSTALL.md")
	if err != nil {
		t.Fatalf("INSTALL.md must exist at the repo root: %v", err)
	}
	doc := string(b)
	for _, want := range []string{
		"https://raw.githubusercontent.com/Facets-cloud/flow/main/install.sh",
		"uname -s",
		"PATH",
		"flow init",
		"flow --version",
		"flow list tasks",
		"macOS",
		"Linux",
		"sudo",
		"tmux",
		"FLOW_INSTALL_DIR",
		"FLOW_VERSION",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("INSTALL.md lacks %q", want)
		}
	}
	// Agent docs drift into essays; keep this one a checklist.
	if n := strings.Count(doc, "\n"); n > 140 {
		t.Errorf("INSTALL.md is %d lines; keep it under 140 so an agent follows it verbatim", n)
	}
	// Homebrew is not an install path (no tap exists); the agent must not
	// send users to one.
	if strings.Contains(strings.ToLower(doc), "brew") {
		t.Errorf("INSTALL.md mentions Homebrew; the install path is install.sh only")
	}
	// Both OSes use the same path; the doc must not tell Linux users to
	// run a macOS-only command unconditionally.
	if strings.Contains(doc, "xattr") && !strings.Contains(doc, "macOS only") && !strings.Contains(doc, "macOS:") {
		t.Errorf("INSTALL.md mentions xattr without scoping it to macOS")
	}
}

// TestReadmeLinuxFacts — the README's install and platform sections must
// match what ships: install.sh for macOS and Linux, tmux as a Linux tab
// backend, and the printed handoff when no supported terminal is found.
func TestReadmeLinuxFacts(t *testing.T) {
	b, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	for _, want := range []string{
		"https://raw.githubusercontent.com/Facets-cloud/flow/main/install.sh",
		"INSTALL.md",
		"macOS and Linux",
		"tmux",
		"no supported terminal",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("README lacks %q", want)
		}
	}
	// The manual install must not be a macOS-only download recipe.
	if strings.Contains(doc, "releases/latest/download/flow-darwin-") {
		t.Errorf("README still hard-codes the darwin binary download; use install.sh")
	}
	if strings.Contains(doc, "Linux + tmux/wezterm") {
		t.Errorf("README still lists Linux + tmux as needing contributors")
	}
}
