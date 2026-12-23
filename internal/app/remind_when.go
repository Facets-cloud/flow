package app

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"flow/internal/flowdb"
)

func prepareReminderCheck(now time.Time, command, pattern, every, expires string) (*flowdb.ReminderCheck, *regexp.Regexp, error) {
	if strings.TrimSpace(command) == "" {
		return nil, nil, errors.New("when requires a shell command")
	}
	if pattern == "" {
		return nil, nil, errors.New("when requires --matches <regex>")
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, nil, err
	}
	interval, err := time.ParseDuration(every)
	if err != nil || interval < time.Minute {
		return nil, nil, errors.New("--every must be a duration of at least 1m")
	}
	if interval > 7*24*time.Hour {
		return nil, nil, errors.New("--every must be no more than 7d (168h)")
	}
	expiry, err := time.ParseInLocation("2006-01-02 15:04", expires, now.Location())
	if err != nil {
		expiry, err = parseReminderTime(now, expires, true)
	}
	if err != nil || !expiry.After(now) || expiry.Sub(now) > 7*24*time.Hour {
		return nil, nil, errors.New("--expires must be a future time or duration no more than 7d away")
	}
	return &flowdb.ReminderCheck{
		Command: command, Pattern: pattern, Every: 1 + int64((interval-1)/time.Second),
		ExpiresAt: reminderTimestamp(expiry),
		Path:      os.Getenv("PATH"), Home: os.Getenv("HOME"),
		User: os.Getenv("USER"), Lang: os.Getenv("LANG"),
	}, re, nil
}

const reminderCheckOutputLimit = 64 * 1024

type reminderCheckOutput struct {
	buffer    bytes.Buffer
	truncated bool
}

func (b *reminderCheckOutput) Write(p []byte) (int, error) {
	remaining := reminderCheckOutputLimit - b.buffer.Len()
	if len(p) > remaining {
		b.truncated = true
	}
	b.buffer.Write(p[:min(len(p), remaining)])
	return len(p), nil
}

func runReminderCheck(c *flowdb.ReminderCheck, dir string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	shell, err := exec.LookPath("/bin/bash")
	if err != nil {
		shell, err = exec.LookPath("bash")
		if err != nil {
			shell = "/bin/sh"
		}
	}
	cmd := exec.CommandContext(ctx, shell, "-c", "set -o pipefail || exit 2; "+c.Command)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + c.Path,
		"HOME=" + c.Home,
		"USER=" + c.User,
		"LANG=" + c.Lang,
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err == syscall.ESRCH {
			return os.ErrProcessDone
		} else {
			return err
		}
	}
	cmd.WaitDelay = time.Second
	var stdout, stderr reminderCheckOutput
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	output := strings.TrimSpace(stdout.buffer.String())
	if ctx.Err() != nil {
		err = errors.New("check timed out after 60s")
	} else if err == nil && stdout.truncated {
		// A partial result could turn an end-anchored regex into a false match.
		err = fmt.Errorf("check stdout exceeded %d bytes", reminderCheckOutputLimit)
	}
	if err != nil && stderr.buffer.Len() != 0 {
		err = fmt.Errorf("%w: %s", err, reminderOutput(strings.TrimSpace(stderr.buffer.String())))
	}
	return output, err
}

func reminderTimestamp(t time.Time) string {
	return t.Add(time.Second - time.Nanosecond).UTC().Format(time.RFC3339)
}

func scheduleReminderCheck(c *flowdb.ReminderCheck, now time.Time) string {
	now = now.Add(time.Second - time.Nanosecond).Truncate(time.Second)
	expires, _ := time.Parse(time.RFC3339, c.ExpiresAt)
	// Compare seconds before adding so even a very large --every is safe.
	if c.Every >= expires.Unix()-now.Unix() {
		return c.ExpiresAt
	}
	return now.Add(time.Duration(c.Every) * time.Second).UTC().Format(time.RFC3339)
}

func reminderOutput(output string) string {
	runes := []rune(output)
	if len(runes) > 300 {
		return string(runes[len(runes)-300:])
	}
	return output
}

func reminderCheckInterval(c *flowdb.ReminderCheck) string {
	if c.Every > math.MaxInt64/int64(time.Second) {
		return fmt.Sprintf("%ds", c.Every)
	}
	return reminderDuration(time.Duration(c.Every) * time.Second)
}

func displayReminderWhen(r flowdb.Reminder, now time.Time) {
	c := r.Check
	if c.Paused {
		fmt.Printf("  %d  %s  ⏸ paused: %s\n", r.ID, r.TaskSlug, c.LastError)
	} else {
		checked, _ := time.Parse(time.RFC3339, c.LastChecked)
		expiry, _ := time.Parse(time.RFC3339, c.ExpiresAt)
		fmt.Printf("  %d  %s  checking every %s · last: %s (%s ago) · until %s\n",
			r.ID, r.TaskSlug, reminderCheckInterval(c),
			strings.ReplaceAll(c.LastOutput, "\n", " "), reminderDuration(now.Sub(checked).Truncate(time.Second)),
			expiry.Local().Format("2006-01-02 15:04"))
	}
	fmt.Printf("    check: %q\n    %s\n", c.Command, r.Instruction)
}

// The scheduler only waits for timed reminders. Both launchd and systemd
// skip a scheduled invocation while the preceding one is still running.
func cmdReminderTick(args []string) int {
	if len(args) == 1 && args[0] == "checks" {
		return reminderError(tickReminderChecks())
	}
	if len(args) != 0 {
		return reminderFlagExit(errors.New("unexpected reminder tick arguments"))
	}
	if err := tickTimedReminders(); err != nil {
		return reminderError(err)
	}
	return reminderError(startReminderChecks())
}

func startReminderChecks() error {
	db, err := openBusDB()
	if err != nil {
		return err
	}
	due, err := flowdb.HasDueReminderChecks(db, time.Now())
	db.Close()
	if err != nil || !due {
		return err
	}
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, "__remind-tick", "checks")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func tickReminderChecks() error {
	root, err := flowRoot()
	if err != nil {
		return err
	}
	unlock, err := lockFileWithMode(filepath.Join(root, "reminder-check.lock"), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unlock()

	path, err := flowDBPath()
	if err != nil {
		return err
	}
	db, err := flowdb.OpenDBImmediate(path)
	if err != nil {
		return err
	}
	defer db.Close()
	checks, err := flowdb.DueReminderChecks(db, time.Now())
	if err != nil {
		return err
	}

	var workers sync.WaitGroup
	var delivery sync.Mutex
	jobs := make(chan int)
	failures := make([]error, len(checks))
	for range min(4, len(checks)) {
		workers.Go(func() {
			for i := range jobs {
				r := checks[i]
				if err := tickReminderCheck(db, r, &delivery); err != nil {
					failures[i] = fmt.Errorf("reminder %d: %w", r.ID, err)
				}
			}
		})
	}
	for i := range checks {
		jobs <- i
	}
	close(jobs)
	workers.Wait()
	return errors.Join(failures...)
}

func tickReminderCheck(db *sql.DB, r flowdb.Reminder, delivery *sync.Mutex) error {
	c := r.Check
	expiry, err := time.Parse(time.RFC3339, c.ExpiresAt)
	if err != nil {
		return err
	}
	var ring, notice *flowdb.BusMessage
	wasPaused := c.Paused
	now := time.Now()
	if now.Before(expiry) {
		task, err := flowdb.GetTask(db, r.TaskSlug)
		if isNoBindingErr(err) {
			return nil // removed along with its task
		}
		if err != nil {
			return err
		}
		if task.ArchivedAt.Valid {
			return nil
		}
		re, err := regexp.Compile(c.Pattern)
		if err != nil {
			return err
		}
		output, checkErr := runReminderCheck(c, task.WorkDir)
		now = time.Now()
		c.LastChecked = now.UTC().Format(time.RFC3339)
		c.LastOutput = reminderOutput(output)
		r.RingAt = scheduleReminderCheck(c, now)
		switch {
		case !now.Before(expiry):
			// Expiry takes precedence if the check finishes after the deadline.
		case checkErr != nil:
			c.Fails++
			c.LastError = checkErr.Error()
			if c.Fails == 3 {
				c.Paused = true
				notice = reminderSetterNotice(r, " paused: "+c.LastError)
			}
		case re.MatchString(output):
			ring = reminderMessage(r, " · because: "+c.LastOutput)
		default:
			c.Fails, c.LastError = 0, ""
		}
	}
	expired := !now.Before(expiry)
	if expired {
		reason := fmt.Sprintf(" · gave up: never matched by %s (last: %s)", expiry.Local().Format("2006-01-02 15:04"), c.LastOutput)
		if wasPaused {
			notice = reminderSetterNotice(r, reason)
		} else {
			ring = reminderMessage(r, reason)
		}
	}
	// The wake path keeps process-local state. Serialize delivery, not checks.
	delivery.Lock()
	defer delivery.Unlock()
	saved, err := flowdb.SaveReminderCheck(db, r, ring, notice, expired || ring != nil)
	if saved && ring != nil {
		return errors.Join(err, deliverReminder(db, ring))
	}
	return err
}

func reminderSetterNotice(r flowdb.Reminder, suffix string) *flowdb.BusMessage {
	notice := &flowdb.BusMessage{
		ID: newBusID(), CreatedAt: flowdb.NowISO(), Kind: "message",
		FromAssignee: busUser, ToAssignee: busUser,
		Body: fmt.Sprintf("reminder %d on %s%s", r.ID, r.TaskSlug, suffix),
	}
	if r.SetBy != busUser {
		notice.ToTaskSlug = r.SetBy
	}
	return notice
}
