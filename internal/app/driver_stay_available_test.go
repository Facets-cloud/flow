package app

import (
	"io/fs"
	"strings"
	"testing"
)

// SKILL.md tells drivers to keep the main conversation available to
// receive the user's messages: delegate the work instead of blocking on it.
func TestSkillKeepsDriverAvailable(t *testing.T) {
	b, err := fs.ReadFile(skillFiles(), "SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(strings.Fields(string(b)), " ")
	want := "Stay available to the person. Start the helper, say in one line what is being done, and end the turn. Never wait, poll or sleep for a helper."
	if !strings.Contains(got, want) {
		t.Errorf("SKILL.md missing %q", want)
	}
	if strings.Contains(got, "Never go quiet") {
		t.Errorf("SKILL.md still has the old \"Never go quiet\" line")
	}
}
