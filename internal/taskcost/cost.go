// Package taskcost computes indicative API prices from local harness metadata.
package taskcost

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

const RateSnapshot = "2026-12-02"

// USD per million tokens, standard API rates, not subscription billing.
// Sources: https://developers.openai.com/api/docs/pricing and
// https://platform.claude.com/docs/en/about-claude/pricing
var prices = map[string][5]float64{
	"gpt-6.1-terra":     {0.5, 0.025, 2.5, 0.625, 1.25},
	"gpt-6.1-sol":       {1, 0.05, 5, 1.25, 2.5},
	"gpt-6.2-sol":       {2, 0.1, 10, 2.5, 5},
	"gpt-5.6-sol":       {2.5, 0.25, 15, 3.125, 6.25},
	"claude-opus-5-5":   {4, 0.2, 20, 5, 8},
	"claude-sonnet-5-5": {2, 0.1, 10, 2.5, 4},
}

type Result struct {
	Model                 string
	Input, Cached, Output int64
	Cost                  float64
	Reason                string
	Breakdown             map[string]Usage
}
type Usage struct{ Input, Cached, Output, Write5, WriteLong int64 }

func (r *Result) fail(s string) {
	if r.Reason == "" {
		r.Reason = s
	}
}
func (r *Result) finish() {
	if len(r.Breakdown) == 0 {
		r.fail("session usage unavailable")
		return
	}
	for model, u := range r.Breakdown {
		if r.Model == "" {
			r.Model = model
		} else if r.Model != model {
			r.Model = "multiple"
		}
		r.Input += u.Input
		r.Cached += u.Cached
		r.Output += u.Output
		p, ok := prices[model]
		if !ok {
			r.fail("no rate for model " + model)
			continue
		}
		if u.Input < 0 || u.Cached < 0 || u.Output < 0 || u.Write5 < 0 || u.WriteLong < 0 {
			r.fail("invalid token counts")
			continue
		}
		r.Cost += (float64(u.Input)*p[0] + float64(u.Cached)*p[1] + float64(u.Output)*p[2] + float64(u.Write5)*p[3] + float64(u.WriteLong)*p[4]) / 1e6
	}
}
func scan(rd io.Reader, visit func(map[string]json.RawMessage)) string {
	s := bufio.NewScanner(rd)
	s.Buffer(make([]byte, 65536), 32*1024*1024)
	for s.Scan() {
		var e map[string]json.RawMessage
		if json.Unmarshal(s.Bytes(), &e) != nil {
			return "malformed or incomplete session record"
		}
		visit(e)
	}
	if s.Err() != nil {
		return "session read failed"
	}
	return ""
}
func rawString(m map[string]json.RawMessage, k string) string {
	var v string
	_ = json.Unmarshal(m[k], &v)
	return v
}
func object(m map[string]json.RawMessage, k string) map[string]json.RawMessage {
	var v map[string]json.RawMessage
	_ = json.Unmarshal(m[k], &v)
	return v
}
func number(m map[string]json.RawMessage, k string) int64 {
	var n int64
	_ = json.Unmarshal(m[k], &n)
	return n
}
func validCounters(m map[string]json.RawMessage, keys ...string) bool {
	for _, k := range keys {
		v, ok := m[k]
		if !ok {
			return false
		}
		var n int64
		if json.Unmarshal(v, &n) != nil || n < 0 {
			return false
		}
	}
	return true
}
func validOptional(m map[string]json.RawMessage, keys ...string) bool {
	for _, k := range keys {
		if _, ok := m[k]; ok && !validCounters(m, k) {
			return false
		}
	}
	return true
}
func add(m map[string]Usage, model string, u Usage) {
	v := m[model]
	v.Input += u.Input
	v.Cached += u.Cached
	v.Output += u.Output
	v.Write5 += u.Write5
	v.WriteLong += u.WriteLong
	m[model] = v
}
func ParseClaude(rd io.Reader) Result {
	r := Result{Breakdown: map[string]Usage{}}
	type msg struct {
		model string
		u     Usage
	}
	messages := map[string]msg{}
	err := scan(rd, func(e map[string]json.RawMessage) {
		if rawString(e, "type") != "assistant" {
			return
		}
		m := object(e, "message")
		u := object(m, "usage")
		if u == nil {
			return
		}
		if !validCounters(u, "input_tokens", "output_tokens") || !validOptional(u, "cache_creation_input_tokens", "cache_read_input_tokens") {
			r.fail("invalid usage counters")
			return
		}
		id, model := rawString(m, "id"), rawString(m, "model")
		if id == "" || model == "" {
			r.fail("assistant usage missing message ID or model")
			return
		}
		w := number(u, "cache_creation_input_tokens")
		c := object(u, "cache_creation")
		if !validOptional(c, "ephemeral_5m_input_tokens", "ephemeral_1h_input_tokens") {
			r.fail("invalid cache write counters")
			return
		}
		w5, wl := number(c, "ephemeral_5m_input_tokens"), number(c, "ephemeral_1h_input_tokens")
		if w != w5+wl {
			r.fail("cache write duration unavailable")
		}
		if old, ok := messages[id]; ok && old.model != model {
			r.fail("message ID has multiple models")
			return
		}
		messages[id] = msg{model, Usage{number(u, "input_tokens"), number(u, "cache_read_input_tokens"), number(u, "output_tokens"), w5, wl}}
	})
	if err != "" {
		r.fail(err)
	}
	for _, m := range messages {
		if m.u == (Usage{}) {
			continue
		}
		add(r.Breakdown, m.model, m.u)
	}
	r.finish()
	for _, u := range r.Breakdown {
		r.Input += u.Cached + u.Write5 + u.WriteLong
	}
	return r
}
func ParseCodex(rd io.Reader) Result {
	r := Result{Breakdown: map[string]Usage{}}
	model := ""
	var prev [4]int64
	err := scan(rd, func(e map[string]json.RawMessage) {
		p := object(e, "payload")
		typ := rawString(e, "type")
		if typ == "turn_context" {
			model = rawString(p, "model")
			return
		}
		if typ != "event_msg" || rawString(p, "type") != "token_count" {
			return
		}
		u := object(object(p, "info"), "total_token_usage")
		if u == nil {
			return
		}
		if !validCounters(u, "input_tokens", "output_tokens") || !validOptional(u, "cached_input_tokens", "cache_write_input_tokens") {
			r.fail("invalid usage counters")
			return
		}
		now := [4]int64{number(u, "input_tokens"), number(u, "cached_input_tokens"), number(u, "output_tokens"), number(u, "cache_write_input_tokens")}
		var d [4]int64
		for i := range now {
			d[i] = now[i] - prev[i]
			if d[i] < 0 {
				r.fail("cumulative token counters reset")
			}
		}
		prev = now
		if d == [4]int64{} {
			return
		}
		if model == "" {
			r.fail("usage has no observed model")
			return
		}
		if d[3] != 0 {
			r.fail("cache write duration unavailable")
			return
		}
		if d[1] > d[0] {
			r.fail("cached input exceeds input")
			return
		}
		add(r.Breakdown, model, Usage{Input: d[0] - d[1], Cached: d[1], Output: d[2]})
	})
	if err != "" {
		r.fail(err)
	}
	r.finish()
	r.Input += r.Cached
	return r
}
func (r Result) CostLabel() string {
	if r.Reason != "" {
		return "unknown"
	}
	return fmt.Sprintf("~$%.3f", r.Cost)
}
func (r Result) ModelLabel() string {
	if strings.TrimSpace(r.Model) == "" {
		return "unknown (not available in verified session metadata)"
	}
	return r.Model
}
