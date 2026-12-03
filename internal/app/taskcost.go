package app

import (
	"flow/internal/flowdb"
	"flow/internal/taskcost"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func costHarness(t *flowdb.Task) string {
	if t.Harness.Valid && t.Harness.String != "" {
		return t.Harness.String
	}
	return "claude"
}

// Collect all requested sessions in one traversal per harness.
func taskCosts(tasks []*flowdb.Task) map[string]taskcost.Result {
	results := map[string]taskcost.Result{}
	pending := map[string]map[string]*flowdb.Task{"claude": {}, "codex": {}}
	for _, t := range tasks {
		h := costHarness(t)
		if !t.SessionID.Valid || t.SessionID.String == "" {
			results[t.Slug] = taskcost.Result{Reason: "no bound session"}
			continue
		}
		if _, ok := pending[h]; !ok {
			results[t.Slug] = taskcost.Result{Reason: "session usage unavailable for " + h}
			continue
		}
		pending[h][t.SessionID.String] = t
	}
	home, err := os.UserHomeDir()
	if err != nil {
		for _, set := range pending {
			for _, t := range set {
				results[t.Slug] = taskcost.Result{Reason: "home directory unavailable"}
			}
		}
		return results
	}
	for h, set := range pending {
		if len(set) == 0 {
			continue
		}
		root := filepath.Join(home, ".claude", "projects")
		if h == "codex" {
			ch := os.Getenv("CODEX_HOME")
			if ch == "" {
				ch = filepath.Join(home, ".codex")
			}
			root = filepath.Join(ch, "sessions")
		}
		paths := map[string]string{}
		ambiguous := map[string]bool{}
		walkErr := filepath.WalkDir(root, func(path string, d os.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if d.IsDir() {
				return nil
			}
			name := strings.TrimSuffix(d.Name(), ".jsonl")
			if !strings.HasSuffix(d.Name(), ".jsonl") {
				return nil
			}
			id := name
			if h == "codex" {
				if len(name) < 37 || name[len(name)-37] != '-' {
					return nil
				}
				id = name[len(name)-36:]
			}
			if _, ok := set[id]; ok {
				if paths[id] != "" {
					ambiguous[id] = true
				}
				paths[id] = path
			}
			return nil
		})
		for id, t := range set {
			if walkErr != nil {
				results[t.Slug] = taskcost.Result{Reason: "session directory unavailable"}
				continue
			}
			if ambiguous[id] {
				results[t.Slug] = taskcost.Result{Reason: "multiple session files; attribution ambiguous"}
				continue
			}
			if paths[id] == "" {
				results[t.Slug] = taskcost.Result{Reason: "session file not found"}
				continue
			}
			f, e := os.Open(paths[id])
			if e != nil {
				results[t.Slug] = taskcost.Result{Reason: "session file unreadable"}
				continue
			}
			var r taskcost.Result
			if h == "claude" {
				r = taskcost.ParseClaude(f)
			} else {
				r = taskcost.ParseCodex(f)
			}
			f.Close()
			results[t.Slug] = r
		}
	}
	return results
}
func printTaskCost(t *flowdb.Task) {
	r := taskCosts([]*flowdb.Task{t})[t.Slug]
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
	if r.Reason != "" {
		fmt.Printf("cost:                  unknown (%s)\n", r.Reason)
	} else {
		fmt.Printf("cost:                  %s USD (API-price estimate; current session)\ncost_basis:            standard rates, snapshot %s; not actual billing\n", r.CostLabel(), taskcost.RateSnapshot)
	}
}
