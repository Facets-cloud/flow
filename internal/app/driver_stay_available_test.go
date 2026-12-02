package app

import (
	"io/fs"
	"strings"
	"testing"
)

// driver.md tells drivers to keep the main conversation available to
// receive the user's messages: delegate the work instead of blocking on it.
func TestDriverMDStaysAvailable(t *testing.T) {
	b, err := fs.ReadFile(skillFiles(), "references/driver.md")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(strings.Fields(string(b)), " ")
	want := "**Stay available.** The driver conversation must always be free to receive the user's messages. Don't block it doing work yourself: delegate the work and reply to the user right away."
	if !strings.Contains(got, want) {
		t.Errorf("driver.md missing %q", want)
	}
	if strings.Contains(got, "Never go quiet") {
		t.Errorf("driver.md still has the old \"Never go quiet\" line")
	}
}
