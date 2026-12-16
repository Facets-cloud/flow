package app

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"flow/internal/flowdb"
	"flow/internal/harness"
)

const sessionStopTimeout = 5 * time.Second

var errUnknownStopIdentity = errors.New("no trustworthy session process identity")
var errStopFromInside = errors.New("the target is the caller or its ancestor")

type stopIdentity struct {
	PID   int
	Start time.Time
}

type sessionStopTarget struct {
	ID    stopIdentity
	Host  *tmuxHost
	Agent string
}

func cmdStop(args []string) int {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
			fmt.Println("usage: flow stop <task>")
			return 0
		}
		fmt.Fprintln(os.Stderr, "usage: flow stop <task>")
		return 2
	}
	db, err := openBusDB()
	if err != nil {
		return stopError(err)
	}
	defer db.Close()
	task, rc := findTask(db, args[0])
	if rc != 0 {
		return rc
	}
	if isAutoStopTarget(task) {
		return stopError(fmt.Errorf("%s is an auto run: use its own lifecycle", task.Slug))
	}
	if !task.SessionID.Valid || task.SessionID.String == "" {
		fmt.Printf("%s has no bound session\n", task.Slug)
		return 0
	}
	if stopInsideSession(task) {
		return stopError(stopFromInsideError(task))
	}
	target, err := prepareSessionStop(task)
	if err == nil {
		err = stopPinnedSession(db, task, target, false)
	}
	if err != nil {
		return stopError(err)
	}
	return 0
}

func stopError(err error) int {
	fmt.Fprintf(os.Stderr, "error: %v\n", err)
	return 1
}

func isAutoStopTarget(task *flowdb.Task) bool {
	return os.Getenv(autoRunEnvVar) == task.Slug || task.AutoRunStatus.String == "running"
}

func stopInsideSession(task *flowdb.Task) bool {
	h, err := harnessForTask(task)
	return strings.EqualFold(task.SessionID.String, currentSessionID()) ||
		(err == nil && strings.EqualFold(task.SessionID.String, os.Getenv(h.SessionIDEnvVar())))
}

func stopFromInsideError(task *flowdb.Task) error {
	return fmt.Errorf("run flow stop %s from outside the target session", task.Slug)
}

func prepareSessionStop(task *flowdb.Task) (sessionStopTarget, error) {
	h, err := harnessForTask(task)
	if err != nil {
		return sessionStopTarget{}, err
	}
	target := sessionStopTarget{}
	switch {
	case task.SessionHost.Valid:
		target.Host = getTmuxHost(task)
		host := target.Host
		if host == nil || !usesTmuxHost(h) || host.Socket == "" || !tmuxPaneID.MatchString(host.Pane) ||
			!tmuxSessionID.MatchString(host.Session) || host.PID <= 1 || host.ServerPID <= 1 {
			return target, fmt.Errorf("%s: invalid tmux host identity", task.Slug)
		}
		target.ID.PID = host.PID
	default:
		agent, err := registeredStopAgent(h, task.SessionID.String)
		if err != nil {
			return target, err
		}
		if agent == nil || agent.PID <= 0 {
			target.ID, err = interactiveStopIdentity(task, h)
			return target, err
		}
		target.Agent, target.ID.PID = agent.ShortID, agent.PID
	}
	target.ID.Start, err = stopProcessStart(target.ID.PID)
	if err != nil {
		return target, fmt.Errorf("read PID %d: %w", target.ID.PID, err)
	}
	if target.Host != nil && !target.ID.Start.IsZero() && !target.Host.alive() {
		return target, fmt.Errorf("%s: recorded tmux pane and PID do not match", task.Slug)
	}
	return target, nil
}

var (
	tmuxPaneID    = regexp.MustCompile(`^%[0-9]+$`)
	tmuxSessionID = regexp.MustCompile(`^\$[0-9]+$`)
)

func registeredStopAgent(h harness.Harness, sid string) (*harness.BackgroundAgent, error) {
	bg, ok := h.(harness.BackgroundLauncher)
	if !ok {
		return nil, nil
	}
	if _, ok := h.(harness.BackgroundStopper); !ok {
		return nil, nil
	}
	agents, err := bg.BackgroundAgents()
	if err != nil {
		return nil, err
	}
	var target *harness.BackgroundAgent
	for i := range agents {
		if strings.EqualFold(agents[i].SessionID, sid) && agents[i].PID > 0 {
			if target != nil || agents[i].PID <= 1 || agents[i].ShortID == "" || strings.HasPrefix(agents[i].ShortID, "-") {
				return nil, errors.New("ambiguous background agent identity")
			}
			target = &agents[i]
		}
	}
	if target != nil {
		for i := range agents {
			if &agents[i] != target && strings.HasPrefix(strings.ToLower(agents[i].ShortID), strings.ToLower(target.ShortID)) {
				return nil, errors.New("ambiguous background agent short ID")
			}
		}
	}
	return target, nil
}

func interactiveStopIdentity(task *flowdb.Task, h harness.Harness) (stopIdentity, error) {
	r := replayHarnessEvents(readHarnessEvents(task.SessionID.String))
	if r.pid <= 1 || r.pidAt.IsZero() {
		return stopIdentity{}, fmt.Errorf("%s: %w", task.Slug, errUnknownStopIdentity)
	}
	if task.AutoRunStarted.Valid && !r.pidAt.Before(parseTS(task.AutoRunStarted.String)) &&
		(!task.AutoRunFinished.Valid || !r.pidAt.After(parseTS(task.AutoRunFinished.String))) {
		return stopIdentity{}, fmt.Errorf("%s: recorded process belongs to an auto run", task.Slug)
	}
	start, err := stopProcessStart(r.pid)
	id := stopIdentity{r.pid, start}
	if err != nil || start.IsZero() {
		return id, err
	}
	p, err := stopProcessArgs(r.pid)
	if err != nil {
		return id, err
	}
	current, err := stopProcessStart(r.pid)
	if err != nil {
		return id, err
	}
	if current.IsZero() {
		return stopIdentity{PID: r.pid}, nil
	}
	// ps rounds down to seconds. Darwin supplies the wall-clock start
	// directly, while Linux supplies an opaque kernel tick identity.
	latest := p.start.Add(time.Second)
	if runtime.GOOS == "darwin" {
		latest = start
	}
	if !current.Equal(start) || p.start.IsZero() || latest.After(r.pidAt) || !matchesStopHarness(p.args, h.Binary()) {
		return id, fmt.Errorf("%s (PID %d): %w", task.Slug, r.pid, errUnknownStopIdentity)
	}
	return id, nil
}

func stopPinnedSession(db *sql.DB, task *flowdb.Task, target sessionStopTarget, deferSelf bool) error {
	current, err := ResolveTask(db, task.Slug, false)
	if err != nil {
		return err
	}
	if current.SessionID != task.SessionID || current.SessionHost != task.SessionHost || current.Harness != task.Harness ||
		current.SessionLastResumed != task.SessionLastResumed || current.StatusChangedAt != task.StatusChangedAt || isAutoStopTarget(current) {
		return fmt.Errorf("%s changed before its session could be stopped", task.Slug)
	}
	inside := stopInsideSession(task)
	if !target.ID.Start.IsZero() {
		err := ensureOutsideStopProcess(target.ID.PID)
		if err != nil && !errors.Is(err, errStopFromInside) {
			return err
		}
		inside = inside || errors.Is(err, errStopFromInside)
	}
	if inside {
		if deferSelf {
			return queueSessionStop(task, target)
		}
		return stopFromInsideError(task)
	}
	h, err := harnessForTask(task)
	if err != nil {
		return err
	}
	terminate := signalStopProcess
	switch {
	case target.Host != nil:
		host := target.Host
		terminate = func(id stopIdentity) error {
			// Evaluate identity and kill in the same tmux command queue.
			expected := fmt.Sprintf("%s %s %d 0 %d", host.Session, host.Pane, host.PID, host.ServerPID)
			out, err := runHostTmux(host.Socket, "if-shell", "-F", "-t", host.Pane,
				"#{==:"+hostFormat+","+expected+"}", "kill-pane -t "+host.Pane, "display-message -p pane-identity-changed")
			if err != nil {
				return err
			}
			if strings.TrimSpace(out) != "" {
				return errors.New("recorded tmux pane changed before stop")
			}
			// A just-started harness can survive the pane's SIGHUP.
			// Give it a chance to exit, then signal only the pinned PID.
			time.Sleep(150 * time.Millisecond)
			start, err := stopProcessStart(id.PID)
			if err != nil || !start.Equal(id.Start) {
				return err
			}
			return signalStopProcess(id)
		}
	case target.Agent != "":
		terminate = func(id stopIdentity) error {
			agent, err := registeredStopAgent(h, task.SessionID.String)
			if err != nil {
				return err
			}
			if agent == nil || agent.PID != id.PID || agent.ShortID != target.Agent {
				return errors.New("background agent changed before stop")
			}
			start, err := stopProcessStart(id.PID)
			if err != nil {
				return err
			}
			if !start.Equal(id.Start) {
				return errors.New("background agent PID was reused")
			}
			return h.(harness.BackgroundStopper).StopBackground(agent.ShortID)
		}
	}
	if !target.ID.Start.IsZero() {
		if err := verifySessionStop(target.ID, terminate); err != nil {
			return err
		}
	}
	if target.Host != nil || target.Agent != "" {
		// A pane launcher or registry PID can exit before the actual
		// harness (e.g. Codex's Node wrapper). Wait for the session too.
		if err := waitForStop(func() (bool, error) {
			if target.Host != nil && target.Host.alive() {
				return false, nil
			}
			live, err := h.LiveSessionIDs()
			return live[strings.ToLower(task.SessionID.String)] == 0, err
		}); err != nil {
			return fmt.Errorf("verify %s session is gone: %w", task.Slug, err)
		}
	}
	fmt.Printf("Stopped %s session (PID %d is down)\n", task.Slug, target.ID.PID)
	return nil
}

func verifySessionStop(id stopIdentity, terminate func(stopIdentity) error) error {
	check := func() (bool, error) {
		start, err := stopProcessStart(id.PID)
		return !start.Equal(id.Start), err
	}
	if gone, err := check(); gone || err != nil {
		return err
	}
	if err := terminate(id); err != nil {
		if gone, checkErr := check(); gone && checkErr == nil {
			return nil
		}
		return fmt.Errorf("stop PID %d: %w", id.PID, err)
	}
	if err := waitForStop(check); err != nil {
		return fmt.Errorf("verify PID %d exited: %w", id.PID, err)
	}
	return nil
}

func waitForStop(check func() (bool, error)) error {
	deadline := time.Now().Add(sessionStopTimeout)
	for {
		if gone, err := check(); gone || err != nil {
			return err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return errors.New("timed out waiting for session exit")
		}
		time.Sleep(min(remaining, 50*time.Millisecond))
	}
}

func stopProcessArgs(pid int) (procInfo, error) {
	cmd := exec.Command("ps", "-ww", "-p", strconv.Itoa(pid), "-o", "lstart=,args=")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		// An empty ps result also covers the ordinary exit race. The
		// caller rechecks the native process identity before using it.
		var status *exec.ExitError
		if errors.As(err, &status) && status.ExitCode() == 1 && len(out) == 0 {
			return procInfo{}, nil
		}
		return procInfo{}, fmt.Errorf("read command for PID %d: %w", pid, err)
	}
	fields := strings.Fields(string(out))
	if len(fields) < 6 {
		return procInfo{}, nil
	}
	start, _ := parsePSStart(strings.Join(fields[:5], " "))
	return procInfo{start: start, args: fields[5:]}, nil
}

func matchesStopHarness(args []string, binary string) bool {
	if !isHarnessCommand(args) {
		return false
	}
	path := args[0]
	switch filepath.Base(path) {
	case "node", "bun", "deno":
		path = args[1]
	}
	name := filepath.Base(path)
	switch binary {
	case "claude":
		if strings.Contains(path, "/claude/versions/") {
			name = "claude"
		}
	case "prx", "praxis":
		if name == "praxis" || name == "prx" {
			name = binary
		}
	case "agy", "antigravity":
		if name == "agy" || name == "antigravity" {
			name = binary
		}
	}
	// Keep known npm/platform binary names, but reject a different harness.
	if name != binary && !strings.HasPrefix(name, binary+"-") && !strings.HasPrefix(name, binary+".") {
		return false
	}
	for _, arg := range args[1:] {
		switch arg {
		case "-p", "--print", "--headless", "exec", "app-server":
			return false
		}
	}
	return true
}

func ensureOutsideStopProcess(target int) error {
	for pid := os.Getpid(); pid > 1; {
		if pid == target {
			return errStopFromInside
		}
		out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "ppid=").Output()
		if err != nil {
			return fmt.Errorf("could not verify caller ancestry at PID %d: %w", pid, err)
		}
		parent, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil || parent == pid || parent < 0 {
			return fmt.Errorf("could not verify caller ancestry at PID %d", pid)
		}
		pid = parent
	}
	return nil
}
