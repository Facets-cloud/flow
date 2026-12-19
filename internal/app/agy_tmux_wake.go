package app

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"flow/internal/flowdb"
	"flow/internal/harness"
)

// agyTmuxWaker is available only when Flow recorded an Antigravity pane.
type agyTmuxWaker struct {
	slug string
	host tmuxHost
}

var _ harness.Waker = agyTmuxWaker{}

const agyPaneFormat = hostFormat + " #{cursor_x} #{cursor_y} #{pane_height} #{pane_width} #{pane_in_mode} #{alternate_on} #{session_attached}"

func (w agyTmuxWaker) WakeLive(req harness.WakeRequest) bool {
	return req.SessionID == w.host.Thread && w.host.alive()
}

func (w agyTmuxWaker) ready(db *sql.DB) bool {
	task, err := flowdb.GetTask(db, w.slug)
	if err != nil || task.Status != "in-progress" || task.ArchivedAt.Valid || task.AutoRunStatus.String == "running" {
		return false
	}
	host := getTmuxHost(task)
	if host == nil || *host != w.host {
		return false
	}
	state, err := flowdb.GetSessionState(db, w.slug)
	return err == nil && state.State == flowdb.SessionIdle &&
		!replayHarnessEvents(readHarnessEvents(w.host.Thread)).inTurn
}

type agyPaneView struct {
	x, y, height, width int
	input               string
	empty               bool
}

// view recognizes the input box and footer of the Antigravity TUI.
// Other screens (including trust, permission prompts, and copy mode)
// fail closed. Detached panes cannot receive concurrent client typing.
func (w agyTmuxWaker) view() (agyPaneView, error) {
	var v agyPaneView
	raw, err := runHostTmux(w.host.Socket, "display-message", "-p", "-t", w.host.Pane, agyPaneFormat)
	if err != nil {
		return v, err
	}
	f := strings.Fields(raw)
	identity := fmt.Sprintf("%s %s %d 0 %d", w.host.Session, w.host.Pane, w.host.PID, w.host.ServerPID)
	switch {
	case len(f) != 12 || strings.Join(f[:5], " ") != identity:
		return v, errors.New("Antigravity pane identity no longer matches")
	case f[11] != "0":
		return v, errors.New("Antigravity tmux session has an attached client")
	case f[9] != "0":
		return v, errors.New("Antigravity pane is in tmux mode")
	case f[10] != "0":
		return v, errors.New("Antigravity pane is on the alternate screen")
	}
	v.x, _ = strconv.Atoi(f[5])
	v.y, _ = strconv.Atoi(f[6])
	v.height, _ = strconv.Atoi(f[7])
	v.width, _ = strconv.Atoi(f[8])
	screen, err := runHostTmux(w.host.Socket, "capture-pane", "-p", "-t", w.host.Pane)
	if err != nil {
		return v, err
	}
	lines := strings.Split(strings.TrimRight(screen, "\r\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \r")
	}
	last := len(lines) - 1
	if last < 3 || !agyBorder(lines[last-1]) {
		return v, errors.New("Antigravity input box is not visible")
	}
	footer := strings.TrimSpace(lines[last])
	shortcut := strings.HasPrefix(footer, "? for shortcuts ")
	if shortcut {
		footer = strings.TrimSpace(strings.TrimPrefix(footer, "? for shortcuts"))
	}
	if !strings.HasPrefix(footer, "auto · ") && !strings.HasPrefix(footer, "plan · ") && !strings.HasPrefix(footer, "accept-edits · ") {
		return v, errors.New("Antigravity prompt is not idle")
	}
	first := last - 2
	for first > 0 && !agyBorder(lines[first-1]) {
		first--
	}
	if first == 0 || !strings.HasPrefix(lines[first], ">") {
		return v, errors.New("Antigravity input box is not visible")
	}
	input := strings.TrimPrefix(lines[first], ">")
	input = strings.TrimPrefix(input, " ")
	v.empty = shortcut && last-2 == first && v.y == first && v.x == 2 &&
		(input == "" || input == "Auto mode: edits & safe commands auto-approved (shift+tab to cycle)")
	var content strings.Builder
	content.WriteString(input)
	for _, line := range lines[first+1 : last-1] {
		if line != "" && !strings.HasPrefix(line, "  ") {
			return v, errors.New("unexpected Antigravity input layout")
		}
		content.WriteByte('\n')
		content.WriteString(strings.TrimPrefix(line, "  "))
	}
	v.input = content.String()
	return v, nil
}

func agyBorder(line string) bool {
	return strings.HasPrefix(line, "────") && strings.Trim(line, "─") == ""
}

func (w agyTmuxWaker) inputCommand(v agyPaneView, command string) error {
	// Recheck identity, attachment and cursor in the same tmux command
	// queue as the mutation. The pane may have closed since capture-pane.
	checks := [][2]string{
		{"session_id", w.host.Session}, {"pane_id", w.host.Pane},
		{"pane_pid", strconv.Itoa(w.host.PID)}, {"pid", strconv.Itoa(w.host.ServerPID)},
		{"pane_dead", "0"}, {"pane_in_mode", "0"}, {"alternate_on", "0"}, {"session_attached", "0"},
		{"cursor_x", strconv.Itoa(v.x)}, {"cursor_y", strconv.Itoa(v.y)},
	}
	condition := "1"
	for _, check := range checks {
		condition = fmt.Sprintf("#{&&:%s,#{==:#{%s},%s}}", condition, check[0], check[1])
	}
	out, err := runHostTmux(w.host.Socket, "if-shell", "-F", "-t", w.host.Pane,
		condition, command, "display-message -p declined")
	if err == nil && strings.TrimSpace(out) != "" {
		err = errors.New("Antigravity pane state or cursor changed before input")
	}
	return err
}

func (w agyTmuxWaker) Wake(req harness.WakeRequest) (string, error) {
	if req.SessionID != w.host.Thread {
		return "", harness.ErrWakeUnavailable
	}
	key := sha256.Sum256([]byte(w.host.Socket + "\x00" + w.host.Pane))
	unlock, err := lockFileWithMode(filepath.Join(req.StateDir, fmt.Sprintf("pane-%x.lock", key)), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		return "", fmt.Errorf("lock Antigravity pane: %w", err)
	}
	defer unlock()
	db, err := openBusDB()
	if err != nil {
		return "", err
	}
	defer db.Close()
	if !w.ready(db) {
		return "", errors.New("Antigravity hooks do not report an idle session")
	}
	v, err := w.view()
	if err != nil {
		return "", err
	}
	if !v.empty {
		return "", errors.New("Antigravity prompt is occupied")
	}
	notice := strings.TrimRight(req.Notice, "\n")
	lines := strings.Split(notice, "\n")
	if len(lines)+6 > v.height || strings.IndexFunc(notice, func(r rune) bool {
		return r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r))
	}) >= 0 {
		return "", errors.New("notice cannot be safely verified in the Antigravity pane")
	}
	for _, line := range lines {
		if len(line)+4 > v.width {
			return "", errors.New("notice would wrap in the Antigravity pane")
		}
	}
	f, err := os.CreateTemp("", "flow-agy-wake-*")
	if err != nil {
		return "", err
	}
	path, buffer := f.Name(), filepath.Base(f.Name())
	defer os.Remove(path)
	_, writeErr := f.WriteString(notice)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return "", err
	}
	if _, err := runHostTmux(w.host.Socket, "load-buffer", "-b", buffer, path); err != nil {
		return "", err
	}
	defer runHostTmux(w.host.Socket, "delete-buffer", "-b", buffer)
	if !w.ready(db) {
		return "", errors.New("Antigravity started a turn before paste")
	}
	if err := w.inputCommand(v, "paste-buffer -p -b "+buffer+" -t "+w.host.Pane); err != nil {
		return "", err
	}

	// Antigravity may still be processing a paste when it sees Enter.
	// Submit only the exact rendered draft and retry once if it remains
	// there. Never infer an inbox ack from the tmux transport.
	start := time.Now()
	deadline := start.Add(req.Timeout)
	enters := 0
	var lastEnter time.Time
	for time.Now().Before(deadline) {
		for _, ev := range readHarnessEvents(w.host.Thread) {
			if enters > 0 && ev.Kind == evTurnStart && ev.Origin == "wake" && !parseTS(ev.TS).Before(start) {
				return "woke " + w.slug + " in Antigravity", nil
			}
		}
		if enters < 2 && time.Since(lastEnter) >= 400*time.Millisecond {
			if draft, err := w.view(); err == nil && draft.input == notice && !draft.empty && w.ready(db) {
				if err := w.inputCommand(draft, "send-keys -t "+w.host.Pane+" Enter"); err != nil {
					return "", err
				}
				enters++
				lastEnter = time.Now()
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return "", errors.New("Antigravity did not confirm the wake prompt")
}
