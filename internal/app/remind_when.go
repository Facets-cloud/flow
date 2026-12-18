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
	"regexp"
	"strings"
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

func runReminderCheck(c *flowdb.ReminderCheck, dir string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "set -o pipefail; "+c.Command)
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
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	output := strings.TrimSpace(stdout.String())
	if ctx.Err() != nil {
		err = errors.New("check timed out after 60s")
	}
	if err != nil && stderr.Len() != 0 {
		err = fmt.Errorf("%w: %s", err, reminderOutput(strings.TrimSpace(stderr.String())))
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
	fmt.Printf("    %s\n", r.Instruction)
}

func tickReminderChecks(db *sql.DB) error {
	checks, err := flowdb.DueReminderChecks(db, time.Now())
	if err != nil {
		return err
	}
	var failures []error
	for _, r := range checks {
		if err := tickReminderCheck(db, r); err != nil {
			failures = append(failures, fmt.Errorf("reminder %d: %w", r.ID, err))
		}
	}
	return errors.Join(failures...)
}

func tickReminderCheck(db *sql.DB, r flowdb.Reminder) error {
	c := r.Check
	expiry, err := time.Parse(time.RFC3339, c.ExpiresAt)
	if err != nil {
		return err
	}
	var ring, pause *flowdb.BusMessage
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
				pause = &flowdb.BusMessage{
					ID: newBusID(), CreatedAt: flowdb.NowISO(), Kind: "message",
					FromAssignee: busUser, ToAssignee: busUser,
					Body: fmt.Sprintf("reminder %d on %s paused: %s", r.ID, r.TaskSlug, c.LastError),
				}
				if r.SetBy != busUser {
					pause.ToTaskSlug = r.SetBy
				}
			}
		case re.MatchString(output):
			ring = reminderMessage(r, " · because: "+c.LastOutput)
		default:
			c.Fails, c.LastError = 0, ""
		}
	}
	if !now.Before(expiry) {
		reason := fmt.Sprintf(" · gave up: never matched by %s (last: %s)", expiry.Local().Format("2006-01-02 15:04"), c.LastOutput)
		ring = reminderMessage(r, reason)
	}
	saved, err := flowdb.SaveReminderCheck(db, r, ring, pause)
	if saved && ring != nil {
		fmt.Println(wakeResume(db, ring))
	}
	return err
}
