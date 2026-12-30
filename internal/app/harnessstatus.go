package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"flow/internal/flowdb"
	"flow/internal/ps"
)

// Task STATE: one field per task, folded from the task row, the bus, the
// harness event log (harnessevents.go) and one pid check. Evaluated top
// to bottom, first match wins:
//
//	Done     task done, not in a turn (or the process is gone)
//	Backlog  not done, never had a session
//	Down     the harness process is gone, task not done
//	Stuck    alive but not moving: no hook event for modelLimit after a
//	         turn-start / tool-end, a tool open past its limit, the last
//	         turn ended on an API error (StopFailure: usage or rate limit,
//	         overload, ...), or unread mail older than mailLimit outside a
//	         turn
//
// Alive means the process is the one the hooks saw: a pid that now runs a
// process started after it was recorded was reused (the harness died),
// and a session found only by scanning argv must be a harness executable,
// not e.g. a `python3 watch.py <session-id>` it left running.
//	Working  in a turn, within limits
//	Waiting  not in a turn and a wait is reported: a fresh ask to the
//	         user, waiting_on, child tasks in progress; or a question
//	         tool open in the turn
//	Idle     not in a turn, nothing reported (DETAIL says how long)
//
// `--record` persists each task's state and appends every change to
// $FLOW_ROOT/harness/transitions.jsonl: the feed a supervisor (keepup)
// acts on.

const (
	StateDone    = "Done"
	StateBacklog = "Backlog"
	StateDown    = "Down"
	StateStuck   = "Stuck"
	StateWorking = "Working"
	StateWaiting = "Waiting"
	StateIdle    = "Idle"
)

// Limits (see the research note in the harness-agnostic-session-state-
// detection-research task: over 2 days of real Claude transcripts a model
// step took p50 3s / p99 34s / max 267s; a tool step p50 0.3s / p99 180s).
var (
	harnessModelLimit = 5 * time.Minute
	harnessToolLimit  = 10 * time.Minute
	harnessMailLimit  = 2 * time.Minute
	// Tools that wait on a person: open = Waiting, never Stuck.
	harnessQuestionTools = map[string]bool{"AskUserQuestion": true, "ExitPlanMode": true, "request_user_input": true}
	// Longer per-tool limits (subagents report their own activity through
	// the same hooks, which keeps them out of Stuck while they work).
	harnessToolLimits = map[string]time.Duration{"Agent": 30 * time.Minute, "Task": 30 * time.Minute}
)

// harnessLimits are the Stuck thresholds in force for one evaluation.
type harnessLimits struct{ model, tool, mail time.Duration }

// currentHarnessLimits is the defaults overridden by
// FLOW_HARNESS_LIMITS="model=5m,tool=10m,mail=2m" (any subset; for trials
// and tuning). evalTaskHarnessState reads it on every call, so `flow
// status`, `flow list tasks`, `flow show task` and the wake path always
// agree.
func currentHarnessLimits() harnessLimits {
	l := harnessLimits{model: harnessModelLimit, tool: harnessToolLimit, mail: harnessMailLimit}
	for _, kv := range strings.Split(os.Getenv("FLOW_HARNESS_LIMITS"), ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(kv), "=")
		d, err := time.ParseDuration(v)
		if !ok || err != nil || d <= 0 {
			continue
		}
		switch k {
		case "model":
			l.model = d
		case "tool":
			l.tool = d
		case "mail":
			l.mail = d
		}
	}
	return l
}

// harnessAlive reports whether pid is a live process (tests pin it).
var harnessAlive = func(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// taskHarnessState is one task's evaluated STATE plus its evidence.
type taskHarnessState struct {
	Slug       string `json:"slug"`
	Parent     string `json:"parent,omitempty"`
	State      string `json:"state"`
	Since      string `json:"since,omitempty"`
	Detail     string `json:"detail,omitempty"`
	Lifecycle  string `json:"lifecycle"`
	Harness    string `json:"harness,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	PID        int    `json:"pid,omitempty"`
	Alive      *bool  `json:"alive,omitempty"`
	InTurn     bool   `json:"in_turn"`
	OpenTool   string `json:"open_tool,omitempty"`
	LastEvent  string `json:"last_event,omitempty"`
	LastAt     string `json:"last_event_at,omitempty"`
	MailUnread int    `json:"mail_unread"`
	MailOldest string `json:"mail_oldest_at,omitempty"`
	// MailFYI counts unread FYIs and broadcasts (excluded from MailUnread).
	MailFYI int `json:"mail_fyi_unread"`
	// TurnError is the API error that ended the last turn (Claude
	// StopFailure: "rate_limit", "overloaded", ...), TurnErrorMsg its
	// message; both clear when the next turn starts.
	TurnError    string `json:"turn_error,omitempty"`
	TurnErrorMsg string `json:"turn_error_msg,omitempty"`
	Ask          string `json:"open_ask,omitempty"`
	Children     int    `json:"children_running"`
	WaitingOn    string `json:"waiting_on,omitempty"`
	// Turn facts for a supervisor (keepup) that decides from hooks alone.
	TurnStartedAt string `json:"turn_started_at,omitempty"`
	// LastTurnStartedAt is set even after the turn ended: an ask sent
	// before it is stale (answered in the session or superseded).
	LastTurnStartedAt string `json:"last_turn_started_at,omitempty"`
	TurnOrigin        string `json:"turn_origin,omitempty"`
	LastUserTurnAt    string `json:"last_user_turn_at,omitempty"`
	ToolStartedAt     string `json:"tool_started_at,omitempty"`
	// ToolInput is the open tool's redacted summary (toolInputSummary:
	// program + subcommand, a path or a host) — never its raw input.
	ToolInput string `json:"tool_input,omitempty"`
}

// harnessTransition is one line of transitions.jsonl.
type harnessTransition struct {
	TS     string `json:"ts"`
	Slug   string `json:"slug"`
	Parent string `json:"parent,omitempty"`
	From   string `json:"from"`
	To     string `json:"to"`
	Detail string `json:"detail,omitempty"`
}

type openTool struct {
	id, name, input string
	at              time.Time
}

// replayEvents folds the event log into turn position.
type replay struct {
	inTurn, everTurn bool
	open             []openTool
	last             harnessEvent
	lastAt           time.Time
	turnStartAt      time.Time
	turnOrigin       string
	lastUserTurnAt   time.Time
	pid              int
	pidAt            time.Time // when the event that recorded pid fired
	harness          string
	// turnErr/turnErrMsg: the last turn ended on an API error.
	turnErr, turnErrMsg string
}

func replayHarnessEvents(evs []harnessEvent) replay {
	var r replay
	for _, ev := range evs {
		if ev.Kind == evSnapshot {
			if ev.Snap != nil {
				r = replayFromSnapshot(ev.Snap)
			}
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, ev.TS)
		if err != nil {
			continue
		}
		r.last, r.lastAt = ev, at
		if ev.PID > 0 {
			r.pid, r.pidAt = ev.PID, at
		}
		if ev.Kind != evTurnEnd {
			r.turnErr, r.turnErrMsg = "", ""
		}
		if ev.Harness != "" {
			r.harness = ev.Harness
		}
		switch ev.Kind {
		case evSessionStart:
			r.inTurn, r.open = false, nil
		case evTurnStart:
			r.inTurn, r.everTurn, r.open, r.turnStartAt, r.turnOrigin = true, true, nil, at, ev.Origin
			if ev.Origin == "user" {
				r.lastUserTurnAt = at
			}
		case evToolStart:
			r.inTurn, r.everTurn = true, true
			r.open = append(r.open, openTool{ev.ToolID, ev.Tool, ev.Summary, at})
		case evToolEnd:
			r.inTurn, r.everTurn = true, true
			r.open = closeTool(r.open, ev)
		case evStep:
			r.inTurn, r.everTurn, r.open = true, true, nil
		case evTurnEnd:
			r.inTurn, r.open = false, nil
			r.turnErr, r.turnErrMsg = ev.Error, ev.ErrorMsg
		}
	}
	return r
}

// closeTool drops the open tool ev ends: by id, else the oldest of that name.
func closeTool(open []openTool, ev harnessEvent) []openTool {
	for i, o := range open {
		if (ev.ToolID != "" && o.id == ev.ToolID) || (ev.ToolID == "" && o.name == ev.Tool) {
			return append(open[:i:i], open[i+1:]...)
		}
	}
	return open
}

func (l harnessLimits) toolLimit(name string) time.Duration {
	if d, ok := harnessToolLimits[name]; ok {
		return d
	}
	return l.tool
}

func ago(now, t time.Time) string {
	d := now.Sub(t).Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func parseTS(s string) time.Time {
	for _, l := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(l, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// stateFacts is what one task's STATE needs from the DB besides its row.
type stateFacts struct {
	mailUnread, mailFYI int
	mailOldest          string // created_at of the oldest unread, non-FYI mail
	askAt, askBody      string // newest pending ask to the human
	children            int    // in-progress child tasks
	noAutoWake          bool
}

// loadStateFacts reads the facts of all slugs with one query per kind of
// fact, however many slugs there are. Best effort: a query that fails
// leaves its facts zero.
func loadStateFacts(db *sql.DB, slugs ...string) map[string]stateFacts {
	facts := make(map[string]stateFacts, len(slugs))
	in, err := json.Marshal(slugs)
	if err != nil {
		return facts
	}
	each := func(query string, row func(*sql.Rows) error) {
		rows, err := db.Query(query, string(in))
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			if row(rows) != nil {
				return
			}
		}
	}
	var slug string
	// Only actionable mail counts toward Stuck: FYIs and broadcasts wait,
	// unread by design, for the session's next real turn (they never wake
	// it), so an idle session holding only those is not stuck.
	each(`SELECT to_task_slug, kind='broadcast' OR fyi=1 AS quiet, COUNT(*), MIN(created_at) FROM bus_messages
		WHERE status='pending' AND to_task_slug IN (SELECT value FROM json_each(?))
		GROUP BY to_task_slug, quiet`, func(r *sql.Rows) error {
		var quiet bool
		var n int
		var oldest string
		err := r.Scan(&slug, &quiet, &n, &oldest)
		f := facts[slug]
		if quiet {
			f.mailFYI = n
		} else {
			f.mailUnread, f.mailOldest = n, oldest
		}
		facts[slug] = f
		return err
	})
	// Newest first, so a task's first row is its ask.
	each(`SELECT from_task_slug, created_at, body FROM bus_messages
		WHERE from_task_slug IN (SELECT value FROM json_each(?))
		AND to_task_slug IS NULL AND kind='message' AND fyi=0 AND status='pending'
		ORDER BY created_at DESC, rowid`, func(r *sql.Rows) error {
		var at, body string
		err := r.Scan(&slug, &at, &body)
		if f := facts[slug]; f.askAt == "" {
			f.askAt, f.askBody = at, body
			facts[slug] = f
		}
		return err
	})
	each(`SELECT parent_slug, COUNT(*) FROM tasks
		WHERE parent_slug IN (SELECT value FROM json_each(?)) AND status='in-progress' AND archived_at IS NULL
		GROUP BY parent_slug`, func(r *sql.Rows) error {
		var n int
		err := r.Scan(&slug, &n)
		f := facts[slug]
		f.children = n
		facts[slug] = f
		return err
	})
	each(`SELECT task_slug FROM task_tags
		WHERE task_slug IN (SELECT value FROM json_each(?)) AND tag='`+noAutoWakeTag+`'`, func(r *sql.Rows) error {
		err := r.Scan(&slug)
		f := facts[slug]
		f.noAutoWake = true
		facts[slug] = f
		return err
	})
	return facts
}

// evalTaskHarnessState computes t's STATE at now. For many tasks, load
// their facts together and call evalHarnessState on each.
func evalTaskHarnessState(db *sql.DB, t *flowdb.Task, now time.Time) taskHarnessState {
	return evalHarnessState(loadStateFacts(db, t.Slug)[t.Slug], t, now)
}

// evalHarnessState computes t's STATE at now from its facts. It may run
// tmux for a tmux-hosted session, so it takes no DB: no lock is held then.
func evalHarnessState(facts stateFacts, t *flowdb.Task, now time.Time) taskHarnessState {
	s := taskHarnessState{Slug: t.Slug, Lifecycle: t.Status, Parent: t.ParentSlug.String,
		SessionID: t.SessionID.String, Harness: t.Harness.String, WaitingOn: t.WaitingOn.String}
	if s.Harness == "" && s.SessionID != "" {
		s.Harness = "claude"
	}
	r := replayHarnessEvents(readHarnessEvents(s.SessionID))
	s.InTurn = r.inTurn
	if r.last.Kind != "" {
		s.LastEvent, s.LastAt = r.last.Kind, r.lastAt.UTC().Format(time.RFC3339)
	}
	if len(r.open) > 0 {
		o := r.open[len(r.open)-1]
		s.OpenTool, s.ToolInput, s.ToolStartedAt = o.name, o.input, o.at.UTC().Format(time.RFC3339)
	}
	if r.inTurn && !r.turnStartAt.IsZero() {
		s.TurnStartedAt, s.TurnOrigin = r.turnStartAt.UTC().Format(time.RFC3339), r.turnOrigin
	}
	if !r.turnStartAt.IsZero() {
		s.LastTurnStartedAt = r.turnStartAt.UTC().Format(time.RFC3339)
	}
	if !r.lastUserTurnAt.IsZero() {
		s.LastUserTurnAt = r.lastUserTurnAt.UTC().Format(time.RFC3339)
	}
	// Liveness: the pid the hooks recorded; an auto run's supervisor when
	// there is none yet. Unknown (no pid at all) never reads as Down.
	pid, pidAt := r.pid, r.pidAt
	if pid == 0 && t.AutoRunStatus.String == "running" && t.AutoRunPID.Valid {
		pid, pidAt = int(t.AutoRunPID.Int64), parseTS(t.AutoRunStarted.String)
	}
	noEvents := r.last.Kind == ""
	host := getTmuxHost(t)
	if host == nil && pid == 0 && s.SessionID != "" {
		// No hook has recorded a pid (the session predates the recorder):
		// look the session id up in the process table / Claude's registry.
		pid = harnessFindPID(s.SessionID)
		if pid == 0 {
			pid = -1 // looked, nothing runs it
		}
	}
	reusedBy := ""
	if host != nil {
		alive := host.alive()
		pid = host.PID
		s.PID, s.Alive = pid, &alive
	} else if pid > 0 {
		s.PID = pid
		alive := harnessAlive(pid)
		if alive && !pidAt.IsZero() {
			// The pid is only proof of life while it still names the
			// process the hooks saw: one started after the recording is a
			// reuse, and the harness that held it is gone.
			if p, ok := harnessProcInfo(pid); ok && !p.start.IsZero() && p.start.After(pidAt.Add(harnessPIDStartSlack)) {
				alive, reusedBy = false, p.program()
			}
		}
		s.Alive = &alive
	} else if pid < 0 {
		alive := false
		s.Alive = &alive
	}
	s.MailUnread, s.MailFYI, s.MailOldest, s.Children = facts.mailUnread, facts.mailFYI, facts.mailOldest, facts.children
	if facts.askAt != "" && (r.turnStartAt.IsZero() || parseTS(facts.askAt).After(r.turnStartAt)) {
		s.Ask = hsOneLine(facts.askBody, 80)
	}

	dead := s.Alive != nil && !*s.Alive
	since := r.lastAt
	set := func(state, detail string, at time.Time) taskHarnessState {
		s.State, s.Detail = state, detail
		if !at.IsZero() {
			s.Since = at.UTC().Format(time.RFC3339)
		}
		return s
	}
	doneAt := parseTS(t.StatusChangedAt.String)
	switch {
	case t.Status == "done" && (!r.inTurn || dead):
		return set(StateDone, "", doneAt)
	case t.Status != "done" && s.SessionID == "":
		return set(StateBacklog, "", time.Time{})
	case t.Status != "done" && dead:
		if pid < 0 {
			return set(StateDown, "no process runs this session", since)
		}
		if reusedBy != "" {
			return set(StateDown, fmt.Sprintf("process %d gone (pid reused by %s)", pid, reusedBy), since)
		}
		return set(StateDown, fmt.Sprintf("process %d gone", pid), since)
	}
	doneNote := ""
	if t.Status == "done" {
		doneNote = " · task done"
		if !r.turnStartAt.IsZero() && r.turnStartAt.After(doneAt) {
			doneNote = " · reopened after done"
		}
	}
	quiet := now.Sub(r.lastAt)
	lim := currentHarnessLimits()
	if r.inTurn {
		if len(r.open) > 0 {
			o := r.open[len(r.open)-1]
			if harnessQuestionTools[o.name] {
				return set(StateWaiting, "question open: "+o.name+doneNote, o.at)
			}
			if quiet >= lim.toolLimit(o.name) {
				return set(StateStuck, fmt.Sprintf("tool %s open %s, no hook event since%s", o.name, ago(now, o.at), doneNote), o.at)
			}
			return set(StateWorking, fmt.Sprintf("tool %s %s%s", o.name, ago(now, o.at), doneNote)+mailNote(s, now), o.at)
		}
		limit := lim.model
		what := "model step"
		if r.last.Kind == evStep { // agy: model and tool time are not separable
			limit, what = lim.tool, "step"
		}
		if quiet >= limit {
			return set(StateStuck, fmt.Sprintf("%s %s, no hook event since %s%s", what, ago(now, r.lastAt), r.last.Kind, doneNote), r.lastAt)
		}
		return set(StateWorking, fmt.Sprintf("%s %s%s", what, ago(now, r.lastAt), doneNote)+mailNote(s, now), r.lastAt)
	}
	if r.turnErr != "" {
		// The turn died on an API error and nothing has started since: the
		// session is alive but cannot move until someone retries it (a usage
		// limit until its reset). Not Working, and not a reported wait.
		s.TurnError, s.TurnErrorMsg = r.turnErr, r.turnErrMsg
		d := fmt.Sprintf("turn failed %s ago: %s", ago(now, r.lastAt), r.turnErr)
		if r.turnErrMsg != "" {
			d += " (" + hsOneLine(r.turnErrMsg, 80) + ")"
		}
		return set(StateStuck, d+doneNote+mailNote(s, now), r.lastAt)
	}
	if s.MailUnread > 0 && now.Sub(parseTS(s.MailOldest)) >= lim.mail && !facts.noAutoWake {
		return set(StateStuck, fmt.Sprintf("%d msg(s) unread %s while idle (not consumed)", s.MailUnread, ago(now, parseTS(s.MailOldest))), parseTS(s.MailOldest))
	}
	var waits []string
	if s.Ask != "" {
		waits = append(waits, "ask: "+s.Ask)
	}
	if s.Children > 0 {
		waits = append(waits, fmt.Sprintf("%d child task(s) running", s.Children))
	}
	if s.WaitingOn != "" {
		waits = append(waits, "waiting_on: "+hsOneLine(s.WaitingOn, 80))
	}
	if len(waits) > 0 {
		return set(StateWaiting, strings.Join(waits, " · "), since)
	}
	if noEvents {
		return set(StateIdle, "alive, no hook events yet (session predates the recorder)", since)
	}
	if !r.everTurn {
		return set(StateIdle, "never prompted", since)
	}
	if r.turnOrigin == "user" {
		return set(StateWaiting, "on the user: their typed turn ended "+ago(now, r.lastAt)+" ago", since)
	}
	return set(StateIdle, "idle "+ago(now, r.lastAt), since)
}

func mailNote(s taskHarnessState, now time.Time) string {
	if s.MailUnread == 0 {
		return ""
	}
	return fmt.Sprintf(" · %d msg(s) queued", s.MailUnread)
}

func hsOneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) > n {
		return string([]rune(s)[:n-1]) + "…"
	}
	return s
}

// --- persistence ---------------------------------------------------------

func harnessStateDir() string {
	root, err := flowRoot()
	if err != nil {
		return ""
	}
	return filepath.Join(root, "harness")
}

type storedHarnessState struct {
	State  string `json:"state"`
	Since  string `json:"since"`
	Detail string `json:"detail"`
}

func loadStoredStates() map[string]storedHarnessState {
	m := map[string]storedHarnessState{}
	b, err := os.ReadFile(filepath.Join(harnessStateDir(), "states.json"))
	if err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func saveStoredStates(m map[string]storedHarnessState) error {
	dir := harnessStateDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", " ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "states.json.tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "states.json"))
}

func appendTransitions(ts []harnessTransition) error {
	if len(ts) == 0 {
		return nil
	}
	dir := harnessStateDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "transitions.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	for _, t := range ts {
		b, _ := json.Marshal(t)
		if _, err := f.Write(append(b, '\n')); err != nil {
			return err
		}
	}
	return nil
}

// --- command -------------------------------------------------------------

// harnessStatusTasks picks the tasks to evaluate: the named ones, or every
// non-archived task with a session that is in progress or closed within a
// day (so the → Done edge is seen).
func harnessStatusTasks(db *sql.DB, refs []string, now time.Time) ([]*flowdb.Task, error) {
	if len(refs) > 0 {
		var out []*flowdb.Task
		for _, ref := range refs {
			t, err := flowdb.GetTask(db, ref)
			if err != nil || t == nil {
				return nil, fmt.Errorf("no task %q", ref)
			}
			out = append(out, t)
		}
		return out, nil
	}
	all, err := flowdb.ListTasks(db, flowdb.TaskFilter{Kind: ""})
	if err != nil {
		return nil, err
	}
	var out []*flowdb.Task
	for _, t := range all {
		if !t.SessionID.Valid || t.SessionID.String == "" || t.ArchivedAt.Valid {
			continue
		}
		if t.Status == "done" && now.Sub(parseTS(t.StatusChangedAt.String)) > 24*time.Hour {
			continue
		}
		if t.Status == "backlog" {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

// harnessRecordWindow runs between --record's read and its save (tests
// widen it to prove the flock serializes concurrent records).
var harnessRecordWindow = func() {}

func cmdHarnessStatus(args []string) int {
	var refs []string
	for len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		refs, args = append(refs, args[0]), args[1:]
	}
	fs := flagSet("status")
	asJSON := fs.Bool("json", false, "emit JSON")
	record := fs.Bool("record", false, "persist states and append changes to $FLOW_ROOT/harness/transitions.jsonl; prints the transitions")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	refs = append(refs, fs.Args()...)
	db, err := openBusDB()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	defer db.Close()
	now := time.Now()
	tasks, err := harnessStatusTasks(db, refs, now)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	slugs := make([]string, 0, len(tasks))
	for _, t := range tasks {
		slugs = append(slugs, t.Slug)
	}
	facts := loadStateFacts(db, slugs...)
	var states []taskHarnessState
	for _, t := range tasks {
		states = append(states, evalHarnessState(facts[t.Slug], t, now))
	}
	sort.Slice(states, func(i, j int) bool { return states[i].Slug < states[j].Slug })

	if *record {
		// Concurrent supervisors: the read-compare-append-save below runs
		// under one flock so a transition is never lost or doubled.
		unlock := flockPath(filepath.Join(harnessStateDir(), "states.lock"))
		defer unlock()
		stored := loadStoredStates()
		harnessRecordWindow()
		var trans []harnessTransition
		for i, s := range states {
			prev, seen := stored[s.Slug]
			if seen && prev.State == s.State {
				states[i].Since = prev.Since
				prev.Detail = s.Detail
				stored[s.Slug] = prev
				continue
			}
			since := now.UTC().Format(time.RFC3339)
			states[i].Since = since
			stored[s.Slug] = storedHarnessState{State: s.State, Since: since, Detail: s.Detail}
			from := ""
			if seen {
				from = prev.State
			}
			trans = append(trans, harnessTransition{TS: since, Slug: s.Slug, Parent: s.Parent,
				From: from, To: s.State, Detail: s.Detail})
		}
		if err := appendTransitions(trans); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		if err := saveStoredStates(stored); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		if *asJSON {
			return printJSON(map[string]any{"states": states, "transitions": trans})
		}
		for _, t := range trans {
			from := t.From
			if from == "" {
				from = "(new)"
			}
			fmt.Printf("%s %s: %s → %s  %s\n", t.TS, t.Slug, from, t.To, t.Detail)
		}
		return 0
	}
	if *asJSON {
		return printJSON(states)
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "TASK\tSTATE\tSINCE\tDETAIL")
	for _, s := range states {
		since := ""
		if s.Since != "" {
			since = ago(now, parseTS(s.Since))
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", s.Slug, s.State, since, s.Detail)
	}
	_ = w.Flush()
	return 0
}

func printJSON(v any) int {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	fmt.Println(string(b))
	return 0
}

// harnessFindPID finds a live process for session sid when no hook has
// recorded one: Claude's own registry (~/.claude/sessions/<pid>.json,
// trusted only while that pid still runs the process it registered),
// then a harness process whose argv names the id (claude --resume <id>,
// codex resume <id>, agy --conversation <id>). Anything else that carries
// the id — a `python3 watch.py <id>` the session left running, a `tail`
// on its log — is not the session and never makes it read alive.
// Cached per run.
var harnessFindPID = func(sid string) int {
	harnessPIDIndexOnce()
	return harnessPIDIndex[strings.ToLower(sid)]
}

var harnessPIDIndex map[string]int

func harnessPIDIndexOnce() {
	if harnessPIDIndex != nil {
		return
	}
	harnessPIDIndex = map[string]int{}
	procs := harnessProcTable()
	if home, err := os.UserHomeDir(); err == nil {
		files, _ := filepath.Glob(filepath.Join(home, ".claude", "sessions", "*.json"))
		for _, f := range files {
			var reg struct {
				PID       int    `json:"pid"`
				SessionID string `json:"sessionId"`
				ProcStart string `json:"procStart"`
			}
			if b, err := os.ReadFile(f); err != nil || json.Unmarshal(b, &reg) != nil || reg.SessionID == "" || !harnessAlive(reg.PID) {
				continue
			}
			if p, ok := procs[reg.PID]; ok && reg.ProcStart != "" && !p.start.IsZero() && !sameProcStart(reg.ProcStart, p.start) {
				continue // a stale registry file whose pid was reused
			}
			harnessPIDIndex[strings.ToLower(reg.SessionID)] = reg.PID
		}
	}
	indexArgvSessions(harnessPIDIndex, procs)
}

// indexArgvSessions adds to index every session id (a uuid-shaped argv
// word) a harness process in procs names, keeping existing entries.
func indexArgvSessions(index map[string]int, procs map[int]procInfo) {
	for pid, p := range procs {
		if !isHarnessCommand(p.args) {
			continue
		}
		for _, a := range p.args[1:] {
			if len(a) >= 32 && strings.Count(a, "-") == 4 {
				k := strings.ToLower(a)
				if _, ok := index[k]; !ok {
					index[k] = pid
				}
			}
		}
	}
}

// harnessPIDStartSlack absorbs ps's whole-second start times and small
// clock skew when comparing a process start with the event that recorded
// its pid.
const harnessPIDStartSlack = 2 * time.Second

// procInfo is one process-table row.
type procInfo struct {
	start time.Time
	args  []string
}

// program is the process's executable name, for a Down detail.
func (p procInfo) program() string {
	if len(p.args) == 0 {
		return "another process"
	}
	return filepath.Base(p.args[0])
}

// harnessProcInfo looks pid up in the process table (tests pin it).
// ok=false when unknown, and liveness then rests on harnessAlive alone.
var harnessProcInfo = func(pid int) (procInfo, bool) {
	p, ok := harnessProcTable()[pid]
	return p, ok
}

var (
	harnessProcs   map[int]procInfo
	harnessProcsAt time.Time
)

// harnessProcTable is ps.Table parsed, cached for a
// couple of seconds so evaluating many tasks costs one ps.
func harnessProcTable() map[int]procInfo {
	if harnessProcs != nil && time.Since(harnessProcsAt) < 2*time.Second {
		return harnessProcs
	}
	harnessProcs, harnessProcsAt = map[int]procInfo{}, time.Now()
	out, err := ps.Table()
	if err != nil {
		return harnessProcs
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 7 { // pid, 5 lstart fields, argv0
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		st, _ := parsePSStart(strings.Join(f[1:6], " "))
		harnessProcs[pid] = procInfo{start: st, args: f[6:]}
	}
	return harnessProcs
}

// parsePSStart parses ps's lstart ("Sat Dec  5 13:38:03 2026", local
// time), the same shape Claude records as procStart.
func parsePSStart(s string) (time.Time, error) {
	return time.ParseInLocation("Mon Jan _2 15:04:05 2006", strings.Join(strings.Fields(s), " "), time.Local)
}

// sameProcStart reports whether Claude's registry procStart (ps lstart
// text; Claude writes it in UTC) names a process started at start. An
// unparseable value never disqualifies the entry.
func sameProcStart(procStart string, start time.Time) bool {
	st, err := parsePSStart(procStart)
	if err != nil {
		return true
	}
	utc := time.Date(st.Year(), st.Month(), st.Day(), st.Hour(), st.Minute(), st.Second(), 0, time.UTC)
	return st.Equal(start) || utc.Equal(start)
}

// harnessExecNames are the executables a flow-bound session runs as.
var harnessExecNames = []string{"claude", "codex", "agy", "antigravity", "prx", "praxis"}

// isHarnessCommand reports whether argv is a harness process: its
// executable is named for a harness ("claude", "codex", "agy", ...; bg
// Claude sessions retitle themselves "claude bg-..."), is Claude's native
// build (.../claude/versions/<v>), or is a JS runtime running a harness
// script (npm-installed codex). A python or shell process never is, even
// when its argv carries the session id.
func isHarnessCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	named := func(path string) bool {
		base := strings.ToLower(filepath.Base(path))
		for _, n := range harnessExecNames {
			if base == n || strings.HasPrefix(base, n+"-") || strings.HasPrefix(base, n+".") {
				return true
			}
		}
		return false
	}
	if named(args[0]) || strings.Contains(args[0], "/claude/versions/") {
		return true
	}
	switch filepath.Base(args[0]) {
	case "node", "bun", "deno":
		return len(args) > 1 && named(args[1])
	}
	return false
}
