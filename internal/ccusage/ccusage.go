// Package ccusage reads session estimates from a separately installed ccusage.
package ccusage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const Version = "20.1.2"
const maxOutput = 64 << 20

type Usage struct{ Input, Cached, Output int64 }
type Result struct {
	Model                 string
	Input, Cached, Output int64
	Cost                  float64
	Reason, LastActivity  string
	Breakdown             map[string]Usage
}

func (r Result) CostLabel() string {
	if r.Reason != "" {
		return "unknown"
	}
	return fmt.Sprintf("~$%.3f", r.Cost)
}
func (r Result) ModelLabel() string {
	if r.Model == "" {
		return "unknown (not available in verified session metadata)"
	}
	return r.Model
}

type Client struct {
	Path    string
	Timeout time.Duration
}
type bounded struct {
	bytes.Buffer
	limit int
}

func (b *bounded) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.limit {
		return 0, fmt.Errorf("output exceeds limit")
	}
	return b.Buffer.Write(p)
}
func (c Client) run(ctx context.Context, args ...string) ([]byte, error) {
	path := c.Path
	if path == "" {
		path = os.Getenv("FLOW_CCUSAGE_PATH")
	}
	if path == "" {
		path = "ccusage"
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(os.Environ(), "CCUSAGE_TELEMETRY_DISABLED=1", "DO_NOT_TRACK=1")
	out := &bounded{limit: maxOutput}
	cmd.Stdout = out
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("ccusage timed out")
		}
		return nil, fmt.Errorf("ccusage unavailable or failed")
	}
	return out.Bytes(), nil
}
func (c Client) version(ctx context.Context) error {
	b, e := c.run(ctx, "--version")
	if e != nil {
		return e
	}
	if strings.TrimSpace(string(b)) != "ccusage "+Version {
		return fmt.Errorf("unsupported ccusage version (requires %s)", Version)
	}
	return nil
}
func (c Client) Detail(ctx context.Context, source, id string) Result {
	if e := c.version(ctx); e != nil {
		return Result{Reason: e.Error()}
	}
	b, e := c.run(ctx, source, "session", "--id", id, "--json", "--offline", "--mode", "calculate")
	if e != nil {
		return Result{Reason: e.Error()}
	}
	var row map[string]json.RawMessage
	if json.Unmarshal(b, &row) != nil {
		return Result{Reason: "invalid ccusage JSON"}
	}
	r := decode(row, source, true)
	if canonical(source, stringVal(row, "sessionId")) != id {
		return Result{Reason: "ccusage session ID mismatch"}
	}
	return r
}
func (c Client) Bulk(ctx context.Context, source string) (map[string]Result, error) {
	if e := c.version(ctx); e != nil {
		return nil, e
	}
	b, e := c.run(ctx, source, "session", "--json", "--offline", "--mode", "calculate")
	if e != nil {
		return nil, e
	}
	var data struct {
		Sessions []map[string]json.RawMessage `json:"sessions"`
	}
	if json.Unmarshal(b, &data) != nil || data.Sessions == nil {
		return nil, fmt.Errorf("invalid ccusage JSON")
	}
	out := map[string]Result{}
	for _, row := range data.Sessions {
		id := canonical(source, stringVal(row, "sessionId"))
		if id == "" {
			continue
		}
		if _, ok := out[id]; ok {
			out[id] = Result{Reason: "multiple session rows; attribution ambiguous"}
			continue
		}
		out[id] = decode(row, source, false)
	}
	return out, nil
}
func stringVal(m map[string]json.RawMessage, k string) string {
	var s string
	_ = json.Unmarshal(m[k], &s)
	return s
}
func canonical(source, id string) string {
	if source == "claude" {
		return id
	}
	if source != "codex" {
		return ""
	}
	s := strings.TrimSuffix(strings.TrimSuffix(id, ".zst"), ".jsonl")
	s = filepath.Base(s)
	if len(s) == 36 {
		return s
	}
	if len(s) > 37 && s[len(s)-37] == '-' {
		return s[len(s)-36:]
	}
	return ""
}
func decode(row map[string]json.RawMessage, source string, detail bool) Result {
	r := Result{Breakdown: map[string]Usage{}, LastActivity: stringVal(row, "lastActivity")}
	var estimated []string
	if raw, ok := row["estimatedModels"]; ok && (json.Unmarshal(raw, &estimated) != nil || len(estimated) > 0) {
		r.Reason = "ccusage estimated model pricing"
	}
	var unpriced []string
	if raw, ok := row["unpricedModels"]; ok && (json.Unmarshal(raw, &unpriced) != nil || len(unpriced) > 0) {
		r.Reason = "ccusage missing model pricing"
	}
	key := "totalCost"
	if source == "codex" && !detail {
		key = "costUSD"
	}
	v, ok := row[key]
	if !ok || string(v) == "null" || json.Unmarshal(v, &r.Cost) != nil || math.IsNaN(r.Cost) || math.IsInf(r.Cost, 0) || r.Cost < 0 {
		r.Reason = "ccusage cost unavailable"
		return r
	}
	var models map[string]json.RawMessage
	if source == "codex" {
		if json.Unmarshal(row["models"], &models) != nil || len(models) == 0 {
			r.Reason = "ccusage model details unavailable"
			return r
		}
	} else {
		var entries []map[string]json.RawMessage
		if json.Unmarshal(row["modelBreakdowns"], &entries) != nil || len(entries) == 0 {
			r.Reason = "ccusage model details unavailable"
			return r
		}
		models = map[string]json.RawMessage{}
		for _, entry := range entries {
			name := stringVal(entry, "modelName")
			b, _ := json.Marshal(entry)
			if name == "" {
				r.Reason = "ccusage model details unavailable"
				return r
			}
			models[name] = b
		}
	}
	names := make([]string, 0, len(models))
	for name, raw := range models {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || len(fields["inputTokens"]) == 0 || string(fields["inputTokens"]) == "null" || len(fields["outputTokens"]) == 0 || string(fields["outputTokens"]) == "null" {
			r.Reason = "invalid ccusage model usage"
			return r
		}
		var m struct {
			Input     int64 `json:"inputTokens"`
			Cached    int64 `json:"cacheReadTokens"`
			Write     int64 `json:"cacheCreationTokens"`
			Output    int64 `json:"outputTokens"`
			Missing   bool  `json:"missingPricing"`
			Fallback  bool  `json:"isFallback"`
			Estimated bool  `json:"estimatedPricing"`
		}
		if json.Unmarshal(raw, &m) != nil || m.Input < 0 || m.Cached < 0 || m.Output < 0 || m.Write < 0 {
			r.Reason = "invalid ccusage model usage"
			return r
		}
		if m.Missing {
			r.Reason = "ccusage missing model pricing"
		}
		if m.Fallback {
			r.Reason = "ccusage model pricing fallback"
		}
		if m.Estimated {
			r.Reason = "ccusage estimated model pricing"
		}
		r.Breakdown[name] = Usage{m.Input, m.Cached, m.Output}
		r.Input += m.Input + m.Cached + m.Write
		r.Cached += m.Cached
		r.Output += m.Output
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) == 1 {
		r.Model = names[0]
	} else {
		r.Model = "multiple"
	}
	return r
}
