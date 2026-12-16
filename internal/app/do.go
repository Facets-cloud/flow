package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"flow/internal/flowdb"
	"flow/internal/harness"
	"flow/internal/spawner"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// loadInjectionText resolves --with / --with-file into the text that
// will be injected as the session's first user message. For
// --with-file we don't embed the file's contents — we synthesize a
// "read instructions at <abs-path>" prompt and let the session use its
// Read tool. That keeps the shell-quoted blob short regardless of file
// size and lets the receiving model reason about the file directly.
func loadInjectionText(fs *flag.FlagSet, withInstr, withFile string) (string, int) {
	passedWith, passedWithFile := false, false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "with":
			passedWith = true
		case "with-file":
			passedWithFile = true
		}
	})
	if !passedWith && !passedWithFile {
		return "", 0
	}
	if passedWith && passedWithFile {
		fmt.Fprintln(os.Stderr, "error: --with and --with-file are mutually exclusive")
		return "", 2
	}
	if passedWith {
		text := strings.TrimSpace(withInstr)
		if text == "" {
			fmt.Fprintln(os.Stderr, "error: --with instruction is empty")
			return "", 2
		}
		return text, 0
	}
	if _, err := os.Stat(withFile); err != nil {
		fmt.Fprintf(os.Stderr, "error: --with-file: %v\n", err)
		return "", 1
	}
	abs, err := filepath.Abs(withFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: --with-file: %v\n", err)
		return "", 1
	}
	return "read instructions at " + abs, 0
}

// openConcurrentDB opens flow.db for `flow do`'s bootstrap transaction:
// busy_timeout(30000) on every pooled connection, and `_txlock=immediate`
// so BEGIN takes the RESERVED lock up front and two concurrent `flow do`
// transactions serialize at tx.Begin() instead of racing to the first
// write. One open: the schema step is part of it (flowdb.OpenDBImmediate).
func openConcurrentDB(path string) (*sql.DB, error) {
	return flowdb.OpenDBImmediate(path)
}

// cmdDo flips a task to in-progress, bootstraps a Claude session if
// needed (race-free via atomic UPDATE ... WHERE session_id IS ?), and
// spawns an iTerm tab to resume it. See spec §6 for the full protocol.
func cmdDo(args []string) int {
	return doTask(args, false)
}

func doTask(args []string, wakeOnly bool) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "error: do requires a task ref")
		return 2
	}
	fs := flagSet("do")
	fresh := fs.Bool("fresh", false, "discard existing session and re-bootstrap")
	harnessName := fs.String("harness", "", "harness for a new task session (one of: "+registeredHarnessNames()+"); with --fresh, re-pins a started task to this harness")
	dangerSkip := fs.Bool("dangerously-skip-permissions", false, "skip per-tool approval prompts in the spawned harness")
	force := fs.Bool("force", false, "open even if the task's harness session is already running elsewhere")
	here := fs.Bool("here", false, "bind THIS harness session to the task (no new tab); requires a supported harness session")
	auto := fs.Bool("auto", false, "run headlessly in the background (no tab, no human); the session self-completes via `flow done`. Implies --dangerously-skip-permissions")
	bgFlag := fs.Bool("bg", false, "spawn or resume in the background (native for Claude and prx, tmux for Codex and Antigravity); same as $FLOW_TERM=bg")
	withInstr := fs.String("with", "", "inject `<instruction>` as the first user message after the bootstrap/resume")
	withFile := fs.String("with-file", "", "inject 'read instructions at <path>' (mutually exclusive with --with)")
	model, effort := modelFlags(fs)
	// Two-pass parse so the slug positional may appear before OR after
	// the flags: first absorb any leading flags, then take the next
	// non-flag as the slug, then absorb any trailing flags.
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "error: do requires a task ref")
		return 2
	}
	query := fs.Arg(0)
	if err := fs.Parse(fs.Args()[1:]); err != nil {
		return 2
	}
	// Anything left is a second positional or a `-- <args>` passthrough.
	// flow do forwards nothing to the harness, so refuse instead of
	// silently dropping it (`-- --bg` used to open a foreground tab).
	if rc := rejectLeftoverArgs("do", fs.Args()); rc != 0 {
		return rc
	}

	injectionText, rc := loadInjectionText(fs, *withInstr, *withFile)
	if rc != 0 {
		return rc
	}
	if injectionText != "" && *here {
		fmt.Fprintln(os.Stderr, "error: --with/--with-file cannot be used with --here (no session is spawned to inject into)")
		return 2
	}
	if *harnessName != "" && *here {
		fmt.Fprintln(os.Stderr, "error: --harness cannot be used with --here (the current session's harness is already fixed)")
		return 2
	}

	if *auto && *here {
		fmt.Fprintln(os.Stderr, "error: --auto cannot be used with --here (--auto launches its own detached session; --here binds the current one)")
		return 2
	}
	if *bgFlag && *auto {
		fmt.Fprintln(os.Stderr, "error: --bg cannot be combined with --auto (both spawn their own session; pick one)")
		return 2
	}
	if *bgFlag && *here {
		fmt.Fprintln(os.Stderr, "error: --bg cannot be used with --here (--bg launches a background session; --here binds the current one)")
		return 2
	}
	if *here && rejectModelWithHere(*model, *effort) {
		return 2
	}
	// --auto + --with IS allowed: the instruction is forwarded to the
	// detached supervisor and appended (behind withMarker) to the
	// autonomous prompt — useful for one-off directives on a scheduled
	// playbook run or an unattended task.
	// --auto runs headlessly with no human to approve tool calls, so it
	// implies --dangerously-skip-permissions.
	if *auto {
		*dangerSkip = true
	}

	if *here {
		return cmdDoHere(query, *force)
	}

	dbPath, err := flowDBPath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	db, err := openConcurrentDB(dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	defer db.Close()

	task, rc := findTask(db, query)
	if rc != 0 {
		return rc
	}

	// Live-session guard: if this task's session_id is already running
	// in another claude process (e.g., the user has a tab open for it),
	// try to focus that tab. If the focus succeeds, exit 0 — the user
	// gets switched to the existing tab. If the focus path can't find
	// the tab (different terminal app, different zellij session, etc.)
	// or itself errors, fall back to refusing the spawn so the user
	// knows to switch manually or pass --force. The ps check is
	// best-effort: ps failures fall through silently rather than block.
	//
	// Duplicate detection: if more than one claude process is running
	// the same session UUID (possible via prior --force, or a manual
	// `claude --resume <uuid>` in another tab), warn before focusing.
	// Both processes write to the same session jsonl and can race —
	// the user almost certainly wants to know.
	// Pick the harness for this spawn. If the task has been opened
	// before, task.harness is set and binding; otherwise detect from
	// the current process's ambient harness env (so `flow do` from
	// inside codex picks codex), falling back to claude.
	h, repin, err := harnessForExplicitSpawn(task, *harnessName, *fresh)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	bg := *bgFlag || (!wakeOnly && spawner.IsBackground())
	tmuxBG := bg && usesTmuxHost(h)
	if usesTmuxHost(h) || getTmuxHost(task) != nil {
		unlock, err := lockFile(filepath.Join(harnessStateDir(), "launch-locks", task.Slug+".lock"))
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: lock task launch: %v\n", err)
			return 1
		}
		defer unlock()
		task, err = flowdb.GetTask(db, task.Slug)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: re-read task: %v\n", err)
			return 1
		}
		h, repin, err = harnessForExplicitSpawn(task, *harnessName, *fresh)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		tmuxBG = bg && usesTmuxHost(h)
		if host := getTmuxHost(task); host != nil && host.alive() {
			if bg && !*auto {
				fmt.Printf("Already in background: %s (session %s)\n", task.Slug, host.Thread)
				return 0
			}
			if *auto {
				fmt.Fprintf(os.Stderr, "error: task %q is already hosted in tmux\n", task.Slug)
				return 1
			}
			var project *flowdb.Project
			if task.ProjectSlug.Valid {
				project, _ = flowdb.GetProject(db, task.ProjectSlug.String)
			}
			if err := attachTmuxHost(project, task, host); err != nil {
				fmt.Fprintf(os.Stderr, "error: attach to %s: %v\n", task.Slug, err)
				return 1
			}
			return 0
		}
	}
	if repin {
		warnOldSessionStillLive(task)
	}
	// --model/--effort: refuse what h can't honour now, before any guard.
	// The flag values are stored only once a launch proceeds (inside the
	// allocation tx below, or in cmdDoBackground), so resumes and wakes
	// keep the same model but a refused command changes nothing.
	if rc := checkModelFlags(task, h, *model, *effort); rc != 0 {
		return rc
	}
	// A task can be bound to the thread that is running this very flow
	// command (for example after `flow do --here`). Starting `codex resume`
	// for that thread opens a second writer and Codex rejects it during TUI
	// bootstrap. `ps` cannot reliably see the host-owned Codex process, so
	// detect this direct identity match before the best-effort live-process
	// guard below. --fresh is the explicit escape hatch for a new thread.
	ambient := ambientHarness()
	if !*fresh && task.SessionID.Valid && task.SessionID.String != "" &&
		ambient != nil && ambient.Name() == h.Name() &&
		strings.EqualFold(task.SessionID.String, currentSessionID()) {
		fmt.Printf("Already open: %s — this is the current session\n", task.Slug)
		return 0
	}

	// Background-agent mode (--bg or $FLOW_TERM=bg): spawn a terminal-free
	// background session via the harness's BackgroundLauncher instead of
	// opening a tab. Checked BEFORE the spawn machinery (parallel to the
	// --auto branch). bg can't combine with --auto (different spawn
	// shapes) or --here (binds the current session, no spawn).
	if bg && *auto {
		fmt.Fprintln(os.Stderr, "error: $FLOW_TERM=bg cannot be combined with --auto (both spawn their own session; pick one)")
		return 2
	}
	if bg && !tmuxBG {
		return cmdDoBackground(db, task, h, bgLaunch{
			fresh: *fresh, repin: repin, explicitHarness: *harnessName != "", skipPerms: *dangerSkip, inject: injectionText,
			model: *model, effort: *effort,
		})
	}

	var hostCwd string
	var hostTrustOpts harness.LaunchOpts
	var hostPrompt string
	if tmuxBG {
		if _, err := runHostTmux(tmuxSocket(), "list-sessions"); errors.Is(err, exec.ErrNotFound) {
			fmt.Fprintln(os.Stderr, "error: tmux is not installed; install tmux to use --bg with "+string(h.Name()))
			return 1
		}
		if task.SessionID.Valid && !*fresh {
			live, err := h.LiveSessionIDs()
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: verify %s session is down: %v\n", h.Name(), err)
				return 1
			}
			if live[strings.ToLower(task.SessionID.String)] > 0 {
				fmt.Fprintf(os.Stderr, "error: task %q already has a live %s session; close its tab before hosting it\n", task.Slug, h.Name())
				return 1
			}
		}
		hostCwd = task.WorkDir
		if task.SessionID.Valid && !*fresh {
			hostCwd, _ = resumeTarget(h, task, task.SessionID.String)
		}
		applyWorkspaceTrust(h, hostCwd, &hostTrustOpts)
		if h.Name() == harness.NameCodex {
			if err := checkCodexBgTrust(hostCwd, hostTrustOpts); err != nil {
				fmt.Fprintf(os.Stderr, "error: Codex background trust for %s: %v\n", hostCwd, err)
				return 1
			}
		}
		if !task.SessionID.Valid || *fresh {
			playbookSlug, first := bgPlaybookContext(db, task)
			hostPrompt = buildBootstrapPromptForKindV2(task.Slug, task.Kind, playbookSlug, first)
		} else {
			hostPrompt = buildBgResumeKickoff(task.Slug, pendingWakeBatch(db, task.Slug))
		}
		if injectionText != "" {
			hostPrompt = strings.TrimSpace(hostPrompt + "\n\n" + injectionText)
		}
	}

	// The focus-an-existing-tab behavior only makes sense for the
	// interactive path. For --auto there is no tab to focus; the
	// equivalent "already in flight" guard is the auto_run_status check
	// below, so skip this block entirely when *auto.
	if !tmuxBG && !*force && !*auto && task.SessionID.Valid && task.SessionID.String != "" {
		if live, err := h.LiveSessionIDs(); err == nil {
			if n := live[strings.ToLower(task.SessionID.String)]; n > 0 {
				if n > 1 {
					fmt.Fprintf(os.Stderr,
						"warning: %d %s processes are running session %s — both write to the same transcript and may race; close duplicates if unintended\n",
						n, h.Binary(), task.SessionID.String)
				}
				focused, ferr := spawner.FocusSession(task.SessionID.String, h.Binary())
				if focused {
					fmt.Printf("Already open: %s — switched to existing tab\n", task.Slug)
					return 0
				}
				if ferr != nil {
					fmt.Fprintf(os.Stderr, "warning: focus attempt failed: %v\n", ferr)
				}
				fmt.Fprintf(os.Stderr,
					"error: task %q has a live %s session (%s) running elsewhere — switch to that tab, or pass --force to open another\n",
					task.Slug, h.Binary(), task.SessionID.String)
				return 1
			}
		}
	}

	// Auto "already in flight" guard: refuse a second --auto launch while a
	// prior autonomous run is still running (reconciling a dead supervisor
	// to 'dead' first). --force overrides — it abandons tracking of the
	// prior run and launches a fresh supervisor.
	if *auto && !*force {
		reconcileAutoRun(db, task)
		if task.AutoRunStatus.Valid && task.AutoRunStatus.String == "running" {
			fmt.Fprintf(os.Stderr,
				"error: task %q already has an autonomous run in progress (pid %d) — wait for it to finish, or pass --force to launch another\n",
				task.Slug, task.AutoRunPID.Int64)
			return 1
		}
	}

	// Mint a new session id BEFORE the write transaction. A probing harness
	// (codex) runs a real `codex exec` to mint it; holding flow.db's write
	// lock across that made every hook that calls flow wait out
	// busy_timeout (minutes per spawn, #75). The tx below re-checks whether
	// a bootstrap is still needed and only then uses this id (a concurrent
	// bind just leaves an unused thread behind).
	preMinted := ""
	if (!task.SessionID.Valid || task.SessionID.String == "" || *fresh) &&
		(task.Status != "done" || injectionText != "") {
		mintOpts := harness.LaunchOpts{Model: task.Model.String, Effort: task.Effort.String, TrustDir: hostTrustOpts.TrustDir}
		if *model != "" {
			mintOpts.Model = *model
		}
		if *effort != "" {
			mintOpts.Effort = *effort
		}
		id, err := h.NewSessionID(task.WorkDir, mintOpts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: allocate session id: %v\n", err)
			return 1
		}
		preMinted = id
	}

	// Step 2: atomic status flip inside a transaction. Captures preSessionID
	// and other fields for later steps. Per spec §6 this commit is the
	// durability boundary — even if bootstrap or iTerm spawn fails below,
	// the task is already in 'in-progress'.
	doBeforeTxHook(task.Slug)
	tx, err := db.Begin()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: begin tx: %v\n", err)
		return 1
	}
	// If we don't commit by the end, rollback.
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	// Re-read inside the tx so we see the freshest status.
	var curStatus string
	var archivedAt sql.NullString
	if err := tx.QueryRow(`SELECT status, archived_at FROM tasks WHERE slug = ?`, task.Slug).Scan(&curStatus, &archivedAt); err != nil {
		fmt.Fprintf(os.Stderr, "error: re-read task: %v\n", err)
		return 1
	}
	if wakeOnly && (curStatus != "in-progress" || archivedAt.Valid) {
		fmt.Fprintf(os.Stderr, "error: task %q is no longer active\n", task.Slug)
		return 1
	}
	if curStatus == "done" {
		if injectionText == "" {
			fmt.Fprintf(os.Stderr,
				"error: task %q is done; edit its status back to backlog or in-progress to reopen it\n",
				task.Slug)
			return 1
		}
		fmt.Fprintf(os.Stderr, "--with on done task %q: reopening as in-progress\n", task.Slug)
	}

	// Decide bootstrap vs resume based on the row we re-read inside the tx.
	// Fresh bootstrap means: either the task has no session_id, or --fresh
	// was passed. In both cases we allocate a new UUID here and claim it
	// in the DB via the status-flip UPDATE below — so the jsonl file claude
	// writes is identified deterministically by us, not scraped afterwards.
	// The launch proceeds from here, so store the --model/--effort flags
	// now, then read model/effort back in this tx: the probe below and the
	// launch (from the re-select) both use this one snapshot.
	if err := storeModelFlags(tx, task, *model, *effort); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	var curSessionID, curHarness, curSessionStarted sql.NullString
	if err := tx.QueryRow(`SELECT session_id, harness, session_started, model, effort FROM tasks WHERE slug=?`, task.Slug).
		Scan(&curSessionID, &curHarness, &curSessionStarted, &task.Model, &task.Effort); err != nil {
		fmt.Fprintf(os.Stderr, "error: re-read session_id: %v\n", err)
		return 1
	}
	if tmuxBG && (curSessionID != task.SessionID || curHarness != task.Harness) {
		fmt.Fprintln(os.Stderr, "error: the task binding changed during background launch; retry")
		return 1
	}
	// Another command may have stored model/effort after checkModelFlags.
	if err := harness.CheckModelOpts(h, task.Model.String, task.Effort.String); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 2
	}
	needsBootstrap := !curSessionID.Valid || *fresh
	// The adapter (h) was chosen from the snapshot taken before this tx;
	// another command may have re-pinned the task since. Check it against
	// the row read here, on every path: a bootstrap commits h's session
	// under the pin, and a resume hands the row's session to h. An explicit
	// --harness on a bootstrap overwrites a differing pin (a re-pin);
	// anything else with a pin that changed under us is refused.
	{
		rowPin := curHarness.String
		if rowPin == "" && curSessionID.Valid {
			rowPin = string(harness.NameClaude) // NULL pin on a bootstrapped row
		}
		repin = false
		if rowPin != "" && rowPin != string(h.Name()) {
			if !needsBootstrap || *harnessName == "" {
				fmt.Fprintf(os.Stderr,
					"error: task %q's harness changed to %s while flow do was starting; re-run it (pass --harness <h> --fresh to re-pin)\n",
					task.Slug, rowPin)
				return 1
			}
			repin = true
		}
	}
	var sessionID string
	if needsBootstrap && preMinted != "" {
		sessionID = preMinted
	} else if needsBootstrap {
		// Rare: a concurrent command cleared the session after the
		// pre-mint check. Mint here (the codex probe runs on the task's
		// model too).
		var mintOpts harness.LaunchOpts
		applyTaskModel(task, &mintOpts)
		id, err := h.NewSessionID(task.WorkDir, mintOpts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: allocate session id: %v\n", err)
			return 1
		}
		sessionID = id
	} else {
		sessionID = curSessionID.String
	}

	now := flowdb.NowISO()
	// 'done' is reachable here only via the --with auto-reopen path above.
	const statusFilter = "status IN ('backlog','in-progress','done')"
	if needsBootstrap {
		// Persist the harness name alongside session_id so future
		// `flow do` invocations read the same adapter — even if
		// they're issued from a different ambient harness or no
		// harness at all.
		//
		// COALESCE on the harness column: write only when currently
		// NULL/empty. The column is "set once on first bind"
		// (per the doc comment in flowdb/db.go) — the bootstrap
		// path should never silently overwrite a pre-existing pin.
		// `flow do --here --force` is the explicit lane for harness
		// switches and writes the column unconditionally there.
		//
		// Note on cwd: bootstrap spawns the new tab with
		// cwd=task.WorkDir, so the harness writes its transcript
		// under that encoded path. The "session_id is bound to
		// work_dir" invariant holds by construction here — no
		// extra column needed; future resumes spawn at work_dir
		// and the transcript will be found.
		// A --fresh that replaces a session keeps the old one in the
		// task's session history (re-pins included), so its transcript
		// stays findable via `flow show task --json`.
		if curSessionID.Valid && curSessionID.String != "" {
			if err := flowdb.RecordPriorSession(tx, task.Slug, curHarness.String,
				curSessionID.String, curSessionStarted.String, priorSessionReason(repin)); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
		}
		// A re-pin (`--harness <other> --fresh`) is the one explicit lane
		// that overwrites the pinned harness here.
		harnessSQL := `harness = CASE WHEN harness IS NULL OR harness = '' THEN ? ELSE harness END`
		if repin {
			harnessSQL = `harness = ?`
		}
		if _, err := tx.Exec(
			`UPDATE tasks SET status='in-progress',
			 status_changed_at = CASE WHEN status != 'in-progress' THEN ? ELSE status_changed_at END,
			 session_id=?, session_started=?, session_host=NULL,
			 `+harnessSQL+`,
			 updated_at=?
			 WHERE slug=? AND `+statusFilter,
			now, sessionID, now, string(h.Name()), now, task.Slug,
		); err != nil {
			fmt.Fprintf(os.Stderr, "error: flip status: %v\n", err)
			return 1
		}
	} else {
		if _, err := tx.Exec(
			`UPDATE tasks SET status='in-progress',
			 status_changed_at = CASE WHEN status != 'in-progress' THEN ? ELSE status_changed_at END,
			 updated_at=?
			 WHERE slug=? AND `+statusFilter,
			now, now, task.Slug,
		); err != nil {
			fmt.Fprintf(os.Stderr, "error: flip status: %v\n", err)
			return 1
		}
	}
	// Re-select to capture the canonical view.
	row := tx.QueryRow(`SELECT `+flowdb.TaskCols+` FROM tasks WHERE slug = ?`, task.Slug)
	fresh2, err := flowdb.ScanTask(row)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: re-select task: %v\n", err)
		return 1
	}
	task = fresh2
	var startedHost *tmuxHost
	if tmuxBG {
		opts := hostTrustOpts
		opts.SkipPermissions = *dangerSkip
		applyTaskModel(task, &opts)
		var command string
		if needsBootstrap {
			command = h.LaunchCmd(sessionID, hostPrompt, opts)
		} else {
			opts.Inject = hostPrompt
			command = h.ResumeCmd(sessionID, opts)
		}
		startedHost, err = startTmuxHost(task, hostCwd, command)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: start background pane: %v\n", err)
			return 1
		}
		defer func() {
			if !committed && startedHost.alive() {
				_, _ = runHostTmux(startedHost.Socket, "kill-session", "-t", startedHost.Session)
			}
		}()
		record, err := json.Marshal(startedHost)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: encode background host: %v\n", err)
			return 1
		}
		if _, err := tx.Exec("UPDATE tasks SET session_host=?, session_last_resumed=CASE WHEN ? THEN session_last_resumed ELSE ? END WHERE slug=?",
			string(record), needsBootstrap, now, task.Slug); err != nil {
			fmt.Fprintf(os.Stderr, "error: record background host: %v\n", err)
			return 1
		}
	} else if task.SessionHost.Valid {
		if _, err := tx.Exec("UPDATE tasks SET session_host=NULL WHERE slug=?", task.Slug); err != nil {
			fmt.Fprintf(os.Stderr, "error: clear background host: %v\n", err)
			return 1
		}
	}
	if err := tx.Commit(); err != nil {
		fmt.Fprintf(os.Stderr, "error: commit: %v\n", err)
		return 1
	}
	committed = true

	if *fresh && curSessionID.Valid {
		printFreshReplaced(task.Slug, curHarness.String, curSessionID.String, string(h.Name()), repin)
	}

	if startedHost != nil {
		bumpWorkdirUsed(db, task.WorkDir)
		fmt.Printf("Hosted %s in background (tmux %s · session %s)\n", task.Slug, startedHost.Socket, sessionID)
		return 0
	}

	// --auto: instead of spawning an interactive tab, launch a detached
	// headless supervisor that runs claude to completion in the
	// background. The status flip above already committed (in-progress +
	// session_id), so we only need to start the supervisor and record the
	// run bookkeeping.
	if *auto {
		root, err := flowRoot()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		if task.WorkDir == "" {
			fmt.Fprintf(os.Stderr, "error: task %q has no work_dir\n", task.Slug)
			return 1
		}
		pid, logPath, err := launchAutoRun(task, root, injectionText)
		if err != nil {
			// Launch failed before claude could write its jsonl. Mirror the
			// spawn-failure recovery: undo a fresh bootstrap's pre-allocated
			// session + status flip so the next attempt retries cleanly.
			if needsBootstrap {
				if _, undoErr := db.Exec(
					`UPDATE tasks SET session_id=NULL, session_started=NULL,
						status='backlog', status_changed_at=NULL, updated_at=?
					 WHERE slug=? AND session_id=?`,
					flowdb.NowISO(), task.Slug, sessionID,
				); undoErr != nil {
					fmt.Fprintf(os.Stderr, "warning: rollback after auto-launch failure: %v\n", undoErr)
				}
			}
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		if err := recordAutoRunLaunched(db, task.Slug, pid, logPath); err != nil {
			fmt.Fprintf(os.Stderr, "warning: record auto run: %v\n", err)
		}
		if _, err := db.Exec(`UPDATE workdirs SET last_used_at = ? WHERE path = ?`, flowdb.NowISO(), task.WorkDir); err != nil {
			fmt.Fprintf(os.Stderr, "warning: bump workdir last_used_at: %v\n", err)
		}
		fmt.Printf("Launched autonomous run for %s (pid %d)\n  log: %s\n", task.Slug, pid, logPath)
		printParentListenerReminder(db, task)
		return 0
	}

	// Look up project (may be nil).
	var project *flowdb.Project
	if task.ProjectSlug.Valid {
		p, err := flowdb.GetProject(db, task.ProjectSlug.String)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			fmt.Fprintf(os.Stderr, "error: get project: %v\n", err)
			return 1
		}
		project = p
	}

	if task.WorkDir == "" {
		fmt.Fprintf(os.Stderr, "error: task %q has no work_dir\n", task.Slug)
		return 1
	}
	// A new session starts in work_dir. An existing one is resumed from
	// wherever its transcript is keyed, which is work_dir unless the
	// session was bound from another directory (GH #59).
	cwd, sessionOnDisk := task.WorkDir, false
	if !needsBootstrap {
		cwd, sessionOnDisk = resumeTarget(h, task, sessionID)
	}

	// Spawn the tab via the active harness adapter.
	//
	// The skill on disk (e.g. ~/.claude/skills/flow/SKILL.md for the
	// claude harness) is whatever was last installed via
	// `flow skill install` / `flow skill update`. To refresh it after
	// upgrading flow, the user runs `flow skill update` manually.
	var command string
	launchOpts := harness.LaunchOpts{
		SkipPermissions: *dangerSkip,
		Inject:          injectionText,
	}
	applyTaskModel(task, &launchOpts)
	applyWorkspaceTrust(h, cwd, &launchOpts)
	// bootstrapCmd builds the first-start command. For pre-allocating
	// harnesses (claude), PrepareSpawn already minted the sessionID and
	// the status flip above committed it, so the harness can embed it in
	// the spawn command (e.g. `--session-id <uuid>`) for deterministic
	// transcript paths. For self-allocating harnesses sessionID will be
	// empty — the SessionStart hook completes the binding later. A closure
	// because the no-terminal handoff needs it again for a session that
	// was reserved but never started.
	bootstrapCmd := func() string {
		playbookSlug := ""
		isFirstRun := false
		if task.PlaybookSlug.Valid {
			playbookSlug = task.PlaybookSlug.String
			// First run = this is the only non-archived run-task for the
			// playbook. The current run row was just inserted by
			// cmdRunPlaybook, so a count of 1 means no prior runs exist.
			var runCount int
			if err := db.QueryRow(
				`SELECT COUNT(*) FROM tasks WHERE playbook_slug = ? AND kind = 'playbook_run' AND archived_at IS NULL`,
				playbookSlug,
			).Scan(&runCount); err != nil {
				fmt.Fprintf(os.Stderr, "warning: count playbook runs: %v\n", err)
			}
			isFirstRun = runCount <= 1
		}
		prompt := buildBootstrapPromptForKindV2(task.Slug, task.Kind, playbookSlug, isFirstRun)
		return h.LaunchCmd(sessionID, prompt, launchOpts)
	}
	if needsBootstrap {
		command = bootstrapCmd()
	} else {
		// Resume path: the UUID we already have in the DB is what the
		// harness used when it first wrote its transcript.
		command = h.ResumeCmd(sessionID, launchOpts)
	}
	// Env propagation. Flow never injects harness-specific env vars
	// (the harness exports its own session id env; flow only reads
	// it). The one exception is $FLOW_ROOT — flow's own data root —
	// which the spawned session needs to read the same flow.db / kb
	// / briefs as the parent process.
	var spawnEnv map[string]string
	if root := os.Getenv("FLOW_ROOT"); root != "" {
		spawnEnv = map[string]string{"FLOW_ROOT": root}
	}
	// The project's terminal group (Rex session) decides where the tab
	// opens; floating tasks and ungrouped projects open where flow ran.
	group := ""
	if project != nil && project.TerminalGroup.Valid {
		group = project.TerminalGroup.String
	}
	handedOff := false
	if err := spawner.SpawnTabIn(group, buildTabTitle(project, task), cwd, command, spawnEnv); err != nil {
		if errors.Is(err, spawner.ErrNoTerminal) {
			// No supported terminal on this host (Linux outside
			// tmux/zellij/kitty). Not a failure: the binding above
			// stands — the printed command carries the same session
			// id, so running it by hand lands in a bound session via
			// the SessionStart hook. Rolling back would orphan that id.
			//
			// A session reserved by an earlier handoff but never started
			// has no transcript yet; `--resume` would be refused, so hand
			// out the bootstrap command (same id) again.
			if !needsBootstrap && !sessionOnDisk {
				command = bootstrapCmd()
			}
			printNoTerminalHandoff(task.Slug, cwd, command, spawnEnv)
			handedOff = true
		} else {
			if needsBootstrap {
				// Spawn failed before claude could write its jsonl. Undo
				// both the session_id pre-allocation AND the status flip
				// so the next `flow do` retries bootstrap fresh. The
				// session-id invariant (in-progress requires session_id)
				// makes "preserve status, drop session_id" illegal —
				// rolling status back to backlog is the only consistent
				// recovery. The user's next `flow do` will flip fresh.
				//
				// The WHERE clause guards against a concurrent `flow do`
				// having mutated session_id between commit and now —
				// only roll back if we still own the session.
				if _, undoErr := db.Exec(
					`UPDATE tasks SET
						session_id        = NULL,
						session_started   = NULL,
						status            = 'backlog',
						status_changed_at = NULL,
						updated_at        = ?
					 WHERE slug=? AND session_id=?`,
					flowdb.NowISO(), task.Slug, sessionID,
				); undoErr != nil {
					fmt.Fprintf(os.Stderr, "warning: rollback pre-allocated session after spawn failure: %v\n", undoErr)
				}
			}
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
	}

	// Post-spawn bookkeeping, outside the main tx.
	now2 := flowdb.NowISO()
	if !needsBootstrap {
		if _, err := db.Exec(
			`UPDATE tasks SET session_last_resumed = ? WHERE slug = ?`,
			now2, task.Slug,
		); err != nil {
			fmt.Fprintf(os.Stderr, "error: record resume: %v\n", err)
			return 1
		}
	}
	if _, err := db.Exec(
		`UPDATE workdirs SET last_used_at = ? WHERE path = ?`,
		now2, task.WorkDir,
	); err != nil {
		fmt.Fprintf(os.Stderr, "warning: bump workdir last_used_at: %v\n", err)
	}

	switch {
	case handedOff:
		// printNoTerminalHandoff already said what to do.
	case needsBootstrap:
		fmt.Printf("Spawned %s (session %s)\n", task.Slug, sessionID)
	default:
		fmt.Printf("Resumed %s (session %s)\n", task.Slug, sessionID)
	}
	return 0
}

// resumeTarget answers the two questions every resume path has about a
// task's bound session: does it exist on disk (resume it, or start it
// under the reserved id), and which directory must the harness be started
// in to find it.
//
// The answer is work_dir whenever the transcript is keyed there, which
// bootstrap guarantees and `flow do --here` enforces at bind time. Rows
// bound before that gate existed can carry a session started elsewhere.
// Treating "not under work_dir" as "no session" is what lost their
// history (GH #59): the tab resumed in a directory the harness could not
// find the conversation from, and the auto path started a blank
// conversation under the same id. For those the harness is started where
// the session lives, with a note on how to make work_dir agree.
//
// onDisk is false only when no transcript exists anywhere, i.e. the
// session id was reserved but never started.
func resumeTarget(h harness.Harness, task *flowdb.Task, sessionID string) (cwd string, onDisk bool) {
	if h.ValidateSession(task.WorkDir, sessionID) == nil {
		return task.WorkDir, true
	}
	loc, ok := h.(harness.SessionLocator)
	if !ok {
		return task.WorkDir, false
	}
	started, found := loc.LocateSession(sessionID)
	if !found {
		return task.WorkDir, false
	}
	// Found, but the start directory is unknown or gone: resuming by id
	// from work_dir is the best remaining option.
	if started == "" {
		return task.WorkDir, true
	}
	if fi, err := os.Stat(started); err != nil || !fi.IsDir() {
		return task.WorkDir, true
	}
	fmt.Fprintf(os.Stderr,
		"note: %s's session %s was started in %s, not its work_dir %s; resuming it there so its history is found.\n"+
			"  to make work_dir match: flow update task %s --work-dir %s\n",
		task.Slug, sessionID, started, task.WorkDir, task.Slug, spawner.ShellQuote(started))
	return started, true
}

// printNoTerminalHandoff is the no-dead-end path for hosts where flow
// cannot open a tab (no tmux/zellij/kitty on Linux). It prints the exact
// command the tab would have run — cwd and env included — so the user can
// paste it into any terminal, plus the two tab-free alternatives.
func printNoTerminalHandoff(slug, cwd, command string, envVars map[string]string) {
	envPrefix := ""
	if len(envVars) > 0 {
		keys := make([]string, 0, len(envVars))
		for k := range envVars {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, k+"="+spawner.ShellQuote(envVars[k]))
		}
		envPrefix = strings.Join(parts, " ") + " "
	}
	fmt.Printf("%s: no supported terminal detected on this host, so no tab was opened.\n", slug)
	fmt.Printf("The session is reserved for you — run this in any terminal to start it:\n\n")
	fmt.Printf("  cd %s && %s%s\n\n", spawner.ShellQuote(cwd), envPrefix, strings.ReplaceAll(command, "\n", " "))
	fmt.Printf("Or skip the tab:\n")
	fmt.Printf("  flow do --here %s   bind the harness session you are already in\n", slug)
	fmt.Printf("  flow do --auto %s   run it headless in the background\n", slug)
	fmt.Printf("Tabs open automatically inside tmux, zellij or kitty (or set FLOW_TERM=tmux|zellij|kitty).\n")
}

// doBeforeTxHook runs right before cmdDo opens its write transaction.
// Tests use it to change the row concurrently; production leaves it a no-op.
var doBeforeTxHook = func(slug string) {}

// harnessForExplicitSpawn applies `flow do --harness <name>`. On an
// unbootstrapped task it picks the first session's harness. Once a task has
// a session id, its stored harness owns its transcript and resume path, so a
// bare `--harness` refuses instead of silently transferring an in-flight
// task. `--harness <name> --fresh` is the explicit re-pin: a NEW session on
// <name> (the old one is kept in the task's session history). repin reports
// whether the pinned harness changes; `--harness <same> --fresh` is just a
// fresh session.
func harnessForExplicitSpawn(task *flowdb.Task, requested string, fresh bool) (h harness.Harness, repin bool, err error) {
	if requested == "" {
		h, err = harnessForSpawn(task)
		return h, false, err
	}
	started := task != nil && task.SessionID.Valid && task.SessionID.String != ""
	if started && !fresh {
		current, err := harnessForTask(task)
		if err != nil {
			return nil, false, err
		}
		return nil, false, fmt.Errorf(
			"task %q already has a %s session; --harness only selects the first session for an unbootstrapped task (add --fresh to re-pin it: a new %s session, the old one kept in history)",
			task.Slug, current.Name(), requested,
		)
	}
	h, err = harnessByName(requested)
	if err != nil {
		return nil, false, fmt.Errorf("invalid --harness %q (available: %s)", requested, registeredHarnessNames())
	}
	if started {
		// An unknown stored pin can still be re-pinned away from.
		current := "claude"
		if task.Harness.Valid && task.Harness.String != "" {
			current = task.Harness.String
		}
		repin = current != string(h.Name())
	}
	return h, repin, nil
}

// priorSessionReason labels a replaced session in the task's history.
func priorSessionReason(repin bool) string {
	if repin {
		return "repin"
	}
	return "fresh"
}

// printFreshReplaced announces that --fresh replaced a session, naming
// the harness switch on a re-pin.
func printFreshReplaced(slug, oldHarness, oldSID, newHarness string, repin bool) {
	if oldHarness == "" {
		oldHarness = "claude"
	}
	if repin {
		fmt.Printf("--fresh: re-pinned %s from %s to %s; old %s session %s kept in history\n",
			slug, oldHarness, newHarness, oldHarness, oldSID)
		return
	}
	fmt.Printf("--fresh: discarding old session %s (kept in history)\n", oldSID)
}

// warnOldSessionStillLive warns when a re-pin leaves the task's old
// session running: it keeps running but is no longer bound to the task.
func warnOldSessionStillLive(task *flowdb.Task) {
	old, err := harnessForTask(task)
	if err != nil {
		return
	}
	if live, err := old.LiveSessionIDs(); err == nil && live[strings.ToLower(task.SessionID.String)] > 0 {
		fmt.Fprintf(os.Stderr,
			"warning: %s's old %s session %s is still running; after the re-pin it is no longer bound to the task — close it when done\n",
			task.Slug, old.Name(), task.SessionID.String)
	}
}

// backgroundLauncherFor returns the harness's BackgroundLauncher
// capability, or a clean error if the harness can't host background
// sessions. This is the capability gate for --bg / $FLOW_TERM=bg: flow never
// silently falls back to a terminal tab when the pinned harness lacks
// the capability.
func backgroundLauncherFor(h harness.Harness) (harness.BackgroundLauncher, error) {
	bg, ok := h.(harness.BackgroundLauncher)
	if !ok {
		return nil, fmt.Errorf(
			"a background agent (--bg / $FLOW_TERM=bg) was requested, but harness %q has no background-session support (claude and prx do) — drop --bg / unset FLOW_TERM to open a terminal tab instead",
			h.Name())
	}
	return bg, nil
}

// bgAgentInRegistry returns the registry entry for sessionID (any state:
// working / blocked / idle / done / failed / stopped), or nil if the
// session is absent (removed / no longer tracked) or the registry query
// fails. "Present" means the Agent View still knows it — recoverable by
// attaching; "absent" means it must be brought back via a resume.
func bgAgentInRegistry(bg harness.BackgroundLauncher, sessionID string) *harness.BackgroundAgent {
	agents, err := bg.BackgroundAgents()
	if err != nil {
		return nil
	}
	for i := range agents {
		if strings.EqualFold(agents[i].SessionID, sessionID) {
			return &agents[i]
		}
	}
	return nil
}

// bgViewHint tells the user how to see or reply to a background session.
func bgViewHint(h harness.Harness, sessionID string) string {
	if h.Name() == harness.NamePrx {
		return "attach with `prx -resume " + sessionID + "`, or list them with `prx agents`"
	}
	return "check your Agent View: `claude agents`"
}

// bgAttachHint names the command that opens a live background session.
func bgAttachHint(h harness.Harness, a *harness.BackgroundAgent) string {
	if h.Name() == harness.NamePrx {
		return "prx -resume " + a.SessionID
	}
	return "claude attach " + a.ShortID
}

// bgStateLabel renders a background agent's coarse condition for user
// messages, e.g. "busy/working" while live or just "stopped" once exited.
func bgStateLabel(a *harness.BackgroundAgent) string {
	switch {
	case a.Status != "" && a.State != "":
		return a.Status + "/" + a.State
	case a.State != "":
		return a.State
	case a.Status != "":
		return a.Status
	default:
		return "unknown"
	}
}

// bgLaunch is cmdDo's per-invocation input to cmdDoBackground. model and
// effort are the raw flag values, stored once a spawn or resume proceeds.
type bgLaunch struct {
	fresh, skipPerms bool
	repin            bool // --harness <other> --fresh (from the snapshot; used for messages)
	explicitHarness  bool // --harness was given: a differing pin may be overwritten
	inject           string
	model, effort    string
}

// cmdDoBackground is the $FLOW_TERM=bg branch of `flow do`. It spawns (or
// resumes) a terminal-free background agent via the harness's
// BackgroundLauncher and captures the harness-minted session id. Unlike
// the interactive path, the session id is NOT pre-allocated — a
// backgrounding harness manages its own id, so flow records the REAL id
// returned after spawn (fixing the phantom-id leak the user's `--bg`
// alias caused).
//
// Resume/already-running protocol:
//   - no session yet (or --fresh) → spawn fresh + capture id
//   - session alive and busy → report, don't double-spawn
//   - session alive and idle, with --with or unread mail → push it
//     through the wake channel; with no channel, stop it and resume the
//     same id
//   - session not running (exited or removed) → resume under the SAME id
//     (no launch flags for a registered session; a copy is the last
//     resort and gets lineage + its original stopped)
func cmdDoBackground(db *sql.DB, task *flowdb.Task, h harness.Harness, in bgLaunch) int {
	fresh, skipPerms, inject := in.fresh, in.skipPerms, in.inject
	bg, err := backgroundLauncherFor(h)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if task.WorkDir == "" {
		fmt.Fprintf(os.Stderr, "error: task %q has no work_dir\n", task.Slug)
		return 1
	}
	if task.Status == "done" {
		fmt.Fprintf(os.Stderr,
			"error: task %q is done; reopen it (flow update task %s --status in-progress) before running it in the background\n",
			task.Slug, task.Slug)
		return 1
	}

	// Project lookup is only for the display title (same as the tab path).
	var project *flowdb.Project
	if task.ProjectSlug.Valid {
		p, perr := flowdb.GetProject(db, task.ProjectSlug.String)
		if perr != nil && !errors.Is(perr, sql.ErrNoRows) {
			fmt.Fprintf(os.Stderr, "error: get project: %v\n", perr)
			return 1
		}
		project = p
	}
	title := buildTabTitle(project, task)
	opts := harness.LaunchOpts{SkipPermissions: skipPerms, Inject: inject}
	applyTaskModel(task, &opts)
	// claude --bg has no TTY for the trust dialog: an untrusted flow
	// workspace dies with "Workspace not trusted". Pre-trust it.
	applyWorkspaceTrust(h, task.WorkDir, &opts)

	hasSession := task.SessionID.Valid && task.SessionID.String != ""
	unread := 0
	if !suppressesAutoWake(db, task.Slug) {
		unread, _ = flowdb.PendingCountForTask(db, task.Slug)
	}
	// resumeFrom is the session whose transcript a resume is seeded from:
	// the bound id or, when the bound id never took a turn, the nearest
	// fork ancestor that did. onDisk reports whether one was found.
	resumeFrom, resumeCwd, onDisk := "", task.WorkDir, false
	// sidRec is the bound session's background-registry record (nil when
	// it has none).
	var sidRec *harness.BackgroundAgent
	if hasSession && !fresh {
		sid := task.SessionID.String
		resumeCwd, onDisk = resumeTarget(h, task, sid)
		resumeFrom = sid
		// If the session is still LIVE in the Agent View (process alive —
		// running or idle-waiting), don't spawn or resume: it's already
		// there, so just point the user at it. (A live bg session keeps a
		// pid; an exited one — stopped/failed/done — has none.)
		// Exception: a live session that is idle and never took a turn
		// (no transcript, e.g. a prompt-less fork left by an older flow)
		// holds no conversation and can't be woken, yet it would block
		// this task forever. When its history source is known, stop it and
		// resume from that source.
		ancestorFrom, ancestorCwd, haveAncestor := "", "", false
		lineageErr := error(nil)
		sidRec = bgAgentInRegistry(bg, sid)
		if a := sidRec; a != nil && a.PID > 0 {
			stopper, canStop := bg.(harness.BackgroundStopper)
			if !onDisk && a.Status == "idle" && canStop {
				forkSource := ""
				if fs, ok := bg.(harness.BackgroundForkSourcer); ok {
					forkSource, _ = fs.BackgroundForkSource(*a)
				}
				ancestorFrom, ancestorCwd, haveAncestor = transcriptAncestor(db, h, task, sid, forkSource)
				// The process is the only record of a legacy fork's source,
				// and it is about to be stopped: keep the source as lineage
				// first, so a resume that then fails doesn't lose the history.
				if haveAncestor && forkSource != "" {
					if _, known := flowdb.SessionSource(db, sid); !known {
						lineageErr = flowdb.RecordSessionSource(db, sid, forkSource, task.Slug)
					}
				}
			}
			// Alive, idle, with a conversation: `claude --bg --resume` on
			// it would only start a COPY under a new id. Hand it what this
			// run brings (--with, queued mail) instead: push it through the
			// session's wake channel, or — with no channel — stop it and
			// resume the SAME id below with the kickoff as its prompt.
			idleWithWork := onDisk && a.Status == "idle" && (inject != "" || unread > 0)
			if idleWithWork && deliverToIdleBg(db, task, sid, inject) {
				fmt.Printf("%s is running in the background (%s, %s); delivered %s to it — %s\n",
					task.Slug, a.ShortID, bgStateLabel(a), bgDeliveredWhat(inject, unread), bgViewHint(h, sid))
				return 0
			}
			// Stopping a session discards whatever it has pending between
			// turns — an unanswered ask, a permission prompt, background
			// shells, an inbox Monitor — and a coarse "idle" status rules
			// none of those out. Only a provably idle session is stopped.
			quiet, notQuiet := a.ProvablyIdle()
			if idleWithWork && canStop && quiet && !haveAncestor {
				// The delivery attempt above can take a while; look again
				// right before the stop so a session that started a turn
				// meanwhile is left alone.
				if fresh := bgAgentInRegistry(bg, sid); fresh != nil {
					a = fresh
					quiet, notQuiet = a.ProvablyIdle()
				} else {
					quiet, notQuiet = false, "its state could not be re-read"
				}
			}
			if haveAncestor && lineageErr != nil {
				fmt.Fprintf(os.Stderr,
					"error: record the history source of %s's session %s: %v; not stopping it (it is the only record of where the conversation lives)\n",
					task.Slug, a.ShortID, lineageErr)
				return 1
			}
			switch {
			case haveAncestor:
				// A transcript-less session never took a turn: a "blocked"
				// state here is it waiting for a first prompt, not a pending
				// ask, so it holds nothing to lose.
				fmt.Fprintf(os.Stderr,
					"note: %s's session %s is idle and never took a turn (no transcript); stopping it.\n",
					task.Slug, a.ShortID)
			case idleWithWork && canStop && quiet:
				fmt.Fprintf(os.Stderr,
					"note: %s's session %s is idle with no wake channel; stopping it to resume it under the same id.\n",
					task.Slug, a.ShortID)
			default:
				fmt.Printf("%s is running in the background (%s, %s) — %s\n",
					task.Slug, a.ShortID, bgStateLabel(a), bgViewHint(h, sid))
				if !onDisk && a.Status == "idle" {
					fmt.Printf("  it never took a turn and its history source is unknown; `flow do --fresh %s` replaces it\n", task.Slug)
				}
				why := "resuming it would start a copy"
				switch {
				case idleWithWork && canStop:
					why = "no wake channel, and it was not stopped because it is not provably idle: " + notQuiet
				case idleWithWork:
					why = "no wake channel"
				}
				if inject != "" {
					fmt.Fprintf(os.Stderr,
						"note: --with was NOT delivered (the session is %s; %s); send it with `flow message user/%s \"...\"`\n",
						bgStateLabel(a), why, task.Slug)
				}
				if idleWithWork && unread > 0 {
					fmt.Fprintf(os.Stderr,
						"note: %d unread message(s) stay queued for %s (%s); it reads them on its next turn — `%s` to attend to it, or re-run flow do once it is idle\n",
						unread, task.Slug, why, bgAttachHint(h, a))
				}
				return 0
			}
			if err := stopper.StopBackground(a.ShortID); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			// Resuming the same id before its process is gone would start
			// a copy, so wait for the exit to land.
			if !haveAncestor && !waitBgStopped(bg, sid) {
				fmt.Fprintf(os.Stderr,
					"error: %s's session %s did not exit within %s of `claude stop`; re-run flow do once it has (resuming now would start a copy)\n",
					task.Slug, a.ShortID, bgStopWaitTimeout)
				return 1
			}
		} else if !onDisk {
			ancestorFrom, ancestorCwd, haveAncestor = transcriptAncestor(db, h, task, sid, "")
		}
		if !onDisk {
			if haveAncestor {
				fmt.Fprintf(os.Stderr,
					"note: %s's session %s has no transcript (it never took a turn); resuming its history from %s.\n",
					task.Slug, sid, ancestorFrom)
				resumeFrom, resumeCwd, onDisk = ancestorFrom, ancestorCwd, true
			} else {
				// No transcript-bearing ancestor known. `claude --bg
				// --resume` on a transcript-less id prints its banner, then
				// the agent fails silently, so start fresh instead.
				fmt.Fprintf(os.Stderr,
					"note: %s's session %s has no transcript to resume (it never took a turn); starting a fresh background session.\n",
					task.Slug, sid)
			}
		}
	}

	if hasSession && !fresh && onDisk {
		sid := task.SessionID.String
		// Not running (exited: stopped/failed/done) or removed: bring the
		// conversation back as a background agent seeded from its
		// transcript, under the SAME id whenever claude allows it. Claude
		// keeps the id unless the session is alive (handled above) or a
		// session with a background record gets launch flags, so a
		// registered session is resumed with none (its saved name and
		// permission mode come back with it). Whatever id comes up is
		// captured and recorded; a copy (last resort) also gets lineage.
		// A resumed background session takes no turn without a prompt:
		// it would sit idle and never read mail queued while nothing was
		// live. Always kick it off; --with rides behind the kickoff.
		resumeOpts := opts
		if resumeFrom == sid {
			resumeOpts.ResumeRegistered = sidRec != nil
		} else {
			resumeOpts.ResumeRegistered = bgAgentInRegistry(bg, resumeFrom) != nil
		}
		if resumeOpts.ResumeRegistered && skipPerms {
			fmt.Fprintf(os.Stderr,
				"note: --dangerously-skip-permissions not applied: %s's session is resumed with its saved permission mode (a registered background session takes no launch flags; `flow do --fresh %s` starts over with the flag)\n",
				task.Slug, task.Slug)
		}
		if resumeOpts.ResumeRegistered && (in.model != "" || in.effort != "") {
			fmt.Fprintf(os.Stderr,
				"note: --model/--effort not applied now: %s's session is resumed with its saved settings (a registered background session takes no launch flags); they are stored for the next fresh launch\n",
				task.Slug)
		}
		if err := storeModelFlags(db, task, in.model, in.effort); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		applyTaskModel(task, &resumeOpts)
		// Preparation can block on registry lookups or DB writes while
		// another hook reads the inbox. Fetch pending mail at launch.
		kickoff := buildBgResumeKickoff(task.Slug, pendingWakeBatch(db, task.Slug))
		agent, err := bg.ResumeBackground(resumeCwd, title, resumeFrom, kickoff, resumeOpts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		// The banner only proves the job registered; it can still fail
		// seconds later. Never bind the task to a job that died.
		if err := confirmBgResume(h, bg, resumeCwd, agent, agent.SessionID == resumeFrom); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v; %s stays bound to %s\n", err, task.Slug, sid)
			return 1
		}
		now := flowdb.NowISO()
		if _, err := db.Exec(
			`UPDATE tasks SET `+bgKeepConcurrentDoneSQL+`,
			 session_id=?, session_started=COALESCE(session_started, ?), session_last_resumed=?, updated_at=?
			 WHERE slug=?`,
			now, agent.SessionID, now, now, now, task.Slug,
		); err != nil {
			fmt.Fprintf(os.Stderr, "error: record resume: %v\n", err)
			return 1
		}
		if agent.SessionID != resumeFrom {
			// Claude started a copy (last resort): keep the lineage, and
			// stop the original if it is alive and idle so two sessions
			// don't both act for this task.
			_ = flowdb.RecordSessionSource(db, agent.SessionID, resumeFrom, task.Slug)
			stopForkedOriginal(bg, task.Slug, resumeFrom)
		}
		bumpWorkdirUsed(db, task.WorkDir)
		if agent.SessionID == resumeFrom {
			fmt.Printf("Resumed %s in background (%s · session %s)\n  %s\n",
				task.Slug, agent.ShortID, agent.SessionID, bgViewHint(h, agent.SessionID))
		} else {
			fmt.Printf("Resumed %s in background (claude started a copy of %s; brought the conversation back as %s · session %s)\n  %s\n",
				task.Slug, resumeFrom, agent.ShortID, agent.SessionID, bgViewHint(h, agent.SessionID))
		}
		return 0
	}

	// Fresh spawn (no session, or --fresh discards the old one).
	if fresh && hasSession {
		printFreshReplaced(task.Slug, task.Harness.String, task.SessionID.String, string(h.Name()), in.repin)
	}
	playbookSlug, isFirstRun := bgPlaybookContext(db, task)
	prompt := buildBootstrapPromptForKindV2(task.Slug, task.Kind, playbookSlug, isFirstRun)
	batch := pendingWakeBatch(db, task.Slug)
	if len(batch.rows) > 0 {
		prompt += "\n" + batch.notice()
	} else if batch.pending > 0 {
		prompt += "\n" + bgUnreadMailLine(batch.pending)
	}

	if err := storeModelFlags(db, task, in.model, in.effort); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	applyTaskModel(task, &opts)
	agent, err := bg.SpawnBackground(task.WorkDir, title, prompt, opts)
	if err != nil {
		// Nothing was written to the DB yet — clean failure, next attempt retries.
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}

	// The history row and the new binding commit together: a half-written
	// pair either loses the displaced session or leaves the new agent
	// unbound. On any failure the old binding stays and the agent that was
	// just started is stopped, since nothing would ever reach it.
	if err := recordBgSpawn(db, task, h, agent.SessionID, in.explicitHarness, fresh); err != nil {
		fmt.Fprintf(os.Stderr, "error: record background session: %v\n", err)
		if stopper, ok := bg.(harness.BackgroundStopper); ok {
			if serr := stopper.StopBackground(agent.ShortID); serr != nil {
				fmt.Fprintf(os.Stderr, "warning: could not stop the unbound background session %s: %v; stop it by hand (%s)\n",
					agent.ShortID, serr, bgAttachHint(h, &agent))
			} else {
				fmt.Fprintf(os.Stderr, "note: stopped the new background session %s; %s keeps its previous binding\n", agent.ShortID, task.Slug)
			}
		} else {
			fmt.Fprintf(os.Stderr, "warning: background session %s is running unbound; stop it by hand (%s)\n",
				agent.ShortID, bgAttachHint(h, &agent))
		}
		return 1
	}
	bumpWorkdirUsed(db, task.WorkDir)
	fmt.Printf("Spawned %s in background (session %s) — %s · %s\n  %s\n",
		task.Slug, agent.SessionID, agent.ShortID, title, bgViewHint(h, agent.SessionID))
	return 0
}

// recordBgSpawn binds the task to a freshly spawned background session
// in one transaction. It re-reads the task's pin and session inside the
// tx (the caller's snapshot predates the spawn, and another command may
// have bound or re-pinned the task meanwhile): the session the tx actually
// replaces goes to the task's history, then the binding is written. A pin
// that differs from h is overwritten only for an explicit --harness, and
// on a row that already has a session only with --fresh (a re-pin);
// otherwise the binding is refused, so a session never lands under
// another harness's pin.
func recordBgSpawn(db *sql.DB, task *flowdb.Task, h harness.Harness, sessionID string, explicitHarness, fresh bool) error {
	doBeforeTxHook(task.Slug)
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var curSID, curPin, curStarted sql.NullString
	if err := tx.QueryRow(`SELECT session_id, harness, session_started FROM tasks WHERE slug=?`, task.Slug).
		Scan(&curSID, &curPin, &curStarted); err != nil {
		return err
	}
	rowPin := curPin.String
	if rowPin == "" && curSID.Valid && curSID.String != "" {
		rowPin = string(harness.NameClaude) // NULL pin on a bootstrapped row
	}
	repin := false
	started := curSID.Valid && curSID.String != ""
	if rowPin != "" && rowPin != string(h.Name()) {
		// An explicit --harness re-pins a started task only with --fresh;
		// without it, --harness just picks an unstarted task's first session.
		if !explicitHarness || (started && !fresh) {
			return fmt.Errorf("task %q's harness changed to %s while the background session was starting; re-run (pass --harness <h> --fresh to re-pin)", task.Slug, rowPin)
		}
		repin = true
	}
	if curSID.Valid && curSID.String != "" && !strings.EqualFold(curSID.String, sessionID) {
		if err := flowdb.RecordPriorSession(tx, task.Slug, rowPin, curSID.String,
			curStarted.String, priorSessionReason(repin)); err != nil {
			return err
		}
	}
	harnessSQL := `harness = CASE WHEN harness IS NULL OR harness = '' THEN ? ELSE harness END`
	if repin {
		harnessSQL = `harness = ?`
	}
	now := flowdb.NowISO()
	if _, err := tx.Exec(
		`UPDATE tasks SET `+bgKeepConcurrentDoneSQL+`,
		 session_id=?, session_started=?,
		 `+harnessSQL+`,
		 updated_at=? WHERE slug=?`,
		now, sessionID, now, string(h.Name()), now, task.Slug,
	); err != nil {
		return err
	}
	return tx.Commit()
}

// bgKeepConcurrentDoneSQL is the status half of a background spawn/resume
// record. The agent is a separate process that starts working as soon as
// the harness launches it, so it can run `flow done` before flow records
// the session. A task that went done in that window stays done (status and
// status_changed_at untouched); otherwise it flips to in-progress as
// before. (flow do refuses to background-run a task that was already done,
// so a done status here can only have landed during the spawn.) Arg: the
// timestamp.
const bgKeepConcurrentDoneSQL = `status = CASE WHEN status = 'done' THEN 'done' ELSE 'in-progress' END,
			 status_changed_at = CASE WHEN status NOT IN ('in-progress', 'done') THEN ? ELSE status_changed_at END`

// bgStopWaitTimeout bounds how long flow waits, after `claude stop`
// returns, for the session's process to actually exit. claude stop returns
// first; resuming before the exit lands makes claude see the session as
// "already running" and start a copy (verified live).
var (
	bgStopWaitTimeout = 15 * time.Second
	bgStopWaitPoll    = 500 * time.Millisecond
)

// waitBgStopped polls the registry until sessionID has no live process (or
// is gone), up to bgStopWaitTimeout. It reports whether the exit landed.
func waitBgStopped(bg harness.BackgroundLauncher, sessionID string) bool {
	deadline := time.Now().Add(bgStopWaitTimeout)
	for {
		if a := bgAgentInRegistry(bg, sessionID); a == nil || a.PID <= 0 {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(bgStopWaitPoll)
	}
}

// deliverToIdleBg pushes this run's --with text and/or an unread-mail
// notice into slug's live, idle background session through the harness
// wake channel. It reports whether the push went through; on false the
// caller falls back to stop + same-id resume.
func deliverToIdleBg(db *sql.DB, task *flowdb.Task, sessionID, inject string) bool {
	if !wakeActive() {
		return false
	}
	w := wakeAdapterFor(task)
	if w == nil {
		return false
	}
	req := harness.WakeRequest{SessionID: sessionID, StateDir: wakeStateDir(), Timeout: wakePushTimeout}
	if !w.WakeLive(req) {
		return false
	}
	batch := pendingWakeBatch(db, task.Slug)
	msg := fmt.Sprintf("flow do %s was run again while this session was idle.", task.Slug)
	if batch.pending > 0 {
		msg += "\n" + batch.notice()
	}
	req.Notice = harness.WithInjection(msg, inject)
	if _, err := w.Wake(req); err != nil {
		return false
	}
	_ = flowdb.SetSessionState(db, task.Slug, flowdb.SessionBusy, time.Now())
	return true
}

func bgDeliveredWhat(inject string, unread int) string {
	switch {
	case inject != "" && unread > 0:
		return fmt.Sprintf("the --with instruction and a notice of %d unread message(s)", unread)
	case inject != "":
		return "the --with instruction"
	default:
		return fmt.Sprintf("a notice of %d unread message(s)", unread)
	}
}

// stopForkedOriginal stops sessionID after claude resumed it as a copy,
// when it is alive and idle (a busy one is left alone, with a note).
func stopForkedOriginal(bg harness.BackgroundLauncher, slug, sessionID string) {
	a := bgAgentInRegistry(bg, sessionID)
	if a == nil || a.PID <= 0 {
		return
	}
	stopper, ok := bg.(harness.BackgroundStopper)
	if !ok || a.Status != "idle" {
		fmt.Fprintf(os.Stderr, "note: %s's original session %s is still running (%s); stop it with `claude stop %s` if it is no longer needed.\n",
			slug, a.ShortID, bgStateLabel(a), a.ShortID)
		return
	}
	if err := stopper.StopBackground(a.ShortID); err != nil {
		fmt.Fprintf(os.Stderr, "note: could not stop %s's original session %s: %v\n", slug, a.ShortID, err)
		return
	}
	fmt.Fprintf(os.Stderr, "note: stopped %s's original session %s (the copy now owns the task).\n", slug, a.ShortID)
}

// bgPlaybookContext computes (playbookSlug, isFirstRun) for a task's
// bootstrap prompt, mirroring the interactive bootstrap path. Returns
// ("", false) for regular tasks.
func bgPlaybookContext(db *sql.DB, task *flowdb.Task) (string, bool) {
	if !task.PlaybookSlug.Valid {
		return "", false
	}
	playbookSlug := task.PlaybookSlug.String
	var runCount int
	if err := db.QueryRow(
		`SELECT COUNT(*) FROM tasks WHERE playbook_slug = ? AND kind = 'playbook_run' AND archived_at IS NULL`,
		playbookSlug,
	).Scan(&runCount); err != nil {
		fmt.Fprintf(os.Stderr, "warning: count playbook runs: %v\n", err)
	}
	return playbookSlug, runCount <= 1
}

// bumpWorkdirUsed updates workdirs.last_used_at, best-effort.
func bumpWorkdirUsed(db *sql.DB, path string) {
	if _, err := db.Exec(`UPDATE workdirs SET last_used_at = ? WHERE path = ?`, flowdb.NowISO(), path); err != nil {
		fmt.Fprintf(os.Stderr, "warning: bump workdir last_used_at: %v\n", err)
	}
}

// buildBootstrapPromptForKind dispatches to the right prompt variant
// based on task kind. For kind='playbook_run' the playbook variant is
// used; otherwise the regular task variant. Empty kind (legacy rows
// that somehow didn't migrate) falls through to the regular variant.
//
// The bootstrap prompt is intentionally shell-safe — no single/double
// quotes, backticks, or dollar signs — because it gets shell-quoted
// as a single positional argument to `claude`.
//
// The session's UUID is pre-allocated by `flow do` and passed via
// `claude --session-id <uuid>`, so there is no self-registration step
// here. The session loads context in order: task brief + task updates,
// then (if any) project brief + project updates, then CLAUDE.md files
// in the work_dir. The flow skill enforces this sequence too; the
// bootstrap prompt is a backup in case the skill isn't auto-activated.
// Kept for callers (and tests) that don't track first-run state. New
// callers should use buildBootstrapPromptForKindV2 to opt into the
// first-run variant when relevant.
func buildBootstrapPromptForKind(slug, kind, playbookSlug string) string {
	return buildBootstrapPromptForKindV2(slug, kind, playbookSlug, false)
}

// buildBootstrapPromptForKindV2 is the kind-aware dispatcher with first-
// run awareness for playbook runs. When isFirstRun=true on a playbook
// run, a richer "capture-aggressive" prompt is emitted that nudges the
// session to harvest scripts, edge cases, and decision rules back into
// the live playbook brief / sidecar files.
func buildBootstrapPromptForKindV2(slug, kind, playbookSlug string, isFirstRun bool) string {
	if kind == "playbook_run" {
		return buildPlaybookRunBootstrapPrompt(slug, playbookSlug, isFirstRun)
	}
	return buildTaskBootstrapPrompt(slug)
}

// buildTaskBootstrapPrompt is the prompt for regular tasks.
func buildTaskBootstrapPrompt(slug string) string {
	return fmt.Sprintf(
		"You are the execution session for flow task %s. Do ALL of the following in order before touching code:\n"+
			"1. "+flowSkillStep()+". This loads the operating manual that governs how this session works: workflows, bootstrap contract, KB discipline, and scope-creep detection.\n"+
			"2. Run: flow show task %s. Read the file at the brief: path AND every file listed under updates:. Files listed under other: are sidecar references — load on demand when relevant, not eagerly.\n"+
			"3. If a project is listed on the task, run: flow show project <that-project-slug>. Read its brief AND every file under updates:. Files under other: are on-demand references.\n"+
			"4. Read "+repoInstructionFiles+" in your work_dir and any nested ones under subdirectories you will modify. These override any assumption from the brief.\n"+
			"5. Only then begin work. If any brief section is blank or unclear, ASK — do not infer.",
		slug, slug,
	)
}

// buildBgResumeKickoff reloads task context before acting on mail queued
// while the background session was down.
func buildBgResumeKickoff(slug string, batch wakeBatch) string {
	prompt := fmt.Sprintf(
		"You were resumed in the background by flow for task %s. "+
			"Re-load your task context first: run flow show task %s and re-read the brief and any update files you have not seen, since they may have changed while you were stopped.",
		slug, slug,
	)
	if len(batch.rows) > 0 {
		return prompt + " Then continue the task where you left off.\n" + batch.notice()
	}
	if batch.pending > 0 {
		prompt += " " + bgUnreadMailLine(batch.pending)
	} else if !batch.inline {
		prompt += " Then " + bgInboxDrain
	}
	return prompt + " Then continue the task where you left off."
}

const bgInboxDrain = "run flow inbox pop in the foreground (one-shot, never --wait) and repeat until it is empty, acting on each message."

// bgUnreadMailLine tells a background session about mail queued for its
// task before it existed — the wake path only reaches live sessions.
func bgUnreadMailLine(unread int) string {
	return fmt.Sprintf("You have %d unread message(s) in your flow inbox, queued while no session was live. Once your context is loaded, %s", unread, bgInboxDrain)
}

// buildPlaybookRunBootstrapPrompt is the prompt for playbook-run tasks.
// Adds an explicit `flow show playbook <slug>` context-load step and
// frames the run's brief as an authoritative snapshot — the session
// must execute against that snapshot, not re-read the live playbook
// brief (which may drift between runs).
func buildPlaybookRunBootstrapPrompt(runSlug, playbookSlug string, isFirstRun bool) string {
	base := fmt.Sprintf(
		"You are running playbook `%s` as run `%s`. Do ALL of the following in order before executing anything:\n"+
			"1. "+flowSkillStep()+". This loads the operating manual that governs how this session works.\n"+
			"2. Run: flow show playbook %s. This shows the playbook's definition and recent runs — context only, not your instructions. Note any files listed under other: — they're sidecar references you can Read on demand if relevant; do not eagerly load them.\n"+
			"3. Run: flow show task %s. Read the file at the brief: path AND every file listed under updates:. Files under other: are references for THIS run; load on demand when relevant. The brief is your authoritative instructions for this run — it was snapshotted from the playbook at the moment this run started. Execute against this, not the live playbook brief.\n"+
			"4. If a project is listed on the task, run: flow show project <that-project-slug>. Read its brief and every file under updates:. Files under other: are on-demand references.\n"+
			"5. Read "+repoInstructionFiles+" in your work_dir.\n"+
			"6. Only then begin executing your brief.\n"+
			"\n"+
			"While executing: if the user adjusts the playbook's procedure during this run (e.g. 'let's always do X', 'change the approach for...', 'this step should also...'), pause and ask via AskUserQuestion whether to persist the change to the playbook's live brief.md so future runs benefit. Options: 'Persist to playbook' (Edit playbooks/%s/brief.md), 'Just this run' (no change to live playbook), 'Both — persist + log a note in playbooks/%s/updates/'. The run's own brief.md is a frozen snapshot — never edit it to change future behavior; that's what the live playbook brief is for. See flow skill §4.13 for the full pattern.",
		playbookSlug, runSlug, playbookSlug, runSlug, playbookSlug, playbookSlug,
	)

	if !isFirstRun {
		return base
	}

	firstRunAddendum := fmt.Sprintf(
		"\n"+
			"\n"+
			"⚡ THIS IS THE FIRST RUN OF THIS PLAYBOOK ⚡\n"+
			"\n"+
			"The brief was written aspirationally; this run is where the actual procedure crystallizes. Be MORE proactive than usual about capturing back to the live playbook. Specifically:\n"+
			"\n"+
			"- When you write a script, command, or settle on a concrete decision rule that wasn't in the brief: don't wait for the user to ask. Pause and AskUserQuestion whether to capture it. Three capture targets:\n"+
			"    • 'Add to playbook brief' — append/edit the relevant section of playbooks/%s/brief.md so future runs see it inline\n"+
			"    • 'Save as sidecar file' — write to playbooks/%s/<topic>.md (e.g. decision-tree.md, sample-script.md, edge-cases.md). These get surfaced under `other:` in flow show playbook for future runs to load on demand\n"+
			"    • 'Just this run' — apply locally, don't change the playbook (rare; usually means it's run-specific)\n"+
			"- When you discover an edge case or signal worth watching: AskUserQuestion whether to add it to the 'Signals to watch for' section of the live brief.\n"+
			"- Before flow done at the end of the run, AskUserQuestion: 'Capture anything from this run back to the playbook before closing?' Options: 'Yes — walk me through what to capture' / 'No, close out as-is'. The 'walk me through' path: list candidate captures (scripts produced, decisions made, edge cases hit, commands you ended up using) and offer per-item via AskUserQuestion.\n"+
			"\n"+
			"After this run, the playbook should be substantially more concrete than the aspirational brief it started with. That's the point. Treat capture-back as a primary deliverable of the first run, not an afterthought.",
		playbookSlug, playbookSlug,
	)

	return base + firstRunAddendum
}

// buildBootstrapPrompt is a backwards-compat shim for old callers that
// pass only a slug. Now points at the regular-task variant. Tests still
// call this to verify the regular variant.
func buildBootstrapPrompt(slug string) string {
	return buildTaskBootstrapPrompt(slug)
}

// buildTabTitle returns a short iTerm tab title. Project-scoped tasks get
// "<project-slug>/<task-slug>"; floating tasks get just "<task-slug>".
// Titles longer than 30 runes are truncated with a trailing ellipsis.
func buildTabTitle(project *flowdb.Project, task *flowdb.Task) string {
	raw := task.Slug
	if project != nil {
		raw = project.Slug + "/" + task.Slug
	}
	const maxLen = 30
	runes := []rune(raw)
	if len(runes) > maxLen {
		return string(runes[:maxLen-1]) + "…"
	}
	return raw
}

// findTask resolves a user-supplied ref to exactly one non-archived task.
// Exact alias match first, then exact slug match.
func findTask(db *sql.DB, query string) (*flowdb.Task, int) {
	t, err := ResolveTask(db, query, false)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return nil, 1
	}
	return t, 0
}

// cmdDoHere is the `--here` branch of `flow do`. Instead of spawning
// a new tab with a fresh Claude session, it binds the CURRENT Claude
// session (discovered via $CLAUDE_CODE_SESSION_ID) to the named task
// and flips the task to in-progress.
//
// Safety:
//   - Refuses if not running inside a Claude Code session
//     (CLAUDE_CODE_SESSION_ID unset).
//   - Refuses if the target task already has a different session_id
//     bound. The constraint guards against silent overwrites that
//     would orphan the prior session. --force overrides.
//   - No-op (idempotent) if the target task is already bound to this
//     same session.
//   - Refuses if the target task is `done`. The user should reopen
//     it explicitly via `flow update task <slug> --status in-progress`
//     first.
//
// The DB write is the only side effect — no terminal spawn, no env
// var injection. Subsequent `flow do <slug>` from elsewhere will
// resume this session via `claude --resume`.
func cmdDoHere(query string, force bool) int {
	// --here only makes sense from inside a harness session. Probe
	// ambient explicitly — defaultHarness's claude fallback would
	// mask the "user isn't in any harness" case.
	h := ambientHarness()
	if h == nil {
		var probed []string
		for _, hh := range allHarnesses() {
			probed = append(probed, "$"+hh.SessionIDEnvVar())
		}
		fmt.Fprintf(os.Stderr,
			"error: --here requires running inside a known harness session; none of %s is set\n",
			strings.Join(probed, ", "))
		return 1
	}
	sid := os.Getenv(h.SessionIDEnvVar())
	if err := h.ValidateSessionID(sid); err != nil {
		fmt.Fprintf(os.Stderr,
			"error: $%s is not a valid session id (%v)\n",
			h.SessionIDEnvVar(), err)
		return 1
	}

	dbPath, err := flowDBPath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	db, err := openConcurrentDB(dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	defer db.Close()

	task, rc := findTask(db, query)
	if rc != 0 {
		return rc
	}

	if task.Status == "done" {
		fmt.Fprintf(os.Stderr,
			"error: task %q is done; reopen it first via `flow update task %s --status in-progress` (after which --here is unnecessary — the prior session_id is preserved)\n",
			task.Slug, task.Slug)
		return 1
	}

	// If the task has a harness pinned and it differs from the
	// session this --here would attach, --force is required to
	// switch. The switch is destructive in the soft sense — the
	// prior harness's transcript file stays on disk but flow no
	// longer tracks it (close-out sweep, transcript renderer, and
	// resume path all now point at the new harness). Without
	// --force we refuse so the user makes the swap deliberately.
	if task.Harness.Valid && task.Harness.String != "" && task.Harness.String != string(h.Name()) {
		if !force {
			fmt.Fprintf(os.Stderr,
				"error: task %q is pinned to harness %q but this session is %q — pass --force to switch harnesses (the prior harness's transcript history will no longer be tracked by flow)\n",
				task.Slug, task.Harness.String, h.Name())
			return 1
		}
		fmt.Fprintf(os.Stderr,
			"warning: --force switching task %q from harness %q to %q; prior transcript is orphaned from flow's view\n",
			task.Slug, task.Harness.String, h.Name())
	}

	// Check 1: is THIS session already bound to a different task? Binding
	// it to the target would either orphan the prior task or violate the
	// partial unique index on session_id. --force does NOT override this:
	// a session_id can belong to at most one task by construction, and
	// the user must explicitly release the prior binding (or open the
	// target in a new tab) — silent rebinding loses the original
	// transcript's task association.
	priorBinding, lookupErr := flowdb.TaskBySessionID(db, sid)
	if lookupErr == nil && priorBinding.Slug != task.Slug {
		fmt.Fprintf(os.Stderr,
			"error: this Claude session is already bound to task %q. binding it to %q would orphan %q's transcript and is rejected by the session_id uniqueness invariant. --force does not override this.\n"+
				"  to start work on %q in a separate session: flow do %s\n",
			priorBinding.Slug, task.Slug, priorBinding.Slug, task.Slug, task.Slug)
		return 1
	}

	if task.SessionID.Valid && task.SessionID.String != "" {
		if task.SessionID.String == sid {
			// Already bound to this same session — idempotent no-op.
			fmt.Printf("%s already bound to this session (%s)\n", task.Slug, sid)
			return 0
		}
		if !force {
			fmt.Fprintf(os.Stderr,
				"error: task %q is already bound to session %s — pass --force to overwrite (this orphans the prior session)\n",
				task.Slug, task.SessionID.String)
			return 1
		}
	}

	// A never-bound task has no transcript keyed on its work_dir yet:
	// adopt this session's start dir instead of refusing the bind. A
	// --force replacement adopts it too: the old session (the only thing
	// tying work_dir to the old directory) is leaving, so work_dir must
	// follow the session being bound, or a session started elsewhere
	// could never take the task over.
	adopted := ""
	replacing := task.SessionID.Valid && task.SessionID.String != ""
	if start := sessionStartDir(h, sid); start != "" && start != task.WorkDir {
		task.WorkDir, adopted = start, start
	}

	// Invariant validation. Any task with session_id has work_dir
	// == the cwd that session was created at — because the
	// harness's on-disk transcript path is keyed by (cwd, sid),
	// and future `flow do <slug>` resumes spawn at work_dir
	// (GH #59).
	//
	// h.ValidateSession is the honest check: claude's impl stats
	// the expected jsonl path on disk. Comparing os.Getwd() to
	// work_dir would be fooled by chained-cd from inside a claude
	// Bash invocation (the subprocess cwd has nothing to do with
	// where the actual jsonl was written). Codex's impl will
	// no-op since its sessions are sid-only.
	if err := h.ValidateSession(task.WorkDir, sid); err != nil {
		fmt.Fprintf(os.Stderr,
			"error: can't bind this session to task %q — the claude transcript isn't where work_dir says it should be:\n"+
				"  %v\n"+
				"this means claude was started in a different directory than task.work_dir, OR work_dir is set wrong.\n"+
				"pick one of:\n"+
				"  - open it in a new tab (recommended):           flow do %s\n"+
				"%s",
			task.Slug, err, task.Slug, repointHint(task.Slug, sessionStartDir(h, sid), task.SessionID.String))
		return 1
	}

	now := flowdb.NowISO()
	tx, err := db.Begin()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: begin tx: %v\n", err)
		return 1
	}
	defer tx.Rollback()
	// A --force replacement keeps the old session in the task's session
	// history, like `flow do --fresh`, so its transcript stays findable.
	if replacing {
		if err := flowdb.RecordPriorSession(tx, task.Slug, task.Harness.String,
			task.SessionID.String, task.SessionStarted.String, "replaced"); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
	}
	// Also writes harness — for a previously-unpinned task this
	// is the first bind; for a same-harness --here it's a no-op
	// write; for a --force harness switch it persists the swap
	// alongside the new session_id.
	res, err := tx.Exec(
		`UPDATE tasks SET
			session_id      = ?,
			session_started = CASE WHEN ? THEN ? ELSE COALESCE(session_started, ?) END,
			status          = 'in-progress',
			status_changed_at = CASE WHEN status != 'in-progress' THEN ? ELSE status_changed_at END,
			harness         = ?,
			work_dir        = ?,
			updated_at      = ?
		WHERE slug = ?`,
		sid, replacing, now, now, now, string(h.Name()), task.WorkDir, now, task.Slug,
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: bind session: %v\n", err)
		return 1
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		fmt.Fprintf(os.Stderr, "error: task %q not updated\n", task.Slug)
		return 1
	}
	if err := tx.Commit(); err != nil {
		fmt.Fprintf(os.Stderr, "error: commit: %v\n", err)
		return 1
	}
	if replacing {
		fmt.Printf("--force: replaced session %s (kept in history)\n", task.SessionID.String)
	}
	fmt.Printf("Bound %s to this session (%s)\n", task.Slug, sid)
	if adopted != "" {
		fmt.Printf("work_dir → %s (this session's folder)\n", adopted)
	}
	// A session bound mid-flight missed SessionStart, so hand it the
	// driver block now. task was loaded before the bind: no
	// session_started = first bind = intake turn.
	first := !task.SessionStarted.Valid
	task.Harness = sql.NullString{String: string(h.Name()), Valid: true} // post-bind harness (--force may switch it)
	if blk := roleBlockFor(task, first); blk != "" {
		fmt.Println(strings.TrimSpace(blk))
	}
	return 0
}

// sessionStartDir returns the directory the session sid was started in,
// or "" when the harness can't tell. This is the only work_dir a `flow do
// --here` bind of that session accepts. The shell's current directory is
// not a substitute: a session that has cd'ed (into a worktree, say) still
// keys its transcript on where it started (GH #173).
func sessionStartDir(h harness.Harness, sid string) string {
	loc, ok := h.(harness.SessionLocator)
	if !ok {
		return ""
	}
	started, _ := loc.LocateSession(sid)
	return started
}

// repointHint is the "point work_dir at the session" option of the --here
// refusal. With a known start directory it is a command to run as is;
// otherwise it says which directory to look for, since `pwd` is the
// obvious wrong guess. boundSID is the session the task is still bound to
// (a --force replacement): `flow update task --work-dir` checks the new
// directory against that session and refuses, so no repoint is offered.
func repointHint(slug, started, boundSID string) string {
	if boundSID != "" {
		dir := "<dir>"
		if started != "" {
			dir = spawner.ShellQuote(started)
		}
		return fmt.Sprintf(
			"  - move the task to this session's directory: the task is still bound to session %s, so detach it\n"+
				"    (kept in history) and move in one step, then bind:\n"+
				"      flow update task %s --work-dir %s --fresh\n"+
				"      flow do --here %s\n"+
				"    (<dir> is the directory this session was STARTED in, not the shell's current directory)\n",
			boundSID, slug, dir, slug)
	}
	if started == "" {
		return fmt.Sprintf(
			"  - point work_dir at where claude actually runs: flow update task %s --work-dir <real-cwd>\n"+
				"    (<real-cwd> is the directory this session was STARTED in — not the shell's current directory if it has cd'ed;\n"+
				"    if you don't know it, use the new tab above)\n"+
				"    then bind:                                     flow do --here %s\n",
			slug, slug)
	}
	return fmt.Sprintf(
		"  - point work_dir at where this session started:  flow update task %s --work-dir %s\n"+
			"    then bind:                                     flow do --here %s\n",
		slug, spawner.ShellQuote(started), slug)
}

// printParentListenerReminder tells whoever launched an auto run of a
// spawned child whether the parent session is subscribed to it, and that
// how the child's reports reach the parent.
func printParentListenerReminder(db *sql.DB, task *flowdb.Task) {
	if !task.ParentSlug.Valid || task.ParentSlug.String == "" {
		return
	}
	watcher := busSender{Assignee: busUser, TaskSlug: task.ParentSlug.String}.identity()
	watching := false
	if watches, err := flowdb.ListWatches(db, watcher); err == nil {
		for _, w := range watches {
			if w == task.Slug {
				watching = true
				break
			}
		}
	}
	if watching {
		fmt.Printf("  %s is watching %s; the child reports via flow message %s.\n", watcher, task.Slug, watcher)
	} else {
		fmt.Printf("  %s is NOT watching %s; from the parent session run: flow watch %s\n", watcher, task.Slug, task.Slug)
	}
	fmt.Println(parentListenerReminder())
}

// parentListenerReminder is the last line of the parent reminder: in
// Codex (no Monitor, background jobs are killed) and whenever harness wake
// is on, the child's reports surface as flow-bus notices; only a Claude
// parent with wake off (FLOW_NO_WAKE) still arms a Monitor.
func parentListenerReminder() string {
	if sessionHarness(nil) == harness.NamePrx {
		return "  prx parent: no inbox listener — the child's reports surface as flow-bus notices at your " +
			"next tool call or prompt; then run a one-shot `flow inbox pop` in the foreground."
	}
	if sessionHarness(nil) == harness.NameAntigravity {
		return "  Antigravity parent: no inbox listener — the child's reports surface as flow-bus notices at your " +
			"next step or prompt; then run a one-shot `flow inbox pop` in the foreground."
	}
	if sessionHarness(nil) == harness.NameCodex {
		return "  Codex parent: no inbox listener — the child's reports surface as flow-bus notices at your " +
			"next tool call or prompt; then run a one-shot `flow inbox pop` in the foreground."
	}
	if wakeActive() {
		return "  The child's reports wake the parent session automatically (flow harness wake) — no inbox " +
			"listener needed. " + strings.TrimSpace(inlineMailRule)
	}
	return "  Make sure the parent's inbox Monitor is armed: Monitor(description: \"flow inbox\", timeout_ms: 1800000, command: '" + inboxMonitorLoop + "'); re-arm it when it expires."
}

// bgResumeConfirmTimeout bounds how long cmdDoBackground watches a freshly
// resumed background session before recording it. A `--bg --resume` job
// can print its banner and then fail ~10s later ("source session … not
// found"); recording that id leaves the task bound to a phantom.
var (
	bgResumeConfirmTimeout = 30 * time.Second
	bgResumeConfirmPoll    = time.Second
)

// maxLineageHops bounds the walk up a session's fork ancestry.
const maxLineageHops = 16

// transcriptAncestor walks sid's fork lineage to the nearest session that
// has a transcript. The lineage comes from flow's session_lineage table;
// for forks made before flow recorded it, firstSource (read from the live
// process) stands in for the first hop.
func transcriptAncestor(db *sql.DB, h harness.Harness, task *flowdb.Task, sid, firstSource string) (string, string, bool) {
	seen := map[string]bool{sid: true}
	cur := sid
	for i := 0; i < maxLineageHops; i++ {
		src, ok := flowdb.SessionSource(db, cur)
		if !ok && i == 0 && firstSource != "" {
			src, ok = firstSource, true
		}
		if !ok || seen[src] {
			return "", "", false
		}
		seen[src] = true
		if cwd, onDisk := resumeTarget(h, task, src); onDisk {
			return src, cwd, true
		}
		cur = src
	}
	return "", "", false
}

// confirmBgResume watches a just-resumed background session until it has
// a transcript (it took its kickoff turn) or its job failed. A failed job
// is an error carrying the harness's detail. If neither happens within
// bgResumeConfirmTimeout the resume is accepted unconfirmed: the lineage
// recorded for it still lets the next resume recover the history.
func confirmBgResume(h harness.Harness, bg harness.BackgroundLauncher, cwd string, agent harness.BackgroundAgent, sameID bool) error {
	deadline := time.Now().Add(bgResumeConfirmTimeout)
	for {
		// A copy's transcript appears only once it took its kickoff turn.
		// A same-id resume already had one, so that proves nothing there:
		// only a failed job or a live process tells.
		if !sameID && h.ValidateSession(cwd, agent.SessionID) == nil {
			return nil
		}
		a := bgAgentInRegistry(bg, agent.SessionID)
		if a != nil && strings.EqualFold(a.State, "failed") {
			if a.Detail != "" {
				return fmt.Errorf("resumed background session %s failed: %s", a.ShortID, a.Detail)
			}
			return fmt.Errorf("resumed background session %s failed", a.ShortID)
		}
		if sameID && a != nil && a.PID > 0 {
			return nil
		}
		if !time.Now().Before(deadline) {
			if bgResumeConfirmTimeout > 0 {
				fmt.Fprintf(os.Stderr,
					"note: resumed session %s has not started its turn after %s; recording it anyway.\n",
					agent.ShortID, bgResumeConfirmTimeout)
			}
			return nil
		}
		time.Sleep(bgResumeConfirmPoll)
	}
}
