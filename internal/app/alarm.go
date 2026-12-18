package app

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"flow/internal/flowdb"
)

const alarmUsage = `usage: flow alarm (--in <duration> | --at <time>) (--with <instruction> | --with-file <path>) [--task <slug>]
       flow alarm list [--task <slug>] [--json]
       flow alarm rm <id>`

func cmdAlarm(args []string) int {
	var err error
	switch {
	case len(args) == 1 && args[0] == "tick":
		err = tickAlarms()
	case len(args) > 0 && args[0] == "list":
		fs := flagSet("alarm list")
		task := fs.String("task", "", "filter by task slug")
		asJSON := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return alarmFlagExit(err)
		}
		if fs.NArg() != 0 {
			return alarmFlagExit(fmt.Errorf("unexpected arguments %q", fs.Args()))
		}
		err = listAlarms(*task, *asJSON)
	case len(args) > 0 && args[0] == "rm":
		if len(args) != 2 {
			return alarmFlagExit(errors.New("rm requires an alarm id"))
		}
		id, parseErr := strconv.ParseInt(args[1], 10, 64)
		if parseErr != nil || id <= 0 {
			return alarmFlagExit(fmt.Errorf("invalid alarm id %q", args[1]))
		}
		db, err := openBusDB()
		if err != nil {
			return alarmError(err)
		}
		defer db.Close()
		if err := flowdb.RemoveAlarm(db, id); err != nil {
			return alarmError(err)
		}
		fmt.Printf("removed alarm %d\n", id)
	default:
		return setAlarm(args)
	}
	return alarmError(err)
}

func alarmFlagExit(err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	fmt.Fprintf(os.Stderr, "error: %v\n%s\n", err, alarmUsage)
	return 2
}

func alarmError(err error) int {
	if err == nil {
		return 0
	}
	fmt.Fprintf(os.Stderr, "error: %v\n", err)
	return 1
}

func setAlarm(args []string) int {
	fs := flagSet("alarm")
	fs.Usage = func() { fmt.Fprintln(os.Stderr, alarmUsage) }
	in := fs.String("in", "", "duration until the alarm")
	at := fs.String("at", "", "time to ring")
	with := fs.String("with", "", "instruction")
	file := fs.String("with-file", "", "path to instruction")
	task := fs.String("task", "", "target task slug")
	if err := fs.Parse(args); err != nil {
		return alarmFlagExit(err)
	}
	if fs.NArg() != 0 {
		return alarmFlagExit(fmt.Errorf("unexpected arguments %q", fs.Args()))
	}
	provided := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { provided[f.Name] = true })
	if provided["in"] == provided["at"] || provided["with"] == provided["with-file"] {
		return alarmFlagExit(errors.New("use one of --in/--at and one of --with/--with-file"))
	}
	if provided["task"] && *task == "" {
		return alarmFlagExit(errors.New("--task requires a slug"))
	}

	now := time.Now()
	ringAt, err := parseAlarmTime(now, *in, *at, provided["in"])
	if err != nil {
		return alarmFlagExit(err)
	}
	instruction := *with
	if provided["with-file"] {
		data, err := os.ReadFile(*file)
		if err != nil {
			return alarmError(err)
		}
		instruction = string(data)
	}
	instruction = strings.TrimSpace(instruction)
	if len(instruction) == 0 || len(instruction) > busBodyMax {
		return alarmFlagExit(fmt.Errorf("instruction must be 1..%d characters", busBodyMax))
	}

	db, err := openBusDB()
	if err != nil {
		return alarmError(err)
	}
	defer db.Close()
	bound, err := currentSessionTask(db)
	if isNoBindingErr(err) {
		if slug := os.Getenv(autoRunEnvVar); slug != "" {
			bound, err = flowdb.GetTask(db, slug)
		}
	}
	if err != nil && !isNoBindingErr(err) {
		return alarmError(err)
	}
	slug, setter := *task, busUser
	if bound != nil {
		setter = bound.Slug
	}
	if slug == "" {
		if bound == nil {
			return alarmError(errors.New("not bound to a task; add --task <slug>"))
		}
		slug = bound.Slug
	}
	target, err := flowdb.GetTask(db, slug)
	if isNoBindingErr(err) || (target != nil && target.ArchivedAt.Valid) {
		return alarmError(fmt.Errorf("task %q is missing or archived", slug))
	}
	if err != nil {
		return alarmError(err)
	}
	root, err := flowRoot()
	if err != nil {
		return alarmError(err)
	}
	if err := installAlarmClock(root); err != nil {
		return alarmError(fmt.Errorf("install alarm clock: %w", err))
	}

	// Store UTC whole seconds so the ring_at index orders different offsets
	// and partial seconds correctly. Round up to avoid ringing early.
	if ringAt.Nanosecond() != 0 {
		ringAt = ringAt.Truncate(time.Second).Add(time.Second)
	}
	id, err := flowdb.InsertAlarm(db, flowdb.Alarm{
		TaskSlug: slug, Instruction: instruction, SetBy: setter,
		RingAt: ringAt.UTC().Format(time.RFC3339), CreatedAt: now.UTC().Format(time.RFC3339),
	})
	if err != nil {
		return alarmError(err)
	}
	label := slug
	if bound != nil && bound.Slug == slug {
		label += " (your task)"
	}
	fmt.Printf("alarm %d set on %s, rings %s (in %s): %s\n",
		id, label, ringAt.In(now.Location()).Format("15:04"), ringAt.Sub(now).Round(time.Second), instruction)
	return 0
}

func parseAlarmTime(now time.Time, in, at string, relative bool) (time.Time, error) {
	var ringAt time.Time
	if relative {
		if days, ok := strings.CutSuffix(in, "d"); ok && !strings.ContainsAny(days, "hmnsµμ") {
			duration, err := time.ParseDuration(days + "h")
			if err != nil || duration <= 0 || duration > (1<<63-1)/24 {
				return time.Time{}, fmt.Errorf("invalid day duration %q", in)
			}
			ringAt = now.Add(duration * 24)
		} else {
			duration, err := time.ParseDuration(in)
			if err != nil {
				return time.Time{}, err
			}
			ringAt = now.Add(duration)
		}
	} else if clock, err := time.Parse("15:04", at); err == nil {
		ringAt = time.Date(now.Year(), now.Month(), now.Day(), clock.Hour(), clock.Minute(), 0, 0, now.Location())
		if !ringAt.After(now) {
			next := now.AddDate(0, 0, 1)
			ringAt = time.Date(next.Year(), next.Month(), next.Day(), clock.Hour(), clock.Minute(), 0, 0, now.Location())
		}
	} else if local, err := time.ParseInLocation("2006-01-02 15:04", at, now.Location()); err == nil {
		ringAt = local
	} else {
		var err error
		ringAt, err = time.Parse(time.RFC3339, at)
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid --at %q (use HH:MM, YYYY-MM-DD HH:MM, or RFC3339)", at)
		}
	}
	if !ringAt.After(now) {
		return time.Time{}, errors.New("alarm must ring in the future")
	}
	return ringAt, nil
}

func listAlarms(slug string, asJSON bool) error {
	db, err := openBusDB()
	if err != nil {
		return err
	}
	defer db.Close()
	alarms, err := flowdb.ListAlarms(db, slug)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(alarms)
	}
	for _, a := range alarms {
		ringAt, _ := time.Parse(time.RFC3339, a.RingAt)
		fmt.Printf("%d  %s  %s  (set by %s)  %s\n", a.ID, a.TaskSlug,
			ringAt.Local().Format("2006-01-02 15:04:05 MST"), a.SetBy, a.Instruction)
	}
	return nil
}

func tickAlarms() error {
	root, err := flowRoot()
	if err != nil {
		return err
	}
	unlock, err := lockFileWithMode(filepath.Join(root, "alarm-tick.lock"), syscall.LOCK_EX|syscall.LOCK_NB)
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
	messages, err := flowdb.QueueDueAlarms(db, now, func(a flowdb.Alarm) *flowdb.BusMessage {
		body := fmt.Sprintf("⏰ alarm %d (set by %s): %s", a.ID, a.SetBy, a.Instruction)
		ringAt, _ := time.Parse(time.RFC3339, a.RingAt)
		if late := now.Sub(ringAt); late > 2*time.Minute {
			body += fmt.Sprintf(" [late %s]", late.Truncate(time.Second))
		}
		sender := ""
		if a.SetBy != busUser {
			sender = a.SetBy
		}
		return &flowdb.BusMessage{
			ID: newBusID(), CreatedAt: flowdb.NowISO(), Kind: "message", Body: body,
			FromAssignee: busUser, FromTaskSlug: sender, ToAssignee: busUser,
			ToTaskSlug: a.TaskSlug, RequireOpenTask: true,
		}
	})
	if err != nil {
		return err
	}
	for _, m := range messages {
		fmt.Println(wakeResume(db, m))
	}
	return nil
}
