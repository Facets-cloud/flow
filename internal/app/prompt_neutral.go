package app

import (
	"path/filepath"
	"strings"

	"flow/internal/harness/antigravity"
	"flow/internal/harness/codex"
)

// Session prompts are read by Claude Code, Codex, prx or Antigravity, so they never assume
// one harness. Claude Code has a Skill tool; Codex lists installed skills
// and reads SKILL.md by path, so the Codex install path is spelled out.
// Kept shell-safe (no quotes, backticks or dollar signs): bootstrap
// prompts are shell-quoted as one positional argument.

// flowSkillStep is the "load the flow skill" instruction (no step number,
// no trailing period).
func flowSkillStep() string {
	return "Load the flow skill: " + flowSkillHow()
}

// flowSkillHow says how to load the flow skill in either harness (no
// leading verb, no trailing period); hook text prefixes its own wording.
func flowSkillHow() string {
	s := "invoke it via the Skill tool if your harness has one (prx: activate_skills); otherwise read its SKILL.md"
	var where []string
	if p, err := codex.New().SkillInstallPath(); err == nil {
		where = append(where, "Codex: "+p)
	}
	if p, err := antigravity.New().SkillInstallPath(); err == nil {
		where = append(where, "Antigravity: "+p)
	}
	if len(where) > 0 {
		s += " (" + strings.Join(where, "; ") + ")"
	}
	return s + " and the references/ files it points to on demand"
}

// helperGuideStep points to the installed reference without activating the core skill.
func helperGuideStep() string {
	var paths []string
	for _, h := range allHarnesses() {
		if p, err := h.SkillInstallPath(); err == nil {
			paths = append(paths, string(h.Name())+": "+filepath.Join(filepath.Dir(p), "references", "helper.md"))
		}
	}
	step := "Read the Flow helper guide references/helper.md in your harness's installed flow skill"
	if len(paths) > 0 {
		step += " (" + strings.Join(paths, "; ") + ")"
	}
	return step
}

// repoInstructionFiles names the per-repo instruction files both
// harnesses honor.
const repoInstructionFiles = "CLAUDE.md / AGENTS.md"
