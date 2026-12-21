package app

import (
	"io/fs"
	"strings"
	"testing"
)

// SKILL.md gives a concrete inline-vs-delegate test instead of the old
// "how to split is your call" escape hatch, so drivers actually spawn
// children for multi-part work.
func TestSkillHasConcreteDelegationRule(t *testing.T) {
	b, err := fs.ReadFile(skillFiles(), "SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	// Collapse wrapping so the assertion is independent of line breaks.
	got := strings.Join(strings.Fields(string(b)), " ")
	want := "Coordinate and stay available. You may write a few lines to answer or make a requested trivial fix. Delegate feature work and all other development, even if it looks quick."
	if !strings.Contains(got, want) {
		t.Errorf("SKILL.md missing the concrete delegation test:\n%s", want)
	}
	for _, old := range []string{"How to split is your call", "small work may stay inline"} {
		if strings.Contains(got, old) {
			t.Errorf("SKILL.md still carries the old escape hatch %q", old)
		}
	}
}
