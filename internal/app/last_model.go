package app

import (
	"bytes"
	"encoding/json"
	"flow/internal/flowdb"
	"flow/internal/harness/claude"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const modelTailLimit = 512 * 1024

var modelSessionID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// lastObservedModel uses bounded session discovery and reads at most 512 KiB.
// No result is preferable to scanning a full transcript on an interactive show.
func lastObservedModel(t *flowdb.Task) string {
	if !t.SessionID.Valid || !modelSessionID.MatchString(t.SessionID.String) {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	sid := t.SessionID.String
	h := taskHarnessLabel(t)
	var files []string
	switch h {
	case "claude":
		root := filepath.Join(home, ".claude", "projects")
		p := filepath.Join(root, claude.EncodeCwd(t.WorkDir), sid+".jsonl")
		if _, err := os.Stat(p); err == nil {
			files = []string{p}
		} else {
			files, _ = filepath.Glob(filepath.Join(root, "*", sid+".jsonl"))
		}
	case "codex":
		if !t.SessionStarted.Valid {
			return ""
		}
		ts, err := time.Parse(time.RFC3339, t.SessionStarted.String)
		if err != nil {
			return ""
		}
		root := os.Getenv("CODEX_HOME")
		if root == "" {
			root = filepath.Join(home, ".codex")
		}
		for _, base := range []string{"sessions", "archived_sessions"} {
			for _, shift := range []int{-1, 0, 1} {
				day := ts.UTC().AddDate(0, 0, shift)
				dir := filepath.Join(root, base, day.Format("2006"), day.Format("01"), day.Format("02"))
				m, _ := filepath.Glob(filepath.Join(dir, "*-"+sid+".jsonl"))
				files = append(files, m...)
			}
		}
	default:
		return ""
	}
	// Multiple matching files cannot safely be attributed without a full scan.
	if len(files) != 1 {
		return ""
	}
	return modelFromTail(files[0], h)
}
func modelFromTail(path, harness string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	return modelFromReader(f, st.Size(), harness)
}

// modelFromReader reuses the recent bytes when extending the search window.
func modelFromReader(r io.ReaderAt, size int64, harness string) string {
	if size <= 0 {
		return ""
	}
	start := size - 64*1024
	if start < 0 {
		start = 0
	}
	recent := make([]byte, int(size-start))
	if _, err := r.ReadAt(recent, start); err != nil {
		return ""
	}
	if model := modelFromBytes(recent, start > 0, harness); model != "" {
		return model
	}
	if start == 0 {
		return ""
	}
	earliest := size - modelTailLimit
	if earliest < 0 {
		earliest = 0
	}
	if earliest >= start {
		return ""
	}
	prefix := make([]byte, int(start-earliest))
	if _, err := r.ReadAt(prefix, earliest); err != nil {
		return ""
	}
	return modelFromBytes(append(prefix, recent...), earliest > 0, harness)
}
func modelFromBytes(buf []byte, partialStart bool, harness string) string {
	if partialStart {
		if i := bytes.IndexByte(buf, '\n'); i >= 0 {
			buf = buf[i+1:]
		} else {
			return ""
		}
	}
	// Ignore an in-progress last record; only parse complete JSONL lines.
	if len(buf) > 0 && buf[len(buf)-1] != '\n' {
		if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
			buf = buf[:i+1]
		} else {
			return ""
		}
	}
	for len(buf) > 0 {
		buf = bytes.TrimSuffix(buf, []byte{'\n'})
		i := bytes.LastIndexByte(buf, '\n')
		line := buf[i+1:]
		var e struct {
			Type    string `json:"type"`
			Message struct {
				Model string `json:"model"`
			} `json:"message"`
			Payload struct {
				Model string `json:"model"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &e) == nil {
			model := ""
			if harness == "claude" && e.Type == "assistant" {
				model = e.Message.Model
			}
			if harness == "codex" && e.Type == "turn_context" {
				model = e.Payload.Model
			}
			model = strings.TrimSpace(model)
			if model != "" && !strings.HasPrefix(model, "<") {
				return model
			}
		}
		if i < 0 {
			break
		}
		buf = buf[:i+1]
	}
	return ""
}
