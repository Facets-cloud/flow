package app

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"flow/internal/flowdb"
)

const deferredStopCommand = "__stop-after-done"

type queuedSessionStop struct {
	Slug, SessionID, ClosedAt, ResumedAt string
	ID                                   stopIdentity
}

// Keep the write end open until the CLI exits. The detached worker can
// only read the complete request once the initiating command returns.
var deferredStopExitPipes []*os.File

var queueSessionStop = func(task *flowdb.Task, target sessionStopTarget) error {
	root, err := flowRoot()
	if err != nil {
		return err
	}
	path := filepath.Join(root, "tasks", task.Slug, "session-stop.log")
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

	cmd := exec.Command(self, deferredStopCommand)
	cmd.Env = autoChildEnv()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = r, log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		_ = w.Close()
		return err
	}
	_ = cmd.Process.Release()
	request := queuedSessionStop{task.Slug, task.SessionID.String, task.StatusChangedAt.String, task.SessionLastResumed.String, target.ID}
	if err := json.NewEncoder(w).Encode(request); err != nil {
		_ = w.Close()
		return err
	}
	deferredStopExitPipes = append(deferredStopExitPipes, w)
	fmt.Printf("Queued %s session stop after this command exits. Result: %s\n", task.Slug, path)
	return nil
}

func cmdDeferredStop() int {
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		return stopError(err)
	}
	var request queuedSessionStop
	if err := json.Unmarshal(data, &request); err != nil {
		return stopError(err)
	}
	db, err := openBusDB()
	if err != nil {
		return stopError(err)
	}
	defer db.Close()
	task, err := ResolveTask(db, request.Slug, false)
	if err != nil {
		return stopError(err)
	}
	if task.Status != "done" || task.SessionID.String != request.SessionID || task.StatusChangedAt.String != request.ClosedAt ||
		task.SessionLastResumed.String != request.ResumedAt || isAutoStopTarget(task) {
		return stopError(fmt.Errorf("%s changed since close-out", request.Slug))
	}
	target, err := prepareSessionStop(task)
	if err == nil && (target.ID.PID != request.ID.PID || (!target.ID.Start.IsZero() && !target.ID.Start.Equal(request.ID.Start))) {
		err = fmt.Errorf("%s session process changed since close-out", request.Slug)
	}
	if err == nil {
		err = stopPinnedSession(db, task, target, false)
	}
	if err != nil {
		return stopError(err)
	}
	return 0
}
