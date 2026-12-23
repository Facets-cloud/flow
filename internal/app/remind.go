package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"flow/internal/flowdb"
)

const reminderUsage = `usage: flow remind (at <time> | in <duration>) (--with <instruction> | --with-file <path>) [--task <slug>]
       flow remind when <cmd> --matches <regex> (--with <instruction> | --with-file <path>) [--every <duration>] [--expires <when>] [--task <slug>]
       flow remind list [--task <slug>] [--json]
       flow remind rm <id>`

func cmdRemind(args []string) int {
	var err error
	switch {
	case len(args) > 0 && args[0] == "list":
		fs := flagSet("remind list")
		task := fs.String("task", "", "filter by task slug")
		asJSON := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return reminderFlagExit(err)
		}
		if fs.NArg() != 0 {
			return reminderFlagExit(fmt.Errorf("unexpected arguments %q", fs.Args()))
		}
		err = listReminders(*task, *asJSON)
	case len(args) > 0 && args[0] == "rm":
		if len(args) != 2 {
			return reminderFlagExit(errors.New("rm requires a reminder id"))
		}
		id, parseErr := strconv.ParseInt(args[1], 10, 64)
		if parseErr != nil || id <= 0 {
			return reminderFlagExit(fmt.Errorf("invalid reminder id %q", args[1]))
		}
		db, err := openBusDB()
		if err != nil {
			return reminderError(err)
		}
		defer db.Close()
		if err := flowdb.RemoveReminder(db, id); err != nil {
			return reminderError(err)
		}
		fmt.Printf("removed reminder %d\n", id)
	default:
		if len(args) > 0 && (args[0] == "at" || args[0] == "in" || args[0] == "when") {
			return setReminder(args)
		}
		if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
			fmt.Println(reminderUsage)
			return 0
		}
		return reminderFlagExit(errors.New("expected at, in, when, list or rm"))
	}
	return reminderError(err)
}

func reminderFlagExit(err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	fmt.Fprintf(os.Stderr, "error: %v\n%s\n", err, reminderUsage)
	return 2
}

func reminderError(err error) int {
	if err == nil {
		return 0
	}
	fmt.Fprintf(os.Stderr, "error: %v\n", err)
	return 1
}

func setReminder(args []string) int {
	if len(args) < 2 || strings.HasPrefix(args[1], "--") {
		return reminderFlagExit(fmt.Errorf("%s requires a time or duration", args[0]))
	}
	fs := flagSet("remind " + args[0])
	fs.Usage = func() { fmt.Fprintln(os.Stderr, reminderUsage) }
	with := fs.String("with", "", "instruction")
	file := fs.String("with-file", "", "path to instruction")
	task := fs.String("task", "", "target task slug")
	var every, expires, matches string
	when := args[0] == "when"
	if when {
		fs.StringVar(&matches, "matches", "", "required output regex")
		fs.StringVar(&every, "every", "5m", "interval between checks")
		fs.StringVar(&expires, "expires", "1d", "duration or local time to stop checking")
	}
	if err := fs.Parse(args[2:]); err != nil {
		return reminderFlagExit(err)
	}
	if fs.NArg() != 0 {
		return reminderFlagExit(fmt.Errorf("unexpected arguments %q", fs.Args()))
	}
	provided := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { provided[f.Name] = true })
	if provided["with"] == provided["with-file"] {
		return reminderFlagExit(errors.New("use one of --with/--with-file"))
	}
	if provided["task"] && *task == "" {
		return reminderFlagExit(errors.New("--task requires a slug"))
	}

	now := time.Now()
	var ringAt time.Time
	var check *flowdb.ReminderCheck
	var re *regexp.Regexp
	var err error
	if when {
		check, re, err = prepareReminderCheck(now, args[1], matches, every, expires)
	} else {
		ringAt, err = parseReminderTime(now, args[1], args[0] == "in")
	}
	if err != nil {
		return reminderFlagExit(err)
	}
	instruction := *with
	if provided["with-file"] {
		data, err := os.ReadFile(*file)
		if err != nil {
			return reminderError(err)
		}
		instruction = string(data)
	}
	instruction = strings.TrimSpace(instruction)
	if len(instruction) == 0 || len(instruction) > busBodyMax {
		return reminderFlagExit(fmt.Errorf("instruction must be 1..%d characters", busBodyMax))
	}

	db, err := openBusDB()
	if err != nil {
		return reminderError(err)
	}
	defer db.Close()
	bound, err := currentSessionTask(db)
	if isNoBindingErr(err) {
		if slug := os.Getenv(autoRunEnvVar); slug != "" {
			bound, err = flowdb.GetTask(db, slug)
		}
	}
	if err != nil && !isNoBindingErr(err) {
		return reminderError(err)
	}
	slug, setter := *task, busUser
	if bound != nil {
		setter = bound.Slug
	}
	if slug == "" {
		if bound == nil {
			if unboundAgentChat(bound) {
				return reminderError(errors.New("flow remind requires a task binding for this target. " + bindChatHint))
			}
			return reminderError(errors.New("not bound to a task; add --task <slug>"))
		}
		slug = bound.Slug
	}
	target, err := flowdb.GetTask(db, slug)
	if isNoBindingErr(err) || (target != nil && target.ArchivedAt.Valid) {
		return reminderError(fmt.Errorf("task %q is missing or archived", slug))
	}
	if err != nil {
		return reminderError(err)
	}
	if target.SessionID.String == "" && unboundAgentChat(bound) {
		return reminderError(fmt.Errorf("task %q has never had a session. %s", slug, bindChatHint))
	}
	label := slug
	if !provided["task"] {
		label += " (your task)"
	}
	var firstLine string
	if check != nil {
		output, err := runReminderCheck(check, target.WorkDir)
		if err != nil {
			return reminderError(fmt.Errorf("check failed: %w", err))
		}
		if re.MatchString(output) {
			return reminderError(fmt.Errorf("already true ('%s'); act now", reminderOutput(output)))
		}
		firstLine, _, _ = strings.Cut(output, "\n")
		now = time.Now()
		check.LastChecked = now.UTC().Format(time.RFC3339)
		check.LastOutput = reminderOutput(output)
	}
	root, err := flowRoot()
	if err != nil {
		return reminderError(err)
	}
	if err := installReminderClock(root); err != nil {
		return reminderError(fmt.Errorf("install reminder clock: %w", err))
	}
	reminder := flowdb.Reminder{
		TaskSlug: slug, Instruction: instruction, SetBy: setter,
		CreatedAt: now.UTC().Format(time.RFC3339), Check: check,
	}
	if check != nil {
		reminder.RingAt = scheduleReminderCheck(check, now)
		id, err := flowdb.InsertReminderCheck(db, reminder)
		if err != nil {
			return reminderError(err)
		}
		expiry, _ := time.Parse(time.RFC3339, check.ExpiresAt)
		fmt.Printf("🔔 I'll remind %s when the check matches (every %s, until %s)  [id %d]\nright now: %s\n",
			label, reminderCheckInterval(check), expiry.Local().Format("2006-01-02 15:04"), id, firstLine)
		return 0
	}

	// Round up to avoid ringing early and store UTC whole seconds for sorting.
	ringAt = ringAt.Add(time.Second - time.Nanosecond).Truncate(time.Second)
	reminder.RingAt = ringAt.UTC().Format(time.RFC3339)
	id, err := flowdb.InsertReminder(db, reminder)
	if err != nil {
		return reminderError(err)
	}
	fmt.Printf("🔔 I'll remind %s at %s (in %s): %s  [id %d]\n",
		label, ringAt.In(now.Location()).Format("15:04"), reminderDuration(ringAt.Sub(now).Round(time.Second)), instruction, id)
	return 0
}

func parseReminderTime(now time.Time, value string, relative bool) (time.Time, error) {
	var ringAt time.Time
	if relative {
		if days, ok := strings.CutSuffix(value, "d"); ok && !strings.ContainsAny(days, "hmnsµμ") {
			duration, err := time.ParseDuration(days + "h")
			if err != nil || duration <= 0 || duration > (1<<63-1)/24 {
				return time.Time{}, fmt.Errorf("invalid day duration %q", value)
			}
			ringAt = now.Add(duration * 24)
		} else {
			duration, err := time.ParseDuration(value)
			if err != nil {
				return time.Time{}, err
			}
			ringAt = now.Add(duration)
		}
	} else if clock, err := time.Parse("15:04", value); err == nil {
		ringAt = time.Date(now.Year(), now.Month(), now.Day(), clock.Hour(), clock.Minute(), 0, 0, now.Location())
		if !ringAt.After(now) {
			next := now.AddDate(0, 0, 1)
			ringAt = time.Date(next.Year(), next.Month(), next.Day(), clock.Hour(), clock.Minute(), 0, 0, now.Location())
		}
	} else if local, err := time.ParseInLocation("2006-01-02 15:04", value, now.Location()); err == nil {
		ringAt = local
	} else {
		var err error
		ringAt, err = time.Parse(time.RFC3339, value)
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid time %q (use HH:MM, YYYY-MM-DD HH:MM, or RFC3339)", value)
		}
	}
	if !ringAt.After(now) {
		return time.Time{}, errors.New("reminder must ring in the future")
	}
	return ringAt, nil
}

func listReminders(slug string, asJSON bool) error {
	db, err := openBusDB()
	if err != nil {
		return err
	}
	defer db.Close()
	reminders, err := flowdb.ListReminders(db, slug)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(reminders)
	}
	now := time.Now()
	tomorrow := now.AddDate(0, 0, 1)
	nextGroup := ""
	for _, a := range reminders {
		if a.Check != nil {
			continue
		}
		ringAt, _ := time.Parse(time.RFC3339, a.RingAt)
		ringAt = ringAt.In(now.Location())
		group := "Later"
		if !ringAt.After(now) {
			group = "Overdue"
		} else if ringAt.Before(time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 0, 0, 0, 0, now.Location())) {
			group = "Today"
		}
		if group != nextGroup {
			fmt.Println(group)
			nextGroup = group
		}
		fmt.Printf("  %d  %s  %s  %s\n", a.ID, a.TaskSlug, ringAt.Format("2006-01-02 15:04"), a.Instruction)
	}
	for _, a := range reminders {
		if a.Check == nil {
			continue
		}
		if nextGroup != "When…" {
			fmt.Println("When…")
			nextGroup = "When…"
		}
		displayReminderWhen(a, now)
	}
	return nil
}

func tickTimedReminders() error {
	root, err := flowRoot()
	if err != nil {
		return err
	}
	unlock, err := lockFileWithMode(filepath.Join(root, "reminder-tick.lock"), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unlock()
	dbPath, err := flowDBPath()
	if err != nil {
		return err
	}
	db, err := flowdb.OpenDBImmediate(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()

	now := time.Now()
	messages, err := flowdb.QueueDueReminders(db, now, func(a flowdb.Reminder) *flowdb.BusMessage {
		reason := ""
		ringAt, _ := time.Parse(time.RFC3339, a.RingAt)
		if late := now.Sub(ringAt); late > 2*time.Minute {
			reason = " · late " + reminderDuration(late.Truncate(time.Minute))
		}
		return reminderMessage(a, reason)
	})
	if err != nil {
		return err
	}
	var deliveryErr error
	for _, m := range messages {
		deliveryErr = errors.Join(deliveryErr, deliverReminder(db, m))
	}
	return deliveryErr
}

func deliverReminder(db *sql.DB, m *flowdb.BusMessage) error {
	reason, unavailable := wakeResumeResult(db, m)
	fmt.Println(reason)
	if !unavailable {
		return nil
	}
	notice := &flowdb.BusMessage{
		ID: newBusID(), CreatedAt: flowdb.NowISO(), Kind: "message",
		FromAssignee: busUser, ToAssignee: busUser,
		Body: fmt.Sprintf("Task %q: %s\n%s", m.ToTaskSlug, m.Body, reason),
	}
	if err := flowdb.InsertBusMessage(db, notice); err != nil {
		return fmt.Errorf("notify user of reminder for %q: %w", m.ToTaskSlug, err)
	}
	maybeDispatch(notice)
	return nil
}

func reminderMessage(r flowdb.Reminder, reason string) *flowdb.BusMessage {
	sender := ""
	if r.SetBy != busUser {
		sender = r.SetBy
	}
	return &flowdb.BusMessage{
		ID: newBusID(), CreatedAt: flowdb.NowISO(), Kind: "message",
		Body:         fmt.Sprintf("🔔 Reminder (from %s): %s%s", r.SetBy, r.Instruction, reason),
		FromAssignee: busUser, FromTaskSlug: sender, ToAssignee: busUser,
		ToTaskSlug: r.TaskSlug, RequireOpenTask: true,
	}
}

func reminderDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
