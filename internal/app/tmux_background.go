package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"flow/internal/flowdb"
	"flow/internal/harness"
	"flow/internal/harness/codex"
	"flow/internal/spawner"
	"flow/internal/tmux"
)

type tmuxHost struct {
	Kind, Thread, Socket, Session, Pane string
	PID, ServerPID                      int
}

var shellEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var checkCodexBgTrust = codex.CheckBackgroundTrust

const hostFormat = "#{session_id} #{pane_id} #{pane_pid} #{pane_dead} #{pid}"

func usesTmuxHost(h harness.Harness) bool {
	return h.Name() == harness.NameCodex || h.Name() == harness.NameAntigravity
}

func getTmuxHost(task *flowdb.Task) *tmuxHost {
	var host tmuxHost
	if !task.SessionHost.Valid || json.Unmarshal([]byte(task.SessionHost.String), &host) != nil ||
		host.Kind != "tmux" || host.Thread != task.SessionID.String {
		return nil
	}
	return &host
}

var runHostTmux = func(socket string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "tmux", append([]string{"-L", socket, "-f", "/dev/null"}, args...)...)
	// The server must not retain the calling harness's binding or config.
	for _, key := range []string{"HOME", "PATH", "TMPDIR", "TMUX_TMPDIR", "LANG", "LC_ALL"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", exec.ErrNotFound
		}
		return "", fmt.Errorf("tmux %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// tmux can lose its pane before the harness has exited. Give a previously
// hosted session a short grace period, but never start while its ID is live.
func checkTmuxResume(task *flowdb.Task, h harness.Harness) error {
	sid := strings.ToLower(task.SessionID.String)
	wasHosted := getTmuxHost(task) != nil
	deadline := time.Now().Add(10 * time.Second)
	for {
		live, err := h.LiveSessionIDs()
		if err != nil {
			return fmt.Errorf("verify %s session is down: %w", h.Name(), err)
		}
		if live[sid] == 0 {
			return nil
		}
		if !wasHosted || !time.Now().Before(deadline) {
			return fmt.Errorf("task %q already has a live %s session; close its tab before hosting it", task.Slug, h.Name())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func tmuxSocket() string {
	if socket := os.Getenv("FLOW_TMUX_SOCKET"); socket != "" {
		return socket
	}
	return "flow"
}

func (h *tmuxHost) alive() bool {
	out, err := runHostTmux(h.Socket, "display-message", "-p", "-t", h.Pane, hostFormat)
	return err == nil && strings.TrimSpace(out) == fmt.Sprintf("%s %s %d 0 %d", h.Session, h.Pane, h.PID, h.ServerPID)
}

func (h *tmuxHost) attachCommand() string {
	return "env -u TMUX tmux -L " + spawner.ShellQuote(h.Socket) + " attach-session -t " + spawner.ShellQuote(h.Session)
}

func attachTmuxHost(dbProject *flowdb.Project, task *flowdb.Task, host *tmuxHost) error {
	group := ""
	if dbProject != nil {
		group = dbProject.TerminalGroup.String
	}
	command := host.attachCommand()
	err := spawner.SpawnTabIn(group, buildTabTitle(dbProject, task), task.WorkDir, command, nil)
	if errors.Is(err, spawner.ErrNoTerminal) {
		printNoTerminalHandoff(task.Slug, task.WorkDir, command, nil)
		return nil
	}
	return err
}

func startTmuxHost(task *flowdb.Task, cwd, command string) (*tmuxHost, error) {
	// A private, self-deleting script carries the caller's config and
	// credentials without exposing them in tmux arguments or its server env.
	var script strings.Builder
	script.WriteString("rm -f -- \"$0\"\n")
	for _, kv := range autoChildEnv() {
		key, value, _ := strings.Cut(kv, "=")
		if !shellEnvName.MatchString(key) {
			continue
		}
		switch key {
		case "FLOW_TERM", "PWD", "OLDPWD", "TERM", "TMUX", "TMUX_PANE":
			continue
		}
		// export takes the entire assignment as one argument.
		fmt.Fprintf(&script, "export %s 2>/dev/null || :\n", spawner.ShellQuote(key+"="+value))
	}
	if exe, err := os.Executable(); err == nil {
		fmt.Fprintf(&script, "export PATH=%s:\"$PATH\"\n", spawner.ShellQuote(filepath.Dir(exe)))
	}
	script.WriteString("exec " + command + "\n")
	path, err := tmux.WriteScript(script.String())
	if err != nil {
		return nil, err
	}

	socket := tmuxSocket()
	out, err := runHostTmux(socket, "new-session", "-d", "-P", "-F", hostFormat,
		"-c", cwd, "-s", task.Slug, "/bin/sh", "-c", "exec /bin/sh "+spawner.ShellQuote(path))
	if err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	fields := strings.Fields(out)
	if len(fields) == 5 && strings.HasPrefix(fields[0], "$") && strings.HasPrefix(fields[1], "%") && fields[3] == "0" {
		panePID, _ := strconv.Atoi(fields[2])
		serverPID, _ := strconv.Atoi(fields[4])
		if panePID > 0 && serverPID > 0 {
			return &tmuxHost{"tmux", task.SessionID.String, socket, fields[0], fields[1], panePID, serverPID}, nil
		}
	}
	_ = os.Remove(path)
	return nil, fmt.Errorf("tmux did not report a live pane for %s", task.Slug)
}
