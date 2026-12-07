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
		"codex plugin marketplace add Facets-cloud/visualise-plugin",
		"codex plugin add visualise@visualise-plugin",
		"Present the decision as text now",
		"page is available next session",
		"/reload-plugins",
		"don't ask again this session",
		"fall back to text",
		"Never install without that yes",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("driver.md missing %q", want)
		}
	}
	for _, stale := range []string{
		"/plugin marketplace add Facets-cloud/visualise-plugin",
		"/plugin install visualise@visualise-plugin",
	} {
		if strings.Contains(doc, stale) {
			t.Errorf("driver.md still contains Claude-only command %q", stale)
		}
	}
}
