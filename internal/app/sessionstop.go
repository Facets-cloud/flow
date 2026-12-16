package app

import (
	"errors"
	"flow/internal/flowdb"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type stopIdentity struct {
	pid   int
	start time.Time
}

type stopOptions struct {
	startedBefore time.Time
	verifyOnly    bool
	record        bool
	allowDeferred bool
	expected      stopIdentity
}

const sessionStopTimeout = 5 * time.Second

var errUnknownStopIdentity = errors.New("no trustworthy interactive session identity")
var stopInteractive = stopInteractiveSession
var errStopFromInside = errors.New("the target is the caller or its ancestor")

func cmdStop(args []string) int {
	fs := flagSet("stop")
	closeTask := fs.Bool("close", false, "mark done and run the close-out sweep before stopping")
	retry := fs.Bool("retry", false, "retry the stop recorded after a successful close-out sweep")
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
			fmt.Fprintln(os.Stdout, "usage: flow stop <task> [--close [--retry]]")
			return 0
		}
		fmt.Fprintln(os.Stderr, "usage: flow stop <task> [--close [--retry]]")
		return 2
	}
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: flow stop <task> [--close [--retry]]")
		return 2
	}
	if *retry {
		if !*closeTask {
			fmt.Fprintln(os.Stderr, "error: --retry requires --close")
			return 2
		}
		return resumeCloseStop(args[0], time.Time{})
	}
	if *closeTask {
		return closeTaskAndSession([]string{args[0]}, true)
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
	unlock, err := lockTaskClose(task.Slug)
	if err != nil {
		return stopError(err)
	}
	defer unlock()
	task, err = ResolveTask(db, task.Slug, false)
	if err != nil {
		return stopError(err)
	}
	if !task.SessionID.Valid || task.SessionID.String == "" {
		fmt.Printf("%s has no bound session\n", task.Slug)
		return 0
	}
	if isAutoStopTarget(task) {
		return stopError(fmt.Errorf("%s is managed by an auto-run supervisor", task.Slug))
	}
	if err := stopInteractive(task, stopOptions{}); err != nil {
		return stopError(err)
	}
	return 0
}

func stopError(err error) int {
	fmt.Fprintf(os.Stderr, "error: %v\n", err)
	return 1
}

// Serialize the sweep and signal with other done/stop commands for this
// task. Fail closed if locking fails. The auto supervisor still owns its
// original deferred sweep and never takes this lock.
func lockTaskClose(slug string) (func(), error) {
	root, err := flowRoot()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, "harness", "close-locks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, slug+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

func isAutoStopTarget(task *flowdb.Task) bool {
	// Retain the running classification even if the supervisor has already
	// died. Its headless harness may still be alive.
	return os.Getenv(autoRunEnvVar) == task.Slug ||
		task.AutoRunStatus.String == "running"
}

func stopInteractiveSession(task *flowdb.Task, opts stopOptions) error {
	sid := task.SessionID.String
	h, err := harnessForTask(task)
	if err != nil {
		return err
	}
	inside := strings.EqualFold(sid, currentSessionID()) || strings.EqualFold(sid, os.Getenv(h.SessionIDEnvVar()))
	selfErr := fmt.Errorf("run flow stop %s from outside the target session", task.Slug)
	if inside && !opts.allowDeferred {
		return selfErr
	}
	if opts.expected.pid != 0 {
		start, err := stopProcessStart(opts.expected.pid)
		if err != nil {
			return err
		}
		if !start.Equal(opts.expected.start) {
			fmt.Printf("%s session already exited (PID %d)\n", task.Slug, opts.expected.pid)
			return nil
		}
	}

	// Status uses permissive live-process heuristics. A stop requires a
	// PID recorded by the bound session's hook and a fresh process read.
	r := replayHarnessEvents(readHarnessEvents(sid))
	if r.pid <= 1 || r.pidAt.IsZero() {
		return fmt.Errorf("%s: %w", task.Slug, errUnknownStopIdentity)
	}
	if task.AutoRunStarted.Valid && !r.pidAt.Before(parseTS(task.AutoRunStarted.String)) &&
		(!task.AutoRunFinished.Valid || !r.pidAt.After(parseTS(task.AutoRunFinished.String))) {
		return fmt.Errorf("%s: recorded process belongs to an auto run", task.Slug)
	}
	start, err := stopProcessStart(r.pid)
	if err != nil {
		return fmt.Errorf("read PID %d: %w", r.pid, err)
	}
	gone := func() error {
		fmt.Printf("%s session already exited (PID %d)\n", task.Slug, r.pid)
		return nil
	}
	if start.IsZero() {
		return gone()
	}
	pin := stopIdentity{r.pid, start}
	if opts.expected.pid != 0 && (pin.pid != opts.expected.pid || !pin.start.Equal(opts.expected.start)) {
		return fmt.Errorf("%s recorded a different session process during close-out", task.Slug)
	}

	// Check a fresh command line and its wall-clock start against the
	// hook receipt. ps exposes only whole seconds, so a receipt in the
	// same second cannot exclude PID reuse on its own.
	p, err := stopProcessArgs(r.pid)
	if err != nil {
		return err
	}
	current, err := stopProcessStart(r.pid)
	if err != nil {
		return err
	}
	if !current.Equal(start) {
		return gone()
	}
	earliest, latest := p.start, p.start.Add(time.Second)
	if runtime.GOOS == "darwin" {
		// Darwin exposes the wall-clock start with microsecond precision.
		earliest, latest = start, start
	}
	if earliest.After(r.pidAt) {
		return gone()
	}
	if earliest.IsZero() || latest.After(r.pidAt) || !matchesStopHarness(p.args, h.Binary()) {
		return fmt.Errorf("%s (PID %d): %w", task.Slug, r.pid, errUnknownStopIdentity)
	}
	if opts.verifyOnly {
		return fmt.Errorf("%s still has PID %d after close-out. Run flow stop %s from outside it", task.Slug, r.pid, task.Slug)
	}
	if !opts.startedBefore.IsZero() && latest.After(opts.startedBefore) {
		return fmt.Errorf("%s (PID %d) may have started during close-out", task.Slug, r.pid)
	}
	if err := ensureOutsideStopProcess(r.pid); errors.Is(err, errStopFromInside) {
		inside = true
	} else if err != nil {
		return err
	}
	if inside && !opts.allowDeferred {
		return selfErr
	}
	if opts.record {
		if err := saveCloseStop(task, pin, opts.startedBefore); err != nil {
			return fmt.Errorf("record verified stop target: %w", err)
		}
	}
	if inside {
		return launchDeferredStop(task, pin, opts)
	}
	if err := verifySessionStop(pin, stopProcessStart, signalStopProcess, sessionStopTimeout); err != nil {
		if opts.record {
			return fmt.Errorf("%w. Retry the recorded target with flow stop %s --close --retry", err, task.Slug)
		}
		return err
	}
	fmt.Printf("Stopped %s session (PID %d exited)\n", task.Slug, r.pid)
	return nil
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

// verifySessionStop treats disappearance or PID reuse as proof of exit.
// There is one SIGTERM attempt and no escalation.
func verifySessionStop(id stopIdentity, read func(int) (time.Time, error), term func(stopIdentity) error, timeout time.Duration) error {
	check := func() (bool, error) {
		start, err := read(id.pid)
		if err != nil {
			return false, fmt.Errorf("verify PID %d: %w", id.pid, err)
		}
		return !start.Equal(id.start), nil
	}
	gone, err := check()
	if gone || err != nil {
		return err
	}
	if err := term(id); err != nil {
		if gone, _ := check(); gone {
			return nil
		}
		return fmt.Errorf("stop PID %d: %w", id.pid, err)
	}
	deadline := time.Now().Add(timeout)
	for {
		gone, err := check()
		if gone || err != nil {
			return err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("timed out waiting for PID %d to exit after SIGTERM", id.pid)
		}
		time.Sleep(min(remaining, 50*time.Millisecond))
	}
}
