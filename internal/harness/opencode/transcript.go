package opencode

import (
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
)

func runExport(sessionID string) ([]byte, error) {
	return exec.Command("opencode", "session", "export", sessionID).Output()
}

func (o *opencode) RenderTranscript(_ string, sessionID string, compact bool, w io.Writer) error {
	out, err := ExportRunner(sessionID)
	if err != nil {
		return fmt.Errorf("export opencode session %s: %w", sessionID, err)
	}
	return RenderExport(out, compact, w)
}

type exportDoc struct {
	Messages []exportMessage `json:"messages"`
}

type exportMessage struct {
	Info    exportInfo   `json:"info"`
	Parts   []exportPart `json:"parts"`
	Type    string       `json:"type"`
	Text    string       `json:"text"`
	Content []exportPart `json:"content"`
}

type exportInfo struct {
	Role string `json:"role"`
}

type exportPart struct {
	Type  string      `json:"type"`
	Text  string      `json:"text"`
	Tool  string      `json:"tool"`
	State exportState `json:"state"`
}

type exportState struct {
	Status string `json:"status"`
	Title  string `json:"title"`
	Output string `json:"output"`
}

func RenderExport(data []byte, compact bool, w io.Writer) error {
	var doc exportDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("decode opencode export: %w", err)
	}
	if len(doc.Messages) == 0 {
		return fmt.Errorf("opencode export contained no messages")
	}
	first := true
	for _, msg := range doc.Messages {
		role := msg.Info.Role
		if role == "" {
			role = msg.Type
		}
		label := ""
		switch role {
		case "user":
			label = "─── User ───"
		case "assistant":
			label = "─── Assistant ───"
		}
		parts := msg.Parts
		if len(parts) == 0 && msg.Text != "" {
			parts = []exportPart{{Type: "text", Text: msg.Text}}
		}
		if len(parts) == 0 {
			parts = msg.Content
		}
		for _, part := range parts {
			switch part.Type {
			case "text":
				if part.Text == "" || label == "" {
					continue
				}
				if !first {
					fmt.Fprintln(w)
				}
				fmt.Fprintln(w, label)
				fmt.Fprintln(w, part.Text)
				first = false
			case "reasoning":
				if compact || part.Text == "" {
					continue
				}
				if !first {
					fmt.Fprintln(w)
				}
				fmt.Fprintln(w, "─── Reasoning ───")
				fmt.Fprintln(w, truncate(part.Text, 500))
				first = false
			case "tool":
				if !first {
					fmt.Fprintln(w)
				}
				fmt.Fprintf(w, "─── Tool: %s ───\n", part.Tool)
				if part.State.Title != "" {
					fmt.Fprintln(w, part.State.Title)
				}
				if !compact && part.State.Output != "" {
					fmt.Fprintln(w, "─── Result ───")
					fmt.Fprintln(w, truncate(part.State.Output, 500))
				}
				first = false
			}
		}
	}
	if first {
		return fmt.Errorf("opencode export had no renderable content")
	}
	return nil
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
