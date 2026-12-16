package app

import (
	"encoding/json"
	"errors"
	"flow/internal/flowdb"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

const deferredStopCommand = "__verify-session-stop"

type closeStopRecord struct {
	SessionID string
	ClosedAt  string
	ResumedAt string
	Cutoff    time.Time
	PID       int
	Start     time.Time
}

func closeStopPath(slug, suffix string) (string, error) {
	root, err := flowRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "harness", "close-locks", slug+suffix), nil
}

func saveCloseStop(task *flowdb.Task, pin stopIdentity, cutoff time.Time) error {
	path, err := closeStopPath(task.Slug, ".sweep.json")
	if err != nil {
		return err
	}
	record := closeStopRecord{
		SessionID: task.SessionID.String, ClosedAt: task.StatusChangedAt.String,
		ResumedAt: task.SessionLastResumed.String, Cutoff: cutoff, PID: pin.pid, Start: pin.start,
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".sweep-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(record)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Holding the write end in this process makes the worker see EOF only
// when the initiating CLI process exits. os.Pipe marks this FD close-on-exec.
var deferredStopExitPipes []*os.File

var launchDeferredStop = func(task *flowdb.Task, _ stopIdentity, opts stopOptions) error {
	path, err := closeStopPath(task.Slug, ".stop.log")
	if err != nil {
		return err
	}
	log, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	self, err := os.Executable()
	if err != nil {
		return err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()

	cmd := exec.Command(self, deferredStopCommand, task.Slug, opts.startedBefore.Format(time.RFC3339Nano))
	cmd.Env = autoChildEnv()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = r, log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		w.Close()
		return err
	}
	deferredStopExitPipes = append(deferredStopExitPipes, w)
	_ = cmd.Process.Release()
	fmt.Printf("Queued %s session stop after this command exits. Result: %s\n", task.Slug, path)
	return nil
}

func cmdVerifyDeferredStop(args []string) int {
	if len(args) != 2 {
		return 2
	}
	cutoff, err := time.Parse(time.RFC3339Nano, args[1])
	if err != nil {
		return stopError(err)
	}
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		return stopError(err)
	}
	fmt.Printf("%s verifying queued stop for %s\n", time.Now().Format(time.RFC3339), args[0])
	return resumeCloseStop(args[0], cutoff)
}

// resumeCloseStop elects the same pinned process for both a deferred
// worker and an explicit retry. A retry cannot start a sweep or bypass one.
func resumeCloseStop(query string, queuedCutoff time.Time) int {
	db, err := openBusDB()
	if err != nil {
		return stopError(err)
	}
	defer db.Close()
	task, rc := findTask(db, query)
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
	path, err := closeStopPath(task.Slug, ".sweep.json")
	if err != nil {
		return stopError(err)
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return stopError(fmt.Errorf("%s has no swept and verified stop target to retry", task.Slug))
	}
	if err != nil {
		return stopError(err)
	}
	var record closeStopRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return stopError(err)
	}
	if task.Status != "done" || isAutoStopTarget(task) || record.SessionID != task.SessionID.String ||
		record.ClosedAt != task.StatusChangedAt.String || record.ResumedAt != task.SessionLastResumed.String ||
		(!queuedCutoff.IsZero() && !queuedCutoff.Equal(record.Cutoff)) {
		return stopError(fmt.Errorf("%s changed since its close-out sweep", task.Slug))
	}
	if record.PID <= 1 || record.Start.IsZero() || record.Cutoff.IsZero() {
		return stopError(errUnknownStopIdentity)
	}
	opts := stopOptions{startedBefore: record.Cutoff, expected: stopIdentity{record.PID, record.Start}}
	if err := stopInteractive(task, opts); err != nil {
		return stopError(err)
	}
	return 0
}
