package app

import (
	"io/fs"
	"strings"
	"testing"
)

// driver.md tells drivers never to go quiet: every user input is
// acknowledged at once and delegated work is reported when it lands.
func TestDriverMDNeverGoesQuiet(t *testing.T) {
	b, err := fs.ReadFile(skillFiles(), "references/driver.md")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(strings.Fields(string(b)), " ")
	want := "**Never go quiet.** Acknowledge every user input at once, say what you delegated and to which child, and report when it lands."
	if !strings.Contains(got, want) {
		t.Errorf("driver.md missing %q", want)
	}
}
