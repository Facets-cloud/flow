package taskcost

import (
	"strings"
	"testing"
)

func TestCodexCumulativeSnapshotsAndModelChanges(t *testing.T) {
	s := `{"type":"turn_context","payload":{"model":"gpt-6.1-terra"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000000,"cached_input_tokens":200000,"output_tokens":100000}}}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000000,"cached_input_tokens":200000,"output_tokens":100000}}}}
{"type":"turn_context","payload":{"model":"gpt-6.1-sol"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":2000000,"cached_input_tokens":200000,"output_tokens":200000}}}}
`
	r := ParseCodex(strings.NewReader(s))
	if r.Reason != "" || r.Model != "multiple" || r.Input != 2000000 || r.Output != 200000 || r.Cost < 2.1549 || r.Cost > 2.1551 {
		t.Fatalf("unexpected result: %+v", r)
	}
}
func TestClaudeDeduplicatesAndUnknownPricing(t *testing.T) {
	s := `{"type":"assistant","message":{"id":"a","model":"claude-opus-5-5","usage":{"input_tokens":1000000,"output_tokens":10,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}
{"type":"assistant","message":{"id":"a","model":"claude-opus-5-5","usage":{"input_tokens":1000000,"output_tokens":1000000,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}
`
	r := ParseClaude(strings.NewReader(s))
	if r.Reason != "" || r.Input != 1000000 || r.Output != 1000000 || r.Cost != 24 {
		t.Fatalf("unexpected %+v", r)
	}
	r = ParseClaude(strings.NewReader(strings.ReplaceAll(s, "claude-opus-5-5", "unknown-model")))
	if r.Reason == "" {
		t.Fatal("unknown model must not have a price")
	}
}
func TestCodexRejectsResetAndMalformed(t *testing.T) {
	s := `{"type":"turn_context","payload":{"model":"gpt-6.1-terra"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"output_tokens":10}}}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1,"output_tokens":1}}}}
`
	if r := ParseCodex(strings.NewReader(s)); r.Reason == "" {
		t.Fatal("reset must be unknown")
	}
	if r := ParseCodex(strings.NewReader("{broken")); r.Reason == "" {
		t.Fatal("broken json must be unknown")
	}
}

func TestUsageMustHaveRequiredCounters(t *testing.T) {
	c := `{"type":"turn_context","payload":{"model":"gpt-6.1-terra"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":"bad","output_tokens":2}}}}
`
	if r := ParseCodex(strings.NewReader(c)); r.Reason == "" {
		t.Fatal("invalid counters accepted")
	}
	a := `{"type":"assistant","message":{"id":"a","model":"claude-opus-5-5","usage":{"output_tokens":2}}}`
	if r := ParseClaude(strings.NewReader(a)); r.Reason == "" {
		t.Fatal("missing counters accepted")
	}
}

func TestClaudeCacheWritesNeedDuration(t *testing.T) {
	s := `{"type":"assistant","message":{"id":"a","model":"claude-opus-5-5","usage":{"input_tokens":10,"output_tokens":5,"cache_creation_input_tokens":100,"cache_read_input_tokens":50}}}`
	if r := ParseClaude(strings.NewReader(s)); r.Reason == "" {
		t.Fatal("unknown cache duration accepted")
	}
	s = strings.Replace(s, `"cache_read_input_tokens":50`, `"cache_read_input_tokens":50,"cache_creation":{"ephemeral_5m_input_tokens":100,"ephemeral_1h_input_tokens":0}`, 1)
	r := ParseClaude(strings.NewReader(s))
	if r.Reason != "" || r.Input != 160 || r.Cached != 50 {
		t.Fatalf("cache usage: %+v", r)
	}
}

func TestClaudeSkipsZeroUsageSyntheticMessages(t *testing.T) {
	s := `{"type":"assistant","message":{"id":"a","model":"claude-opus-5-5","usage":{"input_tokens":100,"output_tokens":2}}}
{"type":"assistant","message":{"id":"b","model":"<synthetic>","usage":{"input_tokens":0,"output_tokens":0}}}
`
	r := ParseClaude(strings.NewReader(s))
	if r.Reason != "" || r.Model != "claude-opus-5-5" {
		t.Fatalf("synthetic zero record: %+v", r)
	}
}

func TestInvalidOptionalCacheCounterIsUnknown(t *testing.T) {
	s := `{"type":"turn_context","payload":{"model":"gpt-6.1-terra"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"cached_input_tokens":"bad","output_tokens":1}}}}
`
	if r := ParseCodex(strings.NewReader(s)); r.Reason == "" {
		t.Fatal("invalid cache counter accepted")
	}
}
