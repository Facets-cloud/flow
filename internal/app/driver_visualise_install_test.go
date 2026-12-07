package app

import (
	"io/fs"
	"strings"
	"testing"
)

func TestDriverOffersVisualiseInstallOnlyWithApproval(t *testing.T) {
	b, err := fs.ReadFile(skillFiles(), "references/driver.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.Join(strings.Fields(string(b)), " ")
	for _, want := range []string{
		"Install the visualise plugin so I can show this as a page? (yes/no)",
		"claude plugin marketplace add Facets-cloud/visualise-plugin",
		"claude plugin install visualise@visualise-plugin",
		"/reload-plugins",
		"don't ask again this session",
		"fall back to text",
		"Never install without that yes",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("driver.md missing %q", want)
		}
	}
}
