package app

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const driverFormatMaxMisses = 4 // 1–3 are surfaced; 4 means nagging is suppressed.

func driverFormatStatePath(sessionID string) (string, error) {
	root, err := flowRoot()
	if err != nil {
		return "", err
	}
	key := sha256.Sum256([]byte(sessionID))
	return filepath.Join(root, "hooks", "driver-format", hex.EncodeToString(key[:16])), nil
}

func driverFormatMisses(sessionID string) int {
	if sessionID == "" {
		return 0
	}
	path, err := driverFormatStatePath(sessionID)
	if err != nil {
		return 0
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func writeDriverFormatMisses(sessionID string, misses int) {
	if sessionID == "" {
		return
	}
	path, err := driverFormatStatePath(sessionID)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(misses)+"\n"), 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

// recordDriverFormatStop records a consecutive miss and returns the new
// count. Both required headings must appear in the last assistant reply.
func recordDriverFormatStop(sessionID, reply string) int {
	if strings.Contains(reply, "Needs from you:") && strings.Contains(reply, "Currently running:") {
		writeDriverFormatMisses(sessionID, 0)
		return 0
	}
	n := driverFormatMisses(sessionID)
	if n < driverFormatMaxMisses {
		n++
	}
	writeDriverFormatMisses(sessionID, n)
	return n
}

// lastAssistantTranscriptMessage reads the last assistant entry from a
// Claude-style JSONL transcript. Malformed or oversized lines are ignored.
func lastAssistantTranscriptMessage(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	type transcriptMessage struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	type transcriptEntry struct {
		Type    string            `json:"type"`
		Role    string            `json:"role"`
		Message transcriptMessage `json:"message"`
	}
	var last string
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		var entry transcriptEntry
		if json.Unmarshal(scanner.Bytes(), &entry) != nil {
			continue
		}
		if entry.Type != "assistant" && entry.Role != "assistant" && entry.Message.Role != "assistant" {
			continue
		}
		last = transcriptContentText(entry.Message.Content)
	}
	return last
}

func transcriptContentText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var plain string
	if json.Unmarshal(raw, &plain) == nil {
		return plain
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var b strings.Builder
	for _, block := range blocks {
		if block.Type == "text" {
			b.WriteString(block.Text)
		}
	}
	return b.String()
}
