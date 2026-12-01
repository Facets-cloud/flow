package antigravity

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"flow/internal/harness"
)

// transcriptPath returns the conversation's step log under
// brain/<id>/.system_generated/logs/. transcript_full.jsonl is preferred:
// transcript.jsonl truncates long fields (marked by truncated_fields).
func transcriptPath(sessionID string) (string, error) {
	d, err := appDataDir()
	if err != nil {
		return "", err
	}
	logs := filepath.Join(d, "brain", sessionID, ".system_generated", "logs")
	for _, name := range []string{"transcript_full.jsonl", "transcript.jsonl"} {
		p := filepath.Join(logs, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("Antigravity transcript not found: no transcript_full.jsonl or transcript.jsonl in %s", logs)
}

// step is one line of agy's transcript log.
type step struct {
	Source    string     `json:"source"` // USER_EXPLICIT | MODEL | SYSTEM
	Type      string     `json:"type"`   // USER_INPUT | PLANNER_RESPONSE | RUN_COMMAND | …
	Status    string     `json:"status"`
	CreatedAt string     `json:"created_at"`
	Content   string     `json:"content"`
	Thinking  string     `json:"thinking"`
	Error     string     `json:"error"`
	ToolCalls []toolCall `json:"tool_calls"`
}

type toolCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

const maxEntryLen = 500

// userText strips agy's <USER_REQUEST> wrapper from a user input step.
func userText(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "<USER_REQUEST>"); i >= 0 {
		s = s[i+len("<USER_REQUEST>"):]
		if j := strings.Index(s, "</USER_REQUEST>"); j >= 0 {
			s = s[:j]
		}
	}
	return strings.TrimSpace(s)
}

// toolName turns a step type (RUN_COMMAND) into agy's tool name
// (run_command), the name hooks and matchers use.
func toolName(stepType string) string { return strings.ToLower(stepType) }

// DecodeJSONL decodes agy transcript steps into normalised entries. User
// inputs and model responses (text, thinking, tool calls) are kept; the
// steps that record a tool's outcome become tool results. Checkpoints,
// history summaries and system messages are bookkeeping and are skipped.
// compact drops thinking and tool results.
func DecodeJSONL(r io.Reader, compact bool) ([]harness.TranscriptEntry, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	out := []harness.TranscriptEntry{}
	for scanner.Scan() {
		var s step
		if json.Unmarshal(scanner.Bytes(), &s) != nil || s.Type == "" {
			continue
		}
		ts := s.CreatedAt
		switch {
		case s.Type == "USER_INPUT":
			if t := userText(s.Content); t != "" {
				out = append(out, harness.TranscriptEntry{TS: ts, Role: harness.RoleUser, Kind: harness.KindText, Text: t})
			}
		case s.Type == "PLANNER_RESPONSE":
			if s.Thinking != "" && !compact {
				out = append(out, harness.TranscriptEntry{TS: ts, Role: harness.RoleAssistant, Kind: harness.KindThinking, Text: s.Thinking})
			}
			if t := strings.TrimSpace(s.Content); t != "" {
				out = append(out, harness.TranscriptEntry{TS: ts, Role: harness.RoleAssistant, Kind: harness.KindText, Text: t})
			}
			for _, c := range s.ToolCalls {
				out = append(out, harness.TranscriptEntry{TS: ts, Role: harness.RoleAssistant, Kind: harness.KindToolCall,
					Tool: c.Name, Text: truncate(string(c.Args), maxEntryLen)})
			}
		case s.Source == "SYSTEM" && s.Type != "ERROR_MESSAGE":
			// CHECKPOINT, CONVERSATION_HISTORY, SYSTEM_MESSAGE: bookkeeping.
		case s.Source == "MODEL" && s.Type == "GENERIC":
			// Artifact/media bookkeeping steps.
		default:
			if compact {
				continue
			}
			text := s.Content
			if s.Error != "" && strings.TrimSpace(text) == "" {
				text = s.Error
			}
			out = append(out, harness.TranscriptEntry{TS: ts, Role: harness.RoleTool, Kind: harness.KindToolResult,
				Tool: toolName(s.Type), Text: truncate(strings.TrimSpace(text), maxEntryLen),
				IsError: s.Error != "" || s.Type == "ERROR_MESSAGE"})
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read Antigravity transcript: %w", err)
	}
	return out, nil
}

// TranscriptEntries reads the id-keyed transcript; cwd is ignored.
func (a *agy) TranscriptEntries(_ string, sessionID string, compact bool) ([]harness.TranscriptEntry, error) {
	p, err := transcriptPath(sessionID)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, fmt.Errorf("open Antigravity transcript %s: %w", p, err)
	}
	defer f.Close()
	return DecodeJSONL(f, compact)
}

// RenderTranscript renders the id-keyed transcript in the section shape
// the other adapters write; cwd is ignored.
func (a *agy) RenderTranscript(cwd, sessionID string, compact bool, w io.Writer) error {
	entries, err := a.TranscriptEntries(cwd, sessionID, compact)
	if err != nil {
		return err
	}
	return RenderEntries(entries, w)
}

// RenderEntries writes entries as labeled sections separated by a blank
// line.
func RenderEntries(entries []harness.TranscriptEntry, w io.Writer) error {
	for i, e := range entries {
		var label string
		switch e.Kind {
		case harness.KindThinking:
			label = "─── Thinking ───"
		case harness.KindToolCall:
			label = fmt.Sprintf("─── Tool: %s ───", e.Tool)
		case harness.KindToolResult:
			label = "─── Result ───"
			if e.IsError {
				label = "─── Result (error) ───"
			}
		default:
			label = "─── Assistant ───"
			if e.Role == harness.RoleUser {
				label = "─── User ───"
			}
		}
		if i > 0 {
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(w, "%s\n%s\n", label, e.Text); err != nil {
			return err
		}
	}
	return nil
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return harness.CutUTF8(s, max) + "…"
}
