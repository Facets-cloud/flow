package app

import (
	"context"
	"flow/internal/ccusage"
	"flow/internal/flowdb"
	"fmt"
	"sort"
)

func costHarness(t *flowdb.Task) string {
	if t.Harness.Valid && t.Harness.String != "" {
		return t.Harness.String
	}
	return "claude"
}

// taskCosts obtains at most one bulk report for each supported harness.
func taskCosts(tasks []*flowdb.Task) map[string]ccusage.Result {
	results := map[string]ccusage.Result{}
	buckets := map[string][]*flowdb.Task{"claude": {}, "codex": {}}
	for _, t := range tasks {
		h := costHarness(t)
		if !t.SessionID.Valid || t.SessionID.String == "" {
			results[t.Slug] = ccusage.Result{Reason: "no bound session"}
			continue
		}
		if _, ok := buckets[h]; !ok {
			results[t.Slug] = ccusage.Result{Reason: "session usage unavailable for " + h}
			continue
		}
		buckets[h] = append(buckets[h], t)
	}
	c := ccusage.Client{}
	for h, ts := range buckets {
		if len(ts) == 0 {
			continue
		}
		rows, err := c.Bulk(context.Background(), h)
		for _, t := range ts {
			if err != nil {
				results[t.Slug] = ccusage.Result{Reason: err.Error()}
				continue
			}
			r, ok := rows[t.SessionID.String]
			if !ok {
				r = ccusage.Result{Reason: "session not found in ccusage report"}
			}
			results[t.Slug] = r
		}
	}
	return results
}
func taskCost(t *flowdb.Task) ccusage.Result {
	if !t.SessionID.Valid || t.SessionID.String == "" {
		return ccusage.Result{Reason: "no bound session"}
	}
	h := costHarness(t)
	if h != "claude" && h != "codex" {
		return ccusage.Result{Reason: "session usage unavailable for " + h}
	}
	return (ccusage.Client{}).Detail(context.Background(), h, t.SessionID.String)
}
func printTaskCost(t *flowdb.Task) {
	r := taskCost(t)
	fmt.Printf("harness:               %s\nmodel:                 %s\n", costHarness(t), r.ModelLabel())
	if t.Model.Valid && t.Model.String != "" {
		fmt.Printf("configured_model:      %s\n", t.Model.String)
	}
	if t.Effort.Valid && t.Effort.String != "" {
		fmt.Printf("configured_effort:     %s\n", t.Effort.String)
	}
	if len(r.Breakdown) > 0 {
		fmt.Printf("usage:                 %d input (%d cached), %d output\n", r.Input, r.Cached, r.Output)
		if r.Model == "multiple" {
			models := make([]string, 0, len(r.Breakdown))
			for m := range r.Breakdown {
				models = append(models, m)
			}
			sort.Strings(models)
			for _, m := range models {
				u := r.Breakdown[m]
				fmt.Printf("  %s: %d input, %d cached, %d output\n", m, u.Input, u.Cached, u.Output)
			}
		}
	}
	if r.LastActivity != "" {
		fmt.Printf("usage_last_activity:   %s\n", r.LastActivity)
	}
	if r.Reason != "" {
		fmt.Printf("cost:                  unknown (%s)\n", r.Reason)
	} else {
		fmt.Printf("cost:                  %s USD (API-price estimate; current session)\ncost_basis:            ccusage %s, offline prices; not actual billing\n", r.CostLabel(), ccusage.Version)
	}
}
