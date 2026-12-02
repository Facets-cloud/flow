package app

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"flow/internal/flowdb"
	"flow/internal/spawner"
)

// triggerMinEvery is the shortest --every: checks run in the background,
// and a tighter loop would just burn the remote API being watched.
const triggerMinEvery = 10 * time.Second

const triggerUsage = `usage:
  flow trigger add [--task <slug>] --every <dur> [--once] [--ttl <dur>] [--name <n>] -- <cmd...>
  flow trigger list [--all]
  flow trigger run <id>        (run the check once in the foreground; never fires)
  flow trigger pause <id> | resume <id> | rm <id>

A trigger is a shell check flow runs in the background every --every,
inside the Claude rewake waiter (no daemon, no model tokens). Exit 0 with
non-empty stdout = fired: stdout (first 2 KB) is sent as a bus message
from trigger:<name> to user/<task>, which wakes that session. Any other
exit = not yet. Output identical to the last fire is skipped. --once
retires it after its first fire, --ttl after that long; a done or
archived task retires its triggers.

The command runs later, unattended, without any permission prompt, via
/bin/sh -c in the directory you added it from, with FLOW_TRIGGER_ID and
FLOW_TRIGGER_TASK set. It must be safe to re-run (a run can be cut off
and repeated) and is killed after 60s. Triggers only run while some
interactive Claude session is open on this machine.`

// cmdTrigger implements `flow trigger add|list|run|pause|resume|rm`.
func cmdTrigger(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, triggerUsage)
		return 2
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "add":
		return triggerAdd(rest)
	case "list", "ls":
		return triggerList(rest)
	case "run":
		return triggerRunOnce(rest)
	case "pause":
		return triggerSetStatus(rest, "pause", "paused", "active")
	case "resume":
		return triggerSetStatus(rest, "resume", "active", "paused")
	case "rm", "remove":
		return triggerRemove(rest)
	case "-h", "--help", "help":
		fmt.Println(triggerUsage)
		return 0
	}
	fmt.Fprintf(os.Stderr, "error: unknown trigger subcommand %q\n%s\n", sub, triggerUsage)
	return 2
}

func flagPassed(fs *flag.FlagSet, name string) bool {
	seen := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			seen = true
		}
	})
	return seen
}

func triggerAdd(args []string) int {
	fs := flagSet("trigger add")
	task := fs.String("task", "", "task whose session the trigger messages (default: this session's task)")
	every := fs.Duration("every", 0, "how often to run the check (min 10s)")
	once := fs.Bool("once", false, "retire after the first fire")
	ttl := fs.Duration("ttl", 0, "retire after this long")
	name := fs.String("name", "", "short name (the message comes from trigger:<name>)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	argv := fs.Args()
	if len(argv) == 0 {
		fmt.Fprintln(os.Stderr, "error: no check command (put it after --)\n"+triggerUsage)
		return 2
	}
	if *every < triggerMinEvery {
		fmt.Fprintf(os.Stderr, "error: --every is required and must be at least %s\n", triggerMinEvery)
		return 2
	}
	if *ttl < 0 {
		fmt.Fprintln(os.Stderr, "error: --ttl must be positive")
		return 2
	}
	cmd := argv[0]
	if len(argv) > 1 {
		q := make([]string, len(argv))
		for i, a := range argv {
			q[i] = spawner.ShellQuote(a)
		}
		cmd = strings.Join(q, " ")
	}
	if strings.TrimSpace(cmd) == "" {
		fmt.Fprintln(os.Stderr, "error: empty check command")
		return 2
	}
	db, err := openBusDB()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	defer db.Close()
	slug := *task
	if slug == "" {
		slug = lookupBoundTaskSlug()
		if slug == "" {
			fmt.Fprintln(os.Stderr, "error: not in a task-bound session — pass --task <slug>")
			return 2
		}
	}
	t, err := flowdb.GetTask(db, slug)
	if err != nil || t == nil {
		fmt.Fprintf(os.Stderr, "error: no task %q\n", slug)
		return 1
	}
	if err := deliverableTask(t); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	words := strings.Fields(strings.Join(argv, " "))
	if len(words) == 0 {
		fmt.Fprintln(os.Stderr, "error: empty check command")
		return 2
	}
	n := strings.TrimSpace(*name)
	if n == "" {
		n = filepath.Base(words[0])
	}
	if r := []rune(n); len(r) > 40 {
		n = string(r[:40])
	}
	now := time.Now()
	tr := &flowdb.Trigger{
		TaskSlug: slug, Name: n, Cmd: cmd, Cwd: cwd, Every: every.String(), Once: *once,
		NextRunAt: flowdb.TriggerTime(now),
	}
	if *ttl > 0 {
		tr.ExpiresAt = flowdb.TriggerTime(now.Add(*ttl))
	}
	if err := flowdb.InsertTrigger(db, tr); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	fmt.Printf("trigger #%d %q → user/%s every %s", tr.ID, n, slug, tr.Every)
	if *once {
		fmt.Print(", once")
	}
	if tr.ExpiresAt != "" {
		fmt.Printf(", until %s", tr.ExpiresAt)
	}
	fmt.Println()
	fmt.Println("It runs in the background (any open interactive Claude session's waiter); a fire arrives as flow bus mail. Go idle — do not poll.")
	return 0
}

func triggerList(args []string) int {
	fs := flagSet("trigger list")
	all := fs.Bool("all", false, "include retired triggers")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	db, err := openBusDB()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	defer db.Close()
	ts, err := flowdb.ListTriggers(db, *all)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if len(ts) == 0 {
		fmt.Println("no triggers")
		return 0
	}
	now := time.Now()
	fmt.Printf("%-4s %-8s %-24s %-16s %-6s %-9s %-5s %-5s %s\n", "ID", "STATUS", "TASK", "NAME", "EVERY", "NEXT", "FIRES", "EXIT", "CMD")
	for _, t := range ts {
		next := "-"
		if t.Status == "active" {
			next = "now"
			if at, err := time.Parse(time.RFC3339, t.NextRunAt); err == nil && at.After(now) {
				next = "in " + at.Sub(now).Round(time.Second).String()
			}
			if t.LeasePID != 0 && t.LeaseUntil > flowdb.TriggerTime(now) {
				next = "running"
			}
		}
		exit := "-"
		if t.LastExit.Valid {
			exit = strconv.FormatInt(t.LastExit.Int64, 10)
		}
		flags := ""
		if t.Once {
			flags = " [once]"
		}
		if t.ExpiresAt != "" {
			flags += " [until " + t.ExpiresAt + "]"
		}
		fmt.Printf("%-4d %-8s %-24s %-16s %-6s %-9s %-5d %-5s %s%s\n", t.ID, t.Status, t.TaskSlug, t.Name,
			t.Every, next, t.Fires, exit, oneLine(t.Cmd, 60), flags)
		if t.Status == "retired" && t.LastError != "" {
			fmt.Printf("     %s\n", oneLine(t.LastError, 100))
		}
	}
	return 0
}

func triggerByArg(db *sql.DB, args []string, verb string) (*flowdb.Trigger, int) {
	if len(args) != 1 {
		fmt.Fprintf(os.Stderr, "usage: flow trigger %s <id>\n", verb)
		return nil, 2
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(args[0], "#"), 10, 64)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: bad trigger id %q\n", args[0])
		return nil, 2
	}
	t, err := flowdb.GetTrigger(db, id)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return nil, 1
	}
	if t == nil {
		fmt.Fprintf(os.Stderr, "error: no trigger #%d\n", id)
		return nil, 1
	}
	return t, 0
}

// triggerRunOnce runs a check in the foreground for debugging. It never
// fires and changes nothing: it only shows what the runner would decide.
func triggerRunOnce(args []string) int {
	db, err := openBusDB()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	defer db.Close()
	t, rc := triggerByArg(db, args, "run")
	if t == nil {
		return rc
	}
	ctx, cancel := context.WithTimeout(context.Background(), triggerTimeout)
	defer cancel()
	cmd, stdout, stderr := triggerCommand(ctx, t)
	err = cmd.Run()
	killGroup(cmd)
	run := triggerOutcome(ctx, err, stdout, stderr)
	fmt.Printf("exit: %d\n", run.Exit)
	if s := strings.TrimSpace(stdout.String()); s != "" {
		fmt.Printf("stdout:\n%s\n", s)
	}
	if s := strings.TrimSpace(run.Stderr); s != "" {
		fmt.Printf("stderr:\n%s\n", s)
	}
	switch {
	case !run.Fired:
		fmt.Println("result: not yet (fires only on exit 0 with non-empty stdout)")
	case run.FP == t.LastFP:
		fmt.Println("result: would fire, but the output matches the last fire — skipped as a duplicate")
	default:
		fmt.Printf("result: would fire → message to user/%s (not sent: run never fires)\n", t.TaskSlug)
	}
	return 0
}

func triggerSetStatus(args []string, verb, to, from string) int {
	db, err := openBusDB()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	defer db.Close()
	t, rc := triggerByArg(db, args, verb)
	if t == nil {
		return rc
	}
	ok, err := flowdb.SetTriggerStatus(db, t.ID, to, from)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if !ok {
		fmt.Fprintf(os.Stderr, "error: trigger #%d is %s, not %s\n", t.ID, t.Status, from)
		return 1
	}
	fmt.Printf("trigger #%d %s\n", t.ID, to)
	return 0
}

func triggerRemove(args []string) int {
	db, err := openBusDB()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	defer db.Close()
	t, rc := triggerByArg(db, args, "rm")
	if t == nil {
		return rc
	}
	if _, err := flowdb.DeleteTrigger(db, t.ID); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	fmt.Printf("trigger #%d removed\n", t.ID)
	return 0
}
