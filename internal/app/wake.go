package app

import (
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"flow/internal/flowdb"
	"flow/internal/harness"
	"flow/internal/harness/claude"
)

// Harness wake: get bus mail in front of a bound session with no listener
// armed.
//
//	flow message / broadcast / dead-child ping / driver notice / attachment
//	   │  flowdb.InsertBusMessage ──► AfterInsert ──► wakeTask(slug)
//	   ▼
//	gates: wake on · task recipient · in-progress · not an auto run ·
//	       session live (harness Waker) · idle (hook-tracked state)
//	   │ idle                                   │ busy
//	   ▼                                        ▼
//	WAKE record (bus_wake_nudged) ─► push       nothing: the session's own
//	(Claude socket / Codex queue / Antigravity tmux)               hooks announce it — PreToolUse
//	   │ push failed → release the wake record  on the next tool call, the
//	   ▼                                        Stop check at turn end
//	mark busy (the notice starts a turn)
//
// The push and hook records track wake attempts separately from reads.
// A pushed inline batch is acknowledged only when UserPromptSubmit sees
// it. Socket and queue success do not prove the prompt was delivered.
// The hooks can still deliver rows from a swallowed push.
//
// Claude also arms an asyncRewake waiter (`flow inbox wait --rewake`): it
// nudges an idle session's mail nobody pushed or showed, and re-nudges
// ONCE per batch when a push is still unread and unshown after
// rewakeRenudgeAfter — the swallowed-push case on a fully idle session.

// wakeOffEnv disables automatic pushes and restores the Monitor fallback
// for sessions that support it.
const wakeOffEnv = "FLOW_NO_WAKE"

const (
	// wakeStaleBusy: a "busy" session with no hook activity this long is
	// treated as idle when the harness cannot say (an Esc-interrupt ends
	// the turn without a Stop hook in BOTH harnesses — verified live). A
	// false idle is harmless: both harnesses hold a pushed notice until
	// the running turn ends (Claude injects it after the running tool,
	// Codex runs it as the next turn).
	wakeStaleBusy = 2 * time.Minute
	// wakeBusyRecheck: hook silence after which a "busy" session is
	// cross-checked with the harness (tools longer than this are common;
	// the check is cheap: `claude agents --json` takes ~0.15s).
	wakeBusyRecheck = 30 * time.Second
	// wakePushTimeout bounds one push; wake never blocks the sender long.
	wakePushTimeout = 3 * time.Second
	// wakeCrossCheckTimeout bounds the Claude `claude agents` cross-check.
	wakeCrossCheckTimeout = 3 * time.Second
	// rewakeHookCommand is the asyncRewake hook command: the legacy
	// ~/.claude/settings.json entry (stripped by exact match) and, with
	// pluginCommand, the flow plugin's hooks.json entry. Stable.
	rewakeHookCommand = "flow inbox wait --rewake"
	rewakeMessage     = "flow bus:"
)

// rewakeGrace leaves young rows to the sender's immediate push; the
// fallback waiter only claims mail nobody announced for this long.
var rewakeGrace = 3 * time.Second

// rewakeRenudgeAfter: a pushed row still unread, and never shown by a
// hook, this long after its push is presumed swallowed; the waiter
// re-nudges it once. It matches wakeBusyRecheck, the earliest a pushed
// (so marked busy) but really idle session can be confirmed idle.
var rewakeRenudgeAfter = 30 * time.Second

// rewakePoll is how often a waiter checks the inbox.
const rewakePoll = time.Second

var rewakeExecutable = os.Executable // overridden by the waiter regression test

func wakeActive() bool { return os.Getenv(wakeOffEnv) == "" }

// wakeAdapterFor returns the task's harness push channel (nil when the
// harness has none). Tests replace it.
var wakeAdapterFor = func(t *flowdb.Task) harness.Waker {
	h, err := harnessForTask(t)
	if err != nil {
		return nil
	}
	if host := getTmuxHost(t); h.Name() == harness.NameAntigravity && host != nil {
		return agyTmuxWaker{slug: t.Slug, host: *host}
	}
	w, _ := h.(harness.Waker)
	return w
}

func wakeStateDir() string {
	root, err := flowRoot()
	if err != nil {
		return ""
	}
	return filepath.Join(root, "wake")
}

// wakeNotice is the count-only notice used by the opt-out and inbox wait.
func wakeNotice(pending int) string {
	return fmt.Sprintf("%s %d new message(s) in this session's flow inbox. Run `flow inbox pop` "+
		"in the foreground now (one-shot, never --wait), repeat until it says empty, and act on each.",
		harness.WakeMarker, pending)
}

const (
	wakeInlineEnv    = "FLOW_WAKE_INLINE"
	wakeInlineLimit  = 5
	wakeInlineKind   = " inline "
	wakeInlineHeader = harness.WakeMarker + wakeInlineKind
	explicitWakeKind = " explicit\n"
)

func inlineWakeEnabled() bool { return os.Getenv(wakeInlineEnv) != "off" }

// noAutoWakeTag opts a task out of being woken by plain mail.
const noAutoWakeTag = "bus:no-auto-wake"

func suppressesAutoWake(db *sql.DB, slug string) bool {
	tags, err := flowdb.GetTaskTags(db, slug)
	return err == nil && slices.Contains(tags, noAutoWakeTag)
}

// wakeBatch carries exactly the rows represented in the notice. The
// overflow count includes pending rows intentionally left in the inbox.
type wakeBatch struct {
	rows    []*flowdb.BusMessage
	pending int
	inline  bool
}

func newWakeBatch(rows []*flowdb.BusMessage, pending int) wakeBatch {
	// Preserve the hook's urgent-first ordering and FIFO within each group.
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Urgent && !rows[j].Urgent })
	return wakeBatch{rows: rows[:min(len(rows), wakeInlineLimit)], pending: max(len(rows), pending), inline: true}
}

func pendingWakeBatch(db *sql.DB, slug string) wakeBatch {
	if suppressesAutoWake(db, slug) {
		return wakeBatch{inline: true} // no automatic mail in a background kickoff
	}
	if inlineWakeEnabled() {
		if rows, err := flowdb.PendingForTask(db, slug); err == nil {
			return newWakeBatch(rows, len(rows))
		}
	}
	n, _ := flowdb.PendingCountForTask(db, slug)
	return wakeBatch{pending: n}
}

func (b wakeBatch) notice() string {
	if len(b.rows) == 0 {
		return wakeNotice(b.pending)
	}
	var out strings.Builder
	out.WriteString(wakeInlineHeader)
	for i, m := range b.rows {
		if i > 0 {
			out.WriteByte(' ')
		}
		out.WriteString(m.ID)
	}
	fmt.Fprintf(&out, "\n%d new message(s) delivered below. Act on the mail before proceeding.\n", len(b.rows))
	for _, m := range b.rows {
		fmt.Fprintf(&out, "\nmsg %s from %s", m.ID, busFrom(m))
		if m.Urgent {
			out.WriteString(" (URGENT)")
		}
		if m.ReplyTo != "" {
			fmt.Fprintf(&out, " (reply_to %s)", m.ReplyTo)
		}
		if len(m.Options) > 0 {
			fmt.Fprintf(&out, " (options: %q)", m.Options)
		}
		out.WriteByte('\n')
		// Prefix every line, including lines containing Markdown fences.
		body := strings.ReplaceAll(strings.ReplaceAll(m.Body, "\r\n", "\n"), "\r", "\\r")
		for _, line := range strings.Split(body, "\n") {
			fmt.Fprintf(&out, "> %s\n", line)
		}
		for _, a := range attachmentsJSON(m) {
			fmt.Fprintf(&out, "> Attachment: %q (%d bytes)\n", a.Path, a.Size)
		}
	}
	if more := b.pending - len(b.rows); more > 0 {
		fmt.Fprintf(&out, "\n+%d more: run flow inbox pop in the foreground until empty.\n", more)
	}
	return strings.TrimSpace(out.String())
}

// claimForHook keeps concurrent hook surfaces from announcing the same
// row. Overflow rows stay eligible for later delivery.
func (b wakeBatch) claimForHook(db *sql.DB, slug string) wakeBatch {
	ids := make([]string, 0, len(b.rows))
	for _, m := range b.rows {
		ids = append(ids, m.ID)
	}
	won, _ := flowdb.ClaimInlineSurfacedIDs(db, slug, ids)
	rows := make([]*flowdb.BusMessage, 0, len(won))
	for _, m := range b.rows {
		for _, id := range won {
			if m.ID == id {
				rows = append(rows, m)
				break
			}
		}
	}
	b.pending -= len(b.rows) - len(rows)
	b.rows = rows
	return b
}

func claimHookWake(db *sql.DB, slug string) wakeBatch {
	rows, _ := flowdb.PendingUnsurfacedInlineForTask(db, slug)
	if len(rows) == 0 {
		return wakeBatch{}
	}
	n, _ := flowdb.PendingCountForTask(db, slug)
	return newWakeBatch(rows, n).claimForHook(db, slug)
}

func (b wakeBatch) ack(db *sql.DB, slug, sessionID string) {
	c := (busSender{Assignee: busUser, TaskSlug: slug, SessionID: sessionID}).consumer("wake")
	for _, m := range b.rows {
		if _, err := flowdb.ClaimAcked(db, m, c); err != nil {
			return // still pending; another delivery can retry
		}
	}
}

// ackWakePrompt checks the recipient's own pending inbox and consumes
// only the IDs encoded in an inline notice's header. In particular, new
// arrivals between the push and the hook are left for subsequent hooks.
func ackWakePrompt(db *sql.DB, slug, sessionID, prompt string) {
	_, after, ok := strings.Cut(prompt, wakeInlineHeader)
	if !ok {
		return
	}
	header, _, ok := strings.Cut(after, "\n")
	ids := strings.Fields(header)
	if !ok || len(ids) == 0 || len(ids) > wakeInlineLimit {
		return
	}
	rows, _ := flowdb.PendingForTask(db, slug)
	batch := wakeBatch{}
	for _, m := range rows {
		for _, id := range ids {
			if m.ID == id {
				batch.rows = append(batch.rows, m)
				break
			}
		}
	}
	batch.ack(db, slug, sessionID)
}

// wakeResult is what wakeTask did for one inserted message.
type wakeResult struct {
	Slug   string
	Woke   bool
	Reason string // why it was only stored; or a push detail when Woke
}

func (r wakeResult) String() string {
	if r.Woke {
		if r.Reason != "" {
			return "woke " + r.Slug + " (" + r.Reason + ")"
		}
		return "woke " + r.Slug
	}
	return "stored: " + r.Reason
}

// wakeResults maps message id → outcome for this process, so the sending
// command can report it.
var wakeResults = map[string]wakeResult{}

func init() { flowdb.AfterInsert = afterBusInsert }

// wakeOutcome renders what happened to message id for the sender
// ("woke <slug>" | "stored: <reason>").
func wakeOutcome(id string) string {
	if r, ok := wakeResults[id]; ok {
		return r.String()
	}
	return "stored: delivered on its next activity or pop"
}

func afterBusInsert(db *sql.DB, m *flowdb.BusMessage) {
	if m.ToTaskSlug == "" {
		return // human mail never wakes a session
	}
	if m.Kind == "broadcast" || m.FYI {
		// FYIs remain unread for the next genuine wake; they must not start a
		// turn on their own.
		wakeResults[m.ID] = wakeResult{Slug: m.ToTaskSlug, Reason: "FYI stored for the next session activity"}
		return
	}
	wakeResults[m.ID] = wakeTask(db, m)
}

// wakeTask pushes a notice into slug's session if every gate passes.
// Never fails the caller; the result says what happened.
func wakeTask(db *sql.DB, m *flowdb.BusMessage) wakeResult {
	slug := m.ToTaskSlug
	r := wakeResult{Slug: slug}
	stored := func(why string) wakeResult { r.Reason = why; return r }
	if !wakeActive() {
		return stored("wake off (" + wakeOffEnv + ")")
	}
	t, err := flowdb.GetTask(db, slug)
	if err != nil || t == nil {
		return stored("no such task")
	}
	switch {
	case suppressesAutoWake(db, slug):
		return stored("automatic wake disabled for task")
	case t.ArchivedAt.Valid:
		return stored("task archived")
	case t.Status != "in-progress":
		return stored("task " + t.Status)
	case t.AutoRunStatus.Valid && t.AutoRunStatus.String == "running":
		return stored("auto run (its hooks deliver mail)")
	case !t.SessionID.Valid || t.SessionID.String == "":
		return stored("no session")
	}
	w := wakeAdapterFor(t)
	if w == nil {
		return stored("harness has no wake channel")
	}
	declined := func(why string) wakeResult {
		if _, ok := w.(agyTmuxWaker); ok {
			sender := busSender{Assignee: m.FromAssignee, TaskSlug: m.FromTaskSlug}
			logWakeAttempt(db, flowdb.WakeAttempt{
				At: time.Now(), Sender: sender.identity(), Recipient: slug, Outcome: "declined", Reason: why,
			})
		}
		return stored(why)
	}
	req := harness.WakeRequest{SessionID: t.SessionID.String, StateDir: wakeStateDir(), Timeout: wakePushTimeout}
	if !w.WakeLive(req) {
		return declined("no live push channel (a fallback waiter or its hooks deliver)")
	}
	const busyWhy = "session busy (its hooks deliver at the next tool call or turn end)"
	if !sessionIdleNow(db, slug, t.SessionID.String, w) {
		return declined(busyWhy)
	}
	won, err := flowdb.ClaimWakeNudge(db, slug, time.Time{}, false, time.Now())
	if err != nil {
		return stored("claim failed: " + err.Error())
	}
	if len(won) == 0 {
		return stored("already pushed to the session")
	}
	batch := pendingWakeBatch(db, slug)
	if batch.pending == 0 {
		return stored("already read")
	}
	req.Notice = batch.notice()
	detail, err := w.Wake(req)
	if err != nil {
		ids := make([]string, len(won))
		for i, m := range won {
			ids[i] = m.ID
		}
		_ = flowdb.ReleaseWakeNudge(db, slug, ids)
		return declined("push failed: " + err.Error())
	}
	if _, ok := w.(agyTmuxWaker); !ok {
		_ = flowdb.SetSessionState(db, slug, flowdb.SessionBusy, time.Now())
	}
	r.Woke, r.Reason = true, detail
	return r
}

// cmdWake is an explicit push, independent of inbox state and the
// automatic wake policy of the task.
func cmdWake(args []string) int {
	// "log" may also be an existing task slug for an explicit push.
	if len(args) > 0 && args[0] == "log" && (len(args) < 2 || !strings.HasPrefix(args[1], "--notice-file")) {
		return cmdWakeLog(args[1:])
	}
	fs := flagSet("wake")
	file := fs.String("notice-file", "", "file containing the notice to push")
	fs.Usage = func() { fmt.Fprintln(os.Stderr, "usage: flow wake <slug> --notice-file <file>") }
	var slug string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		slug, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if slug == "" || *file == "" || fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	if err := pushWakeFile(slug, *file); err != nil {
		fmt.Fprintf(os.Stderr, "error: flow wake: %v\n", err)
		return 1
	}
	return 0
}

func pushWakeFile(slug, path string) (resultErr error) {
	db, err := openBusDB()
	if err != nil {
		return err
	}
	defer db.Close()
	sender := currentBusSender()
	a := flowdb.WakeAttempt{At: time.Now(), Sender: sender.identity(), Recipient: slug}
	defer func() {
		a.Outcome, a.Reason = "pushed", "explicit notice file pushed"
		if resultErr != nil {
			a.Outcome, a.Reason = "failed", resultErr.Error()
		}
		logWakeAttempt(db, a)
	}()
	notice, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(notice)) == "" {
		return fmt.Errorf("notice file is empty")
	}
	task, err := ResolveTask(db, slug, false)
	if err != nil {
		return err
	}
	a.Recipient = task.Slug
	if task.Status != "in-progress" || task.SessionID.String == "" {
		return fmt.Errorf("task %q has no active session", task.Slug)
	}
	w := wakeAdapterFor(task)
	req := harness.WakeRequest{
		SessionID: task.SessionID.String,
		StateDir:  wakeStateDir(),
		Timeout:   wakePushTimeout,
		Notice:    harness.WakeMarker + explicitWakeKind + string(notice),
	}
	if w == nil || !w.WakeLive(req) {
		return fmt.Errorf("task %q has no live wake channel", task.Slug)
	}
	detail, err := w.Wake(req)
	if err != nil {
		return err
	}
	if _, ok := w.(agyTmuxWaker); !ok {
		_ = flowdb.SetSessionState(db, task.Slug, flowdb.SessionBusy, time.Now())
	}
	if detail != "" {
		fmt.Fprintln(os.Stderr, detail)
	}
	fmt.Printf("sent wake notice to %s\n", task.Slug)
	return nil
}

// sessionIdleNow decides busy vs idle from the hook-tracked state. A
// "busy" session whose hooks went quiet for wakeBusyRecheck is
// cross-checked with the harness when it can tell (Claude: `claude agents
// --json`), because an Esc-interrupt ends a Claude turn without a Stop
// hook; with no answer it counts as idle only once stale (wakeStaleBusy).
func sessionIdleNow(db *sql.DB, slug, sessionID string, w harness.Waker) bool {
	st, _ := flowdb.GetSessionState(db, slug)
	if st.State != flowdb.SessionBusy {
		return true
	}
	now := time.Now()
	quiet := now.Sub(st.LastActivity)
	if quiet < wakeBusyRecheck {
		return false
	}
	if tc, ok := w.(harness.TurnStateChecker); ok {
		if busy, known := tc.SessionBusy(sessionID, wakeCrossCheckTimeout); known {
			return !busy
		}
	}
	return quiet >= wakeStaleBusy
}

// recordClaudeEndpoint is the SessionStart side of the Claude socket push:
// store this session's socket, token and pid (only hook processes see
// them). Pruning drops records whose process is gone.
func recordClaudeEndpoint(sessionID string) {
	if sessionID == "" || os.Getenv(autoRunEnvVar) != "" {
		return
	}
	if !claudeHookProcess() {
		return // not a Claude Code hook process
	}
	dir := wakeStateDir()
	if dir == "" {
		return
	}
	_ = claude.RecordWakeEndpoint(dir, sessionID, os.Getenv)
	pruneClaudeEndpoints(dir)
}

func pruneClaudeEndpoints(dir string) {
	entries, err := os.ReadDir(filepath.Join(dir, "claude"))
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		p := filepath.Join(dir, "claude", name)
		switch {
		case strings.HasSuffix(name, ".waiter.pid"):
			raw, _ := os.ReadFile(p)
			if pid, _ := strconv.Atoi(strings.TrimSpace(string(raw))); !claude.ProcessAlive(pid) {
				_ = os.Remove(p)
			}
		case strings.HasSuffix(name, ".json"):
			sid := strings.TrimSuffix(name, ".json")
			w := claude.New().(harness.Waker)
			if !w.WakeLive(harness.WakeRequest{SessionID: sid, StateDir: dir}) {
				_ = os.Remove(p)
			}
		}
	}
}

// cmdInboxWait implements `flow inbox wait` — the NON-ACKING wait:
//
//	flow inbox wait [--timeout <s>]   block until mail no notice announced
//	                                  yet lands in this session's inbox,
//	                                  claim it, print the notice, exit 0
//	                                  (1 = timed out, 3 = task closed).
//	flow inbox wait --rewake          the Claude asyncRewake hook form
//	                                  (SessionStart + Stop): exits 2 with
//	                                  the notice on stderr, which wakes the
//	                                  idle session; 0 = nothing to do.
//
// Neither form consumes: the rows stay unread for `flow inbox pop`. The
// plain form prints into the caller's context, so it uses the HOOK
// record. The rewake form uses the WAKE record: it only fires while the
// session is idle (a busy session's hooks announce its mail), skips rows
// a hook already showed, nudges rows older than rewakeGrace that nobody
// pushed (the sender's socket push goes first), re-nudges once a push
// still unread after rewakeRenudgeAfter, and runs one waiter per session
// (pid lock). It exits quietly when wake is off, in an auto run, under a
// headless Claude (`claude -p`, Agent SDK), in an unbound
// or closed session, or when the Claude process is gone.
func cmdInboxWait(args []string) int {
	fs := flagSet("inbox wait")
	rewake := fs.Bool("rewake", false, "asyncRewake hook mode (exit 2 + notice on stderr)")
	timeout := fs.Int("timeout", 3600, "seconds to wait before giving up")
	src := hookSrcFlag(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *rewake {
		return rewakeWait(time.Duration(*timeout)*time.Second, *src)
	}
	db, err := openBusDB()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	defer db.Close()
	s := currentBusSender()
	if s.TaskSlug == "" {
		fmt.Fprintln(os.Stderr, "error: flow inbox wait needs a bound session")
		return 2
	}
	deadline := time.Now().Add(time.Duration(*timeout) * time.Second)
	for {
		if taskClosed(db, s.TaskSlug) {
			fmt.Printf("task %s is closed — stop waiting (exit 3)\n", s.TaskSlug)
			return popExitTaskClosed
		}
		if won, _ := flowdb.ClaimUnsurfaced(db, s.TaskSlug); len(won) > 0 {
			n, _ := flowdb.PendingCountForTask(db, s.TaskSlug)
			if n < len(won) {
				n = len(won)
			}
			fmt.Println(wakeNotice(n))
			return 0
		}
		if !time.Now().Before(deadline) {
			return 1
		}
		time.Sleep(rewakePoll)
	}
}

func taskClosed(db *sql.DB, slug string) bool {
	t, err := flowdb.GetTask(db, slug)
	return err != nil || t == nil || t.Status == "done" || t.ArchivedAt.Valid
}

func rewakeLockPath(sessionID string) string {
	return filepath.Join(wakeStateDir(), "claude", filepath.Base(sessionID)+".waiter.pid")
}

// headlessClaude reports whether this hook runs under a headless Claude
// process: `claude -p` (entrypoint sdk-cli) or an Agent SDK client
// (sdk-ts, sdk-py). Such a process waits for its async hooks before it
// exits, so an armed waiter would hold it for the hook's 24h timeout. An
// interactive session, `--bg` included, runs the TUI (entrypoint cli).
// Verified live: a bound non-auto `claude -p --resume` turn hung on the
// waiter; with this gate it exits in seconds.
func headlessClaude() bool {
	return strings.HasPrefix(os.Getenv("CLAUDE_CODE_ENTRYPOINT"), "sdk-")
}

func rewakeWait(timeout time.Duration, src string) int {
	executablePath, _ := rewakeExecutable()
	executable, _ := os.Stat(executablePath)
	p, _ := readHookPayload()
	if hookLoses("rewake", src, p) {
		return 0
	}
	if !wakeActive() || os.Getenv(autoRunEnvVar) != "" || headlessClaude() {
		return 0
	}
	sid := currentSessionID()
	if sid == "" || wakeStateDir() == "" {
		return 0
	}
	db, err := openBusDB()
	if err != nil {
		return 0
	}
	defer db.Close()
	t, err := flowdb.TaskBySessionID(db, sid)
	if err != nil || t == nil || isAutoRunSession(t) || suppressesAutoWake(db, t.Slug) {
		return 0
	}
	if t.Harness.Valid && t.Harness.String != "" && t.Harness.String != string(harness.NameClaude) {
		return 0
	}
	// One waiter per session: SessionStart and every Stop re-fire this
	// hook, and a live waiter already covers the session.
	lock := rewakeLockPath(sid)
	if raw, err := os.ReadFile(lock); err == nil {
		if pid, _ := strconv.Atoi(strings.TrimSpace(string(raw))); pid != os.Getpid() && claude.ProcessAlive(pid) {
			return 0
		}
	}
	if err := os.MkdirAll(filepath.Dir(lock), 0o700); err != nil {
		return 0
	}
	if err := os.WriteFile(lock, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return 0
	}
	defer func() {
		if raw, err := os.ReadFile(lock); err == nil && strings.TrimSpace(string(raw)) == strconv.Itoa(os.Getpid()) {
			_ = os.Remove(lock)
		}
	}()
	parent, _ := strconv.Atoi(os.Getenv("CLAUDE_PID"))
	// idle mirrors the sender's decision (sessionIdleNow), with the
	// harness cross-check of a quiet "busy" session throttled to one per
	// wakeBusyRecheck.
	var lastCheck time.Time
	idle := func(now time.Time) bool {
		st, _ := flowdb.GetSessionState(db, t.Slug)
		if st.State != flowdb.SessionBusy {
			return true
		}
		if now.Sub(st.LastActivity) < wakeBusyRecheck || now.Sub(lastCheck) < wakeBusyRecheck {
			return now.Sub(st.LastActivity) >= wakeStaleBusy
		}
		lastCheck = now
		w := wakeAdapterFor(t)
		if w == nil {
			return now.Sub(st.LastActivity) >= wakeStaleBusy
		}
		return sessionIdleNow(db, t.Slug, t.SessionID.String, w)
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if executable != nil {
			current, err := os.Stat(executablePath)
			if err != nil || !os.SameFile(executable, current) || !executable.ModTime().Equal(current.ModTime()) {
				return 0 // let the next hook arm a waiter from the new binary
			}
		}
		if taskClosed(db, t.Slug) || !wakeActive() || (parent > 0 && !claude.ProcessAlive(parent)) {
			return 0
		}
		now := time.Now()
		cutoff, renudge := now.Add(-rewakeGrace), now.Add(-rewakeRenudgeAfter)
		if flowdb.WakeDue(db, t.Slug, cutoff, renudge) && idle(now) {
			if suppressesAutoWake(db, t.Slug) {
				return 0 // the tag can be applied after the waiter starts
			}
			won, _ := flowdb.ClaimWakeNudge(db, t.Slug, cutoff, true, now)
			if len(won) == 0 {
				won, _ = flowdb.ClaimWakeRenudge(db, t.Slug, renudge)
			}
			if inlineWakeEnabled() {
				n, _ := flowdb.PendingCountForTask(db, t.Slug)
				batch := newWakeBatch(won, n).claimForHook(db, t.Slug)
				if len(batch.rows) > 0 {
					if _, err := fmt.Fprintln(os.Stderr, batch.notice()); err == nil {
						batch.ack(db, t.Slug, t.SessionID.String)
						_ = flowdb.SetSessionState(db, t.Slug, flowdb.SessionBusy, time.Now())
						return 2
					}
				}
				time.Sleep(rewakePoll)
				continue
			}
			// The exit-2 stderr IS the delivery: it lands in context without
			// passing UserPromptSubmit, so claim the hook side here or
			// PreToolUse/Stop would repeat it (an extra turn). Announce only
			// rows this waiter wins: a hook that raced in first already
			// showed the rest.
			var shown []string
			if len(won) > 0 {
				cand := make([]string, len(won))
				for i, m := range won {
					cand[i] = m.ID
				}
				shown, _ = flowdb.ClaimSurfacedIDs(db, t.Slug, cand)
			}
			if len(shown) > 0 {
				_ = flowdb.SetSessionState(db, t.Slug, flowdb.SessionBusy, time.Now())
				n, _ := flowdb.PendingCountForTask(db, t.Slug)
				if n < len(shown) {
					n = len(shown)
				}
				fmt.Fprintln(os.Stderr, wakeNotice(n))
				return 2
			}
		}
		time.Sleep(rewakePoll)
	}
	return 0
}

// doBackgroundResume resumes slug's session as a background agent with
// inject as its first input (`flow do <slug> --bg --with <inject>`).
// Tests replace it.
var doBackgroundResume = func(slug, inject string) int {
	args := []string{slug, "--bg"}
	if inject != "" {
		args = append(args, "--with", inject)
	}
	return cmdDo(args)
}

// wakeResumeClaimTTL is how long a --wake resume claim holds off other
// resumes of the same task (long enough for the resumed session's first
// hook to record a live pid; a stale claim from a crashed waker expires).
var wakeResumeClaimTTL = 2 * time.Minute

// claimWakeResume decides, under a flock, whether this caller resumes t:
// the session must be Down and no other wake may hold a fresh claim
// ($FLOW_ROOT/harness/wake-claims/<slug>). It returns the claim path, or
// "" and the reason. The last result indicates when delivery cannot proceed.
func claimWakeResume(db *sql.DB, t *flowdb.Task) (string, string, bool) {
	dir := filepath.Join(harnessStateDir(), "wake-claims")
	unlock, err := lockFile(filepath.Join(dir, ".lock"))
	if err != nil {
		return "", "wake: not resumed (claim lock: " + err.Error() + ")", true
	}
	defer unlock()
	claim := filepath.Join(dir, t.Slug)
	if fi, err := os.Stat(claim); err == nil && time.Since(fi.ModTime()) < wakeResumeClaimTTL {
		return "", "wake: not resumed (another wake is already resuming " + t.Slug + ")", false
	}
	current, err := flowdb.GetTask(db, t.Slug)
	if err != nil || current == nil || current.Status != "in-progress" || current.ArchivedAt.Valid {
		return "", "wake: not resumed (task is no longer active)", true
	}
	*t = *current
	// A previous harness event can still name the old pid when the new
	// auto supervisor has started but its first hook hasn't landed yet.
	if t.AutoRunStatus.String == "running" && t.AutoRunPID.Valid && processAlive(int(t.AutoRunPID.Int64)) {
		return "", "wake: not resumed (auto run is active)", false
	}
	st := evalTaskHarnessState(db, t, time.Now())
	if st.State == StateBacklog {
		return "", "wake: not resumed (task has no session)", true
	}
	if st.State != StateDown {
		return "", "wake: not resumed (session is " + st.State + "; the normal wake path delivers)", false
	}
	if err := os.WriteFile(claim, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		return "", "wake: not resumed (claim: " + err.Error() + ")", true
	}
	now := time.Now()
	_ = os.Chtimes(claim, now, now)
	return claim, "", false
}
