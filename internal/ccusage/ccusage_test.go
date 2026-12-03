package ccusage

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sid = "01a23697-6663-7420-b0bc-e20555be7dd1"

func fake(t *testing.T, output string) (string, string) {
	t.Helper()
	d := t.TempDir()
	p := filepath.Join(d, "ccusage")
	log := filepath.Join(d, "calls")
	script := "#!/bin/sh\n" + `if [ "$1" = "--version" ]; then echo 'ccusage 20.1.2'; exit; fi
printf '%s\n' "$*|$CCUSAGE_TELEMETRY_DISABLED" >> "$FAKE_CALLS"
printf '%s' "$FAKE_OUTPUT"
`
	if err := os.WriteFile(p, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_OUTPUT", output)
	t.Setenv("FAKE_CALLS", log)
	return p, log
}
func TestDetailExactIdentityAndPrice(t *testing.T) {
	p, _ := fake(t, `{"sessionId":"2026/12/02/rollout-2026-12-02T17-20-21-`+sid+`","totalCost":2.5,"models":{"gpt-6.1-terra":{"inputTokens":4,"outputTokens":2,"cacheReadTokens":10,"isFallback":false}}}`)
	c := Client{Path: p, Timeout: time.Second}
	r := c.Detail(context.Background(), "codex", sid)
	if r.Reason != "" || r.Cost != 2.5 || r.Model != "gpt-6.1-terra" {
		t.Fatalf("%+v", r)
	}
	r = c.Detail(context.Background(), "codex", "11a23697-6663-7420-b0bc-e20555be7dd1")
	if r.Reason == "" {
		t.Fatal("mismatching ID accepted")
	}
}
func TestBulkOneCallAndRejectAmbiguousAndUnpriced(t *testing.T) {
	p, log := fake(t, `{"sessions":[{"sessionId":"2026/rollout-`+sid+`","costUSD":1.2,"models":{"gpt-x":{"isFallback":false}}},{"sessionId":"other/rollout-`+sid+`","costUSD":1.3,"models":{"gpt-x":{}}},{"sessionId":"01a23697-6663-7420-b0bc-e20555be7dd2","costUSD":0,"models":{"mystery":{"missingPricing":true}}}]}`)
	c := Client{Path: p, Timeout: time.Second}
	m, err := c.Bulk(context.Background(), "codex")
	if err != nil {
		t.Fatal(err)
	}
	if m[sid].Reason == "" || m["01a23697-6663-7420-b0bc-e20555be7dd2"].Reason == "" {
		t.Fatalf("must reject ambiguous/unpriced: %+v", m)
	}
	b, _ := os.ReadFile(log)
	if strings.Count(string(b), "codex session") != 1 || !strings.Contains(string(b), "--offline") || !strings.Contains(string(b), "|1") {
		t.Fatalf("calls: %s", b)
	}
}
func TestUnavailableAndBadJSON(t *testing.T) {
	c := Client{Path: "/no/such/ccusage", Timeout: time.Second}
	if r := c.Detail(context.Background(), "claude", sid); r.Reason == "" {
		t.Fatal("missing executable accepted")
	}
	p, _ := fake(t, `{broken`)
	c.Path = p
	if r := c.Detail(context.Background(), "claude", sid); r.Reason == "" {
		t.Fatal("malformed output accepted")
	}
}

func TestNullCostAndFallbackAreUnknown(t *testing.T) {
	for _, body := range []string{
		`{"sessionId":"` + sid + `","totalCost":null,"models":{"m":{}}}`,
		`{"sessionId":"` + sid + `","totalCost":1,"models":{"m":{"isFallback":true}}}`,
		`{"sessionId":"` + sid + `","totalCost":1,"models":{"m":{"missingPricing":true}}}`,
	} {
		p, _ := fake(t, body)
		r := (Client{Path: p, Timeout: time.Second}).Detail(context.Background(), "codex", sid)
		if r.Reason == "" {
			t.Fatalf("accepted incomplete: %s", body)
		}
	}
}
func TestTimeout(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ccusage")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexec sleep 5\n"), 0755); err != nil {
		t.Fatal(err)
	}
	r := (Client{Path: p, Timeout: 20 * time.Millisecond}).Detail(context.Background(), "claude", sid)
	if !strings.Contains(r.Reason, "timed out") {
		t.Fatalf("%+v", r)
	}
}
func TestClaudeBulk(t *testing.T) {
	p, _ := fake(t, `{"sessions":[{"sessionId":"`+sid+`","totalCost":1.25,"modelBreakdowns":[{"modelName":"claude-opus-5-5","inputTokens":10,"cacheReadTokens":100,"outputTokens":3}]}]}`)
	m, e := (Client{Path: p, Timeout: time.Second}).Bulk(context.Background(), "claude")
	if e != nil || m[sid].Reason != "" || m[sid].Cost != 1.25 {
		t.Fatalf("%+v %v", m, e)
	}
}

func TestConfiguredExecutablePath(t *testing.T) {
	p, _ := fake(t, `{"sessionId":"`+sid+`","totalCost":1,"models":{"gpt-6.1-terra":{"inputTokens":1,"outputTokens":1}}}`)
	t.Setenv("FLOW_CCUSAGE_PATH", p)
	t.Setenv("PATH", t.TempDir())
	r := (Client{Timeout: time.Second}).Detail(context.Background(), "codex", sid)
	if r.Reason != "" || r.Cost != 1 {
		t.Fatalf("configured path: %+v", r)
	}
}

func TestMissingModelTokenFieldsAreUnknown(t *testing.T) {
	p, _ := fake(t, `{"sessionId":"`+sid+`","totalCost":1,"models":{"model":{"isFallback":false}}}`)
	r := (Client{Path: p, Timeout: time.Second}).Detail(context.Background(), "codex", sid)
	if r.Reason == "" {
		t.Fatal("incomplete model accepted")
	}
}

func TestTopLevelUnpricedModelsAreUnknown(t *testing.T) {
	p, _ := fake(t, `{"sessionId":"`+sid+`","totalCost":1,"unpricedModels":["m"],"models":{"m":{"inputTokens":1,"outputTokens":2}}}`)
	r := (Client{Path: p, Timeout: time.Second}).Detail(context.Background(), "codex", sid)
	if r.Reason == "" {
		t.Fatal("unpriced model accepted")
	}
}

func TestEstimatedModelPricingIsNotACompleteEstimate(t *testing.T) {
	p, _ := fake(t, `{"sessionId":"`+sid+`","totalCost":1,"models":{"m":{"inputTokens":1,"outputTokens":2,"estimatedPricing":true}}}`)
	r := (Client{Path: p, Timeout: time.Second}).Detail(context.Background(), "codex", sid)
	if r.Reason == "" {
		t.Fatal("estimated model pricing silently accepted")
	}
}

func TestTopLevelEstimatedModelsAreUnknown(t *testing.T) {
	p, _ := fake(t, `{"sessionId":"`+sid+`","totalCost":1,"estimatedModels":["m"],"models":{"m":{"inputTokens":1,"outputTokens":2}}}`)
	r := (Client{Path: p, Timeout: time.Second}).Detail(context.Background(), "codex", sid)
	if r.Reason == "" {
		t.Fatal("estimated model accepted")
	}
}
