# Changelog

All notable changes to flow will be documented here. The format is based
on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this
project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html)
(`0.x.y` until the API stabilises).

## [Unreleased]

## [0.1.13] — 2026-12-23

### Added

- **`flow message <task>` reaches an open task by its slug alone.** Known
  assignees and peers still win when a name matches both. (#264)
- **`scripts/beta-scorecard.py` summarises local usage for beta
  volunteers.** It reads local Claude Code and Codex logs and prints counts
  and flow versions only, with no chat text and no network. (#265)

### Changed

- **The flow skill is about half its size and reads more naturally.** The
  chat you talk to hands self-contained work to helper runs, even a
  one-line change, and stays available for questions. Auto runs load a
  one-page guide instead of the full skill. (#262)
- **`flow add` needs the name first, and quoted when it has spaces.** Flags
  before the name and extra words after it now exit 2. Before,
  `flow add task Fix login bug` created a task called `fix`. This applies to
  tasks, projects, playbooks and owners. (#264)
- **`flow auto` stops with exit 1 in an agent chat that is not bound to a
  task.** The same applies to a reminder for a task that never had a
  session. Scripts that call `flow auto` inside an unbound headless agent
  must bind to a task first. Terminals, launchd, playbook runs and owners
  work as before. (#264)
- **Tags with a suffix, such as `v0.2.0-beta.1`, are published as
  pre-releases.** Self-upgrade and `install.sh` never pick them up by
  default. The release job rejects malformed tags. (#265)

### Fixed

- **`flow message` no longer reports success when nobody gets the
  message.** Unknown names and closed tasks return an error that says what
  to do next. A message to a task that is not running says it is not
  delivered yet. A first message to a person flow has never recorded is
  now refused. (#264)
- **You are told when a reminder cannot resume its task.** The reason goes
  to your inbox, not only to a log. (#264)
- **Commands no longer act on options placed after `--` or given in place
  of a name.** For example, `flow archive -- task --delete` deleted the
  task. These calls now exit 2 and change nothing. (#266)
- **A stale auto-run record no longer puts a chat you are driving into
  unattended mode.** (#262)

## [0.1.12] — 2026-12-21

### Added

- **`flow remind at` and `flow remind in` wake a task at a set time.** The
  reminder carries an instruction, and the task's agent is woken with it.
  Set one for the current task or for another one with `--task`. Each
  reminder rings once and reopens a done task. On macOS and Linux a small
  background job checks once a minute; flow installs it with the first
  reminder. (#251)
- **`flow remind when` wakes a task when a shell check matches.** Example:
  wake me when this PR is merged. flow runs the check every 5 minutes by
  default and gives up after a day, or after the time set with
  `--expires`. Three failed checks in a row pause the reminder and send
  one message. (#251)
- **`flow remind list` and `flow remind rm`** show and remove reminders.
  The list includes the shell command each check runs. (#251)

### Changed

- **The flow skill tells agents how to wait.** Agents use a reminder and
  end their turn, instead of sleep loops or harness timers. It also says
  when to use a plain message, `--wake`, or a reminder. (#251)
- **The database moves to schema v8 on first use.** The two new steps add
  the reminders table. (#251)

### Fixed

- **`flow broadcast` prints nothing when nobody is watching.** Agents used
  to repeat the "no watchers yet" text to the user. (#261)
- **Wrong commands in the flow skill are corrected.** Examples are
  `flow list runs --since`, which does not exist, and a peer reply without
  a message. (#251)

## [0.1.11] — 2026-12-18

### Added

- **`flow stop <task>` stops a verified session.** The task keeps its
  status and session ID so the same conversation can resume. Use
  `flow done --stop <task>` to close the task and stop its session after
  the sweep. Plain `flow done` leaves the session running. (#246)

### Changed

- **Antigravity trusts flow-created task workspaces.** Flow registers the
  exact workspace path before launch so Antigravity can start without
  asking you to trust that folder. (#243)
- **`flow --help` lists more supported flags.** The top-level help covers
  task assignment, session kickoff instructions, PNG stats output, and
  list filters and formatting. Re-lands #215 by Yahya Kayaal
  (@kayaal34). (#250)

### Fixed

- **`flow do --auto` takes precedence over background and in-session
  options.** Auto runs start even with `--bg`, `--here`, or
  `FLOW_TERM=bg`, including under launchd and Praxis. Re-lands #233
  by Vishnu (@vishnukv-facets). (#249)
- **`--help` and `-h` print usage on positional-first commands.** Help
  requests no longer create a task named help or trigger database and
  upgrade housekeeping. (#248)
- **Wake diagnostics and background trust checks are clearer.** The wake
  log keeps recent attempts and records Antigravity decline reasons.
  Codex recognizes either spelling of a symlinked workspace path, and
  mail bounce summaries are FYI unless a bounced message was urgent. (#247)

## [0.1.10] — 2026-12-17

### Added

- **`flow message --wake` resumes Down auto tasks on any harness.** A Down
  auto task is resumed as an auto run on its pinned harness (Codex
  included) with the news injected; interactive tasks still resume via
  `flow do --bg`. Every attempt is recorded; read it with
  `flow wake log [<task>] [--json]`. (#241)
- **`flow do --bg` for Codex and Antigravity.** These harnesses are hosted
  on a flow-owned tmux server (`tmux -L flow`, override with
  `FLOW_TMUX_SOCKET`). `flow do <task>` attaches to a live pane, a second
  `--bg` reports "Already in background", and `flow status` reads the pane.
  Workspace trust (and, for Codex, flow's hook approval) is checked before a
  pane is started. Requires tmux. (#242)
- **Mail wakes idle Antigravity sessions in flow's tmux.** Mail is pasted
  into a detached, idle, empty Antigravity prompt and acknowledged only
  when the prompt hook sees it; anything else falls back to hook delivery.
  (#245)

### Changed

- **Closing a task bounces its unread mail.** `flow done`, archive and
  delete return unread directed mail to each sender ("undeliverable") and
  send the user one summary, in the same transaction as the close. Messages
  addressed to a done or archived task are now refused instead of queued.
  (#241)

## [0.1.9] — 2026-12-16

### Fixed

- **Claude sessions in work_dirs with spaces or other punctuation.** The
  `~/.claude/projects/<dir>` name now follows Claude Code's rule — every
  character outside ASCII letters and digits becomes `-` — instead of only
  `/`, `.` and `_`. Session validation, transcripts, last-model detection
  and stats now find sessions whose work_dir contains a space, `+`, `@`,
  parentheses and the like. Paths without such characters are unaffected.

## [0.1.8] — 2026-12-11

### Added

- **Task mail arrives inline in wake notices.** A wake or hook notice now
  quotes up to five unread messages, with an inbox instruction for any
  overflow, so the session can act without a separate `flow inbox pop`.
  Pushed mail is acknowledged when the receiving prompt hook sees its
  message IDs; the waiter and hook fallbacks stay for missed pushes.
  `FLOW_WAKE_INLINE=off` restores count-only notices.
- **`bus:no-auto-wake` tag and `flow wake <slug> --notice-file <file>`.** The
  tag keeps a task's mail pending with no automatic pushes, rewakes, hook
  notices or unread-mail Stuck nudges. `flow wake` still pushes an explicit
  notice through the task's live harness Waker.

### Fixed

- **Background resume reads current mail.** The kickoff for a background
  resume is built from mail still pending at launch, and a Claude fallback
  waiter exits when the flow executable is replaced on disk.
- **Subagent hooks no longer take the parent's mail.** Hook payloads from a
  subagent (carrying `agent_id`) skip mail delivery.
- **Codex launch trust for dotted workspace paths.** The per-launch
  `projects` trust override now encodes the workspace path in the TOML
  value, because Codex split dotted override keys even when quoted (e.g.
  `~/.flow/tasks/<slug>/workspace`). Paths containing a quote or backslash
  still skip the override.

## [0.1.6] — 2026-12-05

### Fixed

- **`flow status` during an API outage or usage limit.** A turn that an API
  error ends (rate or usage limit, overload, auth, server error) fires
  Claude's `StopFailure` hook, not `Stop`. Flow did not listen for it, so
  the turn never ended in the event log. The session read Working for 5
  minutes after every retry, then Stuck on a "model step". A new
  `StopFailure` plugin hook (`flow hook stop-failure`) records the failure.
  The session now reads **Stuck · turn failed: rate_limit (…)** until the
  next turn starts, and `--json` adds `turn_error` / `turn_error_msg`.
- **Dead sessions no longer read alive.** A recorded harness pid only counts
  while it still runs the process the hooks saw. If the process holding it
  started after the pid was recorded, the pid was reused and the session
  reads Down ("pid reused by …"). The argv fallback (no pid recorded) now
  only accepts harness executables (claude / codex / agy / prx), so a
  `python3 watch.py <session-id>` left running never counts as the
  session. Claude registry entries are checked against their `procStart`.

## [0.1.5] — 2026-12-04

### Added

- **Driver prompt reminder.** Each user prompt in a driver task gets a short
  reminder to stay available and delegate work to auto children. A task is
  recognized by its `Role: driver` brief line or recorded child tasks.

## [0.1.4] — 2026-12-04

### Added

- **Session STATE: `flow status [<slug>...] [--json]`** (alias `flow
  harness-status`). Each task's session reads as Working / Waiting / Idle /
  Stuck / Down / Done / Backlog, folded from a per-session hook event log
  (`$FLOW_ROOT/harness/events/<session>.jsonl`, written by every flow hook),
  the task row, the bus and one pid check. `flow show task` gains a
  `state:` line and `flow list tasks` a STATE column (`state` /
  `state_detail` in JSON/TSV). `--json` adds turn facts for supervisors
  (turn and last-turn start, turn origin, last user turn, open tool start +
  a redacted summary: program and subcommand, a path or a host, never the
  raw tool input); `--record` appends state changes to
  `$FLOW_ROOT/harness/transitions.jsonl`. Limits are tunable with
  `FLOW_HARNESS_LIMITS="model=5m,tool=10m,mail=2m"`; recording is off with
  `FLOW_NO_HARNESS_EVENTS=1`. Only actionable mail counts toward Stuck:
  unread broadcasts and FYIs (which wait for the next real turn) are
  reported separately as `mail_fyi_unread`. Event logs are private (0600 files in a 0700
  directory) and are compacted to a snapshot plus a tail once they pass
  256 KB, so a replay stays bounded.
- **`flow message <a>/<task> "..." --wake`** resumes the recipient in the
  background (`flow do --bg`) when its session is Down, so it reads its
  mail. A live session is left to the normal wake path.

### Changed

- **The PostToolUse hook is installed again** (Claude, Codex, prx) to
  record tool ends; per-tool-call bus delivery stays retired. The Claude
  Pre/PostToolUse matcher is now `*`, so MCP and question tools are seen
  too.

### Fixed

- **FYI and broadcast messages no longer wake an idle session.** They stay
  unread for the next real wake instead of starting a turn on their own.

## [0.1.3] — 2026-12-01

### Added

- **Antigravity (`agy`) as a session harness.** `flow do|auto --harness
  antigravity`, `flow do --here` inside an agy session
  (`$ANTIGRAVITY_CONVERSATION_ID`), headless auto runs (`agy
  --conversation <id> -p`), `--model`/`--effort`, `flow transcript`
  (reads `~/.gemini/antigravity-cli/brain/<id>/…/transcript_full.jsonl`),
  and `flow init` / `flow skill install|update|uninstall` (skill in
  `~/.gemini/config/skills/flow/`, hooks as a flow-owned plugin in
  `~/.gemini/config/plugins/flow/`). flow translates agy's hook protocol
  (camelCase payloads, `injectSteps` output); its prompt hook runs on
  PreInvocation once per turn (`invocationNum` 0), and agy sessions are
  told to run `flow` with BypassSandbox, since agy's terminal sandbox
  can't reach flow's state outside the workspace. No push wake and no
  background (Agent View) launcher for agy.

### Fixed

- **`flow do <t> -- --bg` no longer silently opens a foreground tab.**
  `flow do --bg` is now a real flag (same as `FLOW_TERM=bg`; not with
  `--auto` or `--here`), and `flow do` / `flow run playbook` exit 2 on any
  leftover arguments instead of dropping them.

## [0.1.2] — 2026-12-01

### Added

- **`flow update task <t> --work-dir <new> --fresh`.** Moves a task that
  already has a session: the session is detached (kept in session history,
  reason `move`), the task moves and drops to backlog, and the next
  `flow do` / `flow do --here` starts in the new folder. Refused for done
  tasks and running auto runs.
- **`flow update project <p> --work-dir <path> [--mkdir]`.** Sets the
  folder for new tasks in the project; existing tasks keep theirs.
- **`flow archive --delete <ref>`.** Permanently deletes a task (children
  are detached) or a project with nothing left in it.

### Fixed

- **Moving a task with a session no longer dead-ends.** The refusal used to
  say `flow done` releases the session, which it never did. It now offers
  `--fresh`.
- **`flow do --here <t> --force` from a session started in another folder**
  now takes the task over: work_dir follows that session, and the replaced
  session is kept in history (reason `replaced`).

## [0.1.1] — 2026-12-01

### Fixed

- **flow.db with a foreign `schema_meta` table no longer fails every
  command.** 0.1.0 failed with `record compat floor: ... table schema_meta
  has no column named id` when flow.db already held a `schema_meta` that
  flow did not create. Migration v4 renames such a table to
  `schema_meta_preflow` (its rows are kept), drops a view by that name, and
  creates flow's table.

## [0.1.0] — 2026-11-30

First release without the alpha suffix.

### Added

- **`parent` in `flow list tasks --format json`.** Each child task carries
  its parent task slug (omitted when it has none), so tools can nest
  children under their driver without a `flow show` per task.
- **Versioned flow.db migrations.** flow.db now records its schema version
  (`PRAGMA user_version`). Opening a current DB is a single read that skips
  the per-open schema checks and data fixes, so it no longer takes a write
  lock and no longer queues behind another writer's open transaction
  (SQLite can still make it wait briefly while another process commits).
  An upgrade first backs the DB up to a `backups/` directory beside
  `flow.db` (`~/.flow/backups/` by default, `$FLOW_ROOT/backups/` when
  `FLOW_ROOT` is set; the newest 3 are kept; a brand-new empty DB is not
  backed up) and migrates in one transaction, so concurrent first opens no
  longer fail with "duplicate column". If the backup can't be written (full
  disk, unwritable `backups/`), flow warns and migrates anyway. When a hook
  ran the upgrade, that warning and any tasks the upgrade demoted to
  backlog are shown at the next session start or `flow` command instead
  of being lost. Concurrent first opens take one backup, of the
  pre-migration DB. Foreign keys are now enforced on every connection. An older flow keeps working on a newer DB unless a
  change is marked breaking, in which case a flow from this release on asks
  you to run `flow upgrade`. Releases before this one don't check the
  schema version, so they can't refuse a breaking change.

### Changed

- **Claude Code hooks ship as a flow plugin; flow no longer edits
  `~/.claude/settings.json`.** `flow init` and `flow skill install|update`
  write the hooks into the skill folder flow already owns
  (`~/.claude/skills/flow/.claude-plugin/plugin.json` +
  `hooks/hooks.json`), which Claude Code loads as `flow@skills-dir`; the
  skill is still named `flow`. During the changeover a claim guard makes
  each hook run once even while the old settings.json entries are still
  registered. Those entries are removed automatically once the plugin is
  proven to load and no other flow-visible Claude session is live (an
  inbox FYI announces it); `flow skill update --strip-legacy` forces it.
  Restart Claude sessions opened before the upgrade. Codex and prx are
  unchanged (#194).
- **Drivers delegate by default.** `references/driver.md` replaces "How to
  split is your call; small work may stay inline" with a concrete test:
  inline only for one coherent step you can finish in about 15 minutes, or
  glue/verification. Anything with separable parts (API / UI / infra /
  tests / research) or longer than that goes to `flow auto` children; the
  driver keeps the decisions and verifies their output (#211).
- **Drivers stay available.** `references/driver.md` now says the main
  driver conversation must always stay free to receive the user's
  messages: delegate the work instead of blocking it (#216).

## [0.1.0-alpha.41] — 2026-11-25

### Added

- **`flow show task <slug> --json`.** One stable JSON object (`schema: 1`)
  for tools: harness, pinned `session_id`, `live` (the harness's own
  process probe sees the session, or its background session's pid is alive;
  `null` when the probe fails), `bg` (background registry entry), `auto_run`, work_dir,
  identity, files and `previous_sessions`. Every key is always present;
  unknown values are `null`.
- **`flow transcript <slug> --json`.** Harness-neutral entries
  (`ts`, `role`, `kind`, `text`, `tool`, `is_error`) decoded from Claude
  Code, Codex and prx transcripts; `--compact` applies.
- **Re-pin a started task to another harness:** `flow do <slug> --harness
  <h> --fresh` starts a new session on `<h>` and switches the task's pin.
  The replaced session is kept in the task's session history (every
  `--fresh` records it), so the harness-transfer recipe no longer edits
  flow.db.

### Fixed

- **Codex spawns took minutes.** `flow do` minted a Codex session (a real
  `codex exec` probe) while holding its flow.db write transaction, so the
  user's Codex hooks, which call flow, each waited out the 30 s busy
  timeout: about 220 s per spawn. The id is now minted before the
  transaction, and the probe runs with `--disable hooks`. A Codex spawn
  takes about 7 s.

## [0.1.0-alpha.40] — 2026-11-23

### Added

- **prx (praxis-harness) is a third harness.** `flow do --harness prx`,
  `flow auto --harness prx`, `flow do --here`, `flow transcript` and the
  close-out sweep work with prx as they do with Claude Code and Codex.
  `flow skill install` writes the skill and hooks under
  `$PRAXIS_CODING_AGENT_DIR` (default `~/.praxis/agent`). prx has no wake
  push, so a prx session gets mail from its hooks (next prompt, tool call or
  turn end) and pops it in the foreground. `FLOW_TERM=bg` runs a
  task in a detached prx host and needs prx v0.6.56 or later; resuming
  it keeps the session id.

### Changed

- **Just tell flow the goal.** Stating work starts a driver task in one
  interaction: the goal (if unstated) and which project it belongs in
  (best matches + "New project"; never none, never picked silently). The
  task interview and the "driver or not?" question are gone.
- **Every interactive task is a driver.** The driver rules now live in the
  skill's `references/driver.md`; SessionStart and `flow do --here` print
  one line pointing at it for any bound, human-driven session (no tag
  needed; auto and playbook runs get nothing), and new briefs carry a
  `Role: driver` line. While a brief's Done when is still the placeholder
  (or on a task's first bind), flow prints an `INTAKE TURN` line so the
  first turn ends at the proposal instead of building.

### Fixed

- **The automatic skill refresh never downgrades.** On every command flow
  refreshed the skill and hooks whenever the installed version differed from
  the binary's, so an older binary (a `.bak` copy, a rollback, a repro of an
  old release) run with the real `HOME` replaced a newer install's hooks with
  its own. It now refreshes only when the binary is strictly newer; it leaves
  a `dev` or unparsable install alone, and `flow init` leaves a newer
  install's hooks alone. `FLOW_NO_AUTO_UPGRADE=1` now stops this refresh as
  well as the binary self-upgrade. `flow skill update` still installs on
  request and warns when it replaces a newer install.
- **`flow do --here` names the directory to use when it refuses a bind.**
  If the session started outside the task's `work_dir`, the error now prints
  the session's start directory as a ready `flow update task … --work-dir`
  command. `flow add task` prints a note when the session that runs it
  cannot bind to the new `work_dir`. A refused `flow done` ends with a
  `not closed:` line (#173).

## [0.1.0-alpha.39] — 2026-11-13

### Fixed

- **A swallowed wake push no longer hides mail.** Wake and the hooks used
  one shared "announced" claim, so a push that never arrived (Claude socket
  held/refused or a stale token; `codex queue` printing a Warning with exit
  0) left the mail invisible to PreToolUse, the Stop check and the waiter.
  They now keep separate records: hooks track what they showed in context
  (`bus_surfaced`), wake tracks what it pushed (`bus_wake_nudged`, used
  only to coalesce). A delivered wake prompt records the hook side, so
  there is no extra turn. The Claude asyncRewake waiter re-nudges an idle
  session once per batch when a push is still unread and unshown 30s
  later; the waiter's own nudge records the hook side, so PreToolUse and
  Stop do not repeat it. Codex has no waiter, so a swallowed `codex queue`
  waits for the next prompt or send (the hooks still show the mail then).
  The re-nudge clock (`nudged_at`) uses a fixed-width timestamp so its
  text comparison matches time order. Upgrading frees any pending mail an
  alpha.38 wake claimed.

## [0.1.0-alpha.38] — 2026-11-13

### Added

- **One star nudge, ever.** When `flow done` leaves 25 or more closed tasks
  behind, it prints one `note for the user:` block naming the real count and
  asking for a GitHub star, relayed by your agent, then drops
  `state/nudge-star-25` under the flow root so it never says it again.
  Installs already past 25 see it on their next `flow done`. `FLOW_QUIET=1`
  suppresses it; nothing is written to the bus, and a nudge that cannot be
  recorded never fails `flow done`.
- **PR trailer for flow-bound sessions.** The SessionStart hook now tells
  every bound session (tab or headless child) to end a pull request
  description with the line `Shipped from a [flow](https://github.com/Facets-cloud/flow) task.`
  after any harness footer. An instruction in context, not an enforcement:
  no command rewriting, no PreToolUse check, nothing added to the line.
  `FLOW_PR_TRAILER=off` (also `0`/`false`) drops it; unbound sessions never
  see it.
- **Harness wake: bus mail reaches a bound session with no listener.**
  After every bus insert (`flow message`, watched `flow broadcast`, child
  reports, dead-child pings, driver notices, attachments) flow checks the
  recipient task's session. Idle → it pushes a short notice that starts a
  turn: Claude through the session's cross-session socket (recorded by the
  SessionStart hook, 0600 under `$FLOW_ROOT/wake/`), with an asyncRewake
  waiter (`flow inbox wait --rewake`, SessionStart + Stop) as the
  fallback; Codex through `codex queue --thread <id>` into the live TUI.
  Busy → the session's own hooks deliver: PreToolUse before the next tool
  call, and a new Stop-hook check that blocks the turn's end with the
  notice when mail landed after the last tool call. Busy/idle is tracked
  by flow's hooks (UserPromptSubmit/PreToolUse busy, Stop idle). An
  Esc-interrupt ends a turn without a Stop hook, so a "busy" session whose
  hooks are quiet for 30s is cross-checked with `claude agents --json`
  (Claude), and counts as idle after 2 min when the harness can't tell. Every announcing path claims rows atomically in
  `bus_surfaced`, so each message is announced once. Never woken: closed
  tasks, auto runs, the human. The notice is a count + "run `flow inbox
  pop`" tagged `[flow-bus wake]`, never taken for the human typing.
  `flow message` / `flow broadcast` now print `woke <slug>` or `stored:
  <reason>`. `FLOW_NO_WAKE=1` turns it off.
- **Upgrade notice for running sessions.** When the flow binary changes
  while a Claude or Codex session is running, that session's next prompt
  or tool call carries one `[flow-upgrade]` notice: flow was upgraded
  (old → new), re-load the flow skill, and read the installed
  `references/upgrade-notes.md` for what changed. SessionStart records
  the session's version silently; the UserPromptSubmit and PreToolUse
  hooks compare-and-set it per session id (new `session_versions` table),
  so concurrent hooks announce it once and every later version change
  announces again. Sessions that started before this release are told
  once ("an earlier version"). Dev builds (`Version=dev`) skip it.
- **`flow inbox wait`** — the non-acking wait: returns when unannounced
  mail lands in this session's inbox, leaves it unread.

- **Skill: report a flow bug.** A new on-demand reference
  (`references/report-issue.md`, one trigger line in the core) tells agents
  how to file a GitHub issue about flow (`Facets-cloud/flow`) or a connector
  (`Facets-cloud/flow-connectors`): gather version/OS/harness/connectors and a
  minimal repro, redact paths, secrets, names and ids, draft a fixed
  template, and file with `gh issue create` only after the human says
  "File it" (headless runs never file). The issue URL is recorded as a
  task update note.

### Changed

- **Regular Codex sessions run sandboxed.** A non-skip-permissions `flow do`
  in Codex now starts with `-s workspace-write -a on-request`. `flow skill
  install` writes a flow-owned `$CODEX_HOME/rules/flow.rules` that lets the
  bus and read-only flow commands (`message`, `inbox`, `broadcast`, `watch`,
  `show`, `list`, `transcript`) run outside the sandbox without a prompt;
  other flow commands ask for approval. (#143)

- **No more inbox Monitor.** With harness wake on, SessionStart tells a
  bound Claude session not to arm a listener; the Monitor recipe left the
  SessionStart/driver/auto-spawn/PreToolUse text and SKILL.md §4.18 and is
  kept in references/messaging.md only as the `FLOW_NO_WAKE=1` fallback.

### Fixed

- **`flow do` resumes a session from where it lives.** When a task's session
  was started in another directory, or `work_dir` is (or sits under) a
  symlink, flow used to treat the session as missing. Resume paths now find
  the transcript and resume from the directory it was started in. (#59, #135)

- **`--since` compares instants.** `flow list tasks --since` compared
  timestamps as strings, so rows written with a different UTC offset were
  dropped near midnight. It now compares them as times. (#134)

- **flow-created work dirs are pre-trusted, so headless spawns no longer die
  with "Workspace not trusted".** `claude --bg` (`FLOW_TERM=bg`, flow-mesh
  desks) has no TTY for Claude Code's folder-trust dialog, and a fresh
  `$FLOW_ROOT/tasks/<slug>/workspace` was never trusted. `flow init` and
  every `flow do` / `--auto` spawn now mark the resolved `$FLOW_ROOT/tasks`
  as trusted in `~/.claude.json` (or `$CLAUDE_CONFIG_DIR/.claude.json`):
  one entry covers every flow workspace. User repos are never trusted:
  anything outside `$FLOW_ROOT/tasks`, or inside a git repo, is skipped. The
  write is flock-serialized, atomic (temp + rename, permissions kept),
  keeps every other key, is a no-op when the folder is already trusted, and
  leaves an unparseable config untouched with a warning. Codex launches in
  a flow workspace get a per-launch `-c projects."<dir>".trust_level="trusted"`
  override, and `~/.codex/config.toml` is never written.

- **A resumed background Claude session keeps its name.** When a
  `FLOW_TERM=bg` task's session had exited, `flow do` resumed it with
  `claude --bg --resume <id>` and no `--name`, so Claude named the new
  session after the injected prompt. Resume now passes the same
  `--name <title>` that spawn uses.

## [0.1.0-alpha.37] — 2026-11-12

### Added

- **flow upgrades itself.** When the SessionStart hook finds a newer
  release, flow downloads it in the background after a command, checks
  its SHA-256 against the release, and renames it over the binary. The
  next command refreshes the skill. `FLOW_NO_AUTO_UPGRADE=1` stops it.
  Source builds, CI, root, and a binary folder that flow cannot write
  are skipped. Works on macOS and Linux.
- **`flow upgrade [--check] [--force]`** installs the latest release now.
- **Linux parity: tmux backend and a no-terminal handoff.** `flow do` now
  opens tabs inside tmux (`$TMUX` set, same priority class as zellij;
  `FLOW_TERM=tmux` forces it) on Linux and macOS, including focusing an
  already-open session. When no supported terminal is detected (Linux
  outside tmux/zellij/kitty) `flow do` no longer dead-ends: it keeps the
  reserved session, prints the exact command to run by hand and points at
  `--here` / `--auto`. With `FLOW_TERM` unset, the macOS selection order
  is unchanged for everyone not already inside tmux.
- **Prompt-based install.** A root `INSTALL.md` tells a coding agent how to
  install flow on macOS or Linux from one pasted line: detect OS/arch, run
  `install.sh`, fix PATH, `flow init`, verify. The skill's upgrade
  reference follows the same path on both OSes, and the skill text now
  scopes osascript/xattr/launchd advice to macOS.
- **CI runs the full suite on macOS and Linux**, plus a Linux smoke job
  (`scripts/smoke-linux.sh`) that installs from a local mirror with
  `install.sh`, inits, adds a task, binds with `--here`, spawns inside tmux
  with a stub `claude`, closes with `flow done`, and round-trips a message.
  The same script runs on macOS when a tmux binary is on PATH.
- **Peer desk primitives.** `flow peer deliver --to <task>` lets the
  receiving connector route inbound peer mail to a local task it chooses
  (it must be open; else exit 1, nothing stored). A reply whose asking
  task has closed lands in the `--to` task with `reply_to` kept; task mail
  never pings the human. flow keeps no peer→task mapping. Messages to a
  peer may now carry 4000 chars (local bus stays 500). Attachments:
  `flow message <to> --attach <file>` (repeatable) and
  `flow peer deliver --attach <path>` copy files into
  `$FLOW_ROOT/attachments/<id>/` and record `{name,size,sha256}` in a new
  additive `bus_messages.attachments` column; caps 25 MiB/file, 100
  MiB/message, 20 files, regular files only. Inbox views show absolute
  paths, `--json` carries `attachments:[{name,size,sha256,path}]`, and the
  peer `run send` payload gains `attachments` (`[]` when none). The
  peer-local sample verifies each sha256 and carries the files.
- **Connectors can notify the human.** A connector process (no bound task)
  holding its `FLOW_CONNECTOR_TOKEN` may now run `flow message user
  [--fyi|--urgent] "<text>"`. The row is human mail from
  `connector:<name>` — `flow inbox` labels it "connector <name>" and the
  ping payload carries `from_connector` — with normal ping rules. Only
  `user` is addressable this way (tasks, peers, other names exit 2) and
  `--options` is refused. Without a valid token the "your own queue"
  refusal is unchanged.
- **Peer hubs v0.** Flow homes can now message each other, so agents can
  reach beyond one machine. A peer is a local nickname for an endpoint on a
  role-`"peer"` connector: `flow peer add <name> --via <connector> --at
  <endpoint>`, plus `flow peer list | show | rm | block | unblock`.
  `flow message <peer> "…"` (with `--options`, `--urgent`, `--fyi` and
  `--reply-to`) stores an outbound row and sends it through the peer's
  connector. Its delivery state goes from `dispatched` to `sent` or
  `failed`, with no auto-retry. `<peer>/<task>` is refused with exit 2.
  Inbound messages enter only through the connector-only
  `flow peer deliver`. That command checks the connector token, rejects
  unknown endpoints (logged to `connectors/inbound.log`) and blocked peers,
  and ignores duplicates. An answer to one of your messages lands in the
  asking task's inbox; if that task has closed, it goes to your mail with
  an "answer to <id>" label. Everything else is human mail, pinged as
  usual. Answering a peer's message (`flow human reply`, or
  `flow message <peer> --reply-to <id>`) sends the answer back to that peer.
  Threading uses message ids only (`origin_ref` / `reply_to_ref`). See the
  skill reference `references/peers.md`.
- **Connector contract 2.** `connector.json` gains `"contract": 2` and
  `"roles": ["human"] | ["peer"] | ["human","peer"]`. A contract-1
  manifest means role human and keeps working. Human pings (priority
  tiers, escalation) only go to role human. The human-ping payload gains
  `from_peer`.
- **`peer-local` sample connector** (`flow connector add peer-local`). It
  links two flow homes on one machine, using only POSIX sh and awk. It
  backs a real-binary two-home end-to-end test that runs in CI.
- **`FLOW_SECRET_STORE=file`** (testing only) keeps connector secrets in
  0600 files under `$FLOW_ROOT/secrets/` and never touches the keychain.
- The `macos` sample moves to contract 2 and gains an example
  **Hand to agent** button for peer mail. It marks the mail seen, then starts
  `flow auto` with a brief that tells the agent to reply with
  `flow message <peer> --reply-to <id>` and then `flow done`.

### Changed

- **Regular Codex sessions run sandboxed, with flow's commands allow-listed.**
  `flow do` and `flow run playbook` now open and resume interactive Codex
  sessions with `-s workspace-write -a on-request` instead of inheriting
  whatever sandbox the read-only thread-minting probe left behind.
  `--dangerously-skip-permissions` still passes
  `--dangerously-bypass-approvals-and-sandbox`; headless paths and Claude are
  unchanged. `flow skill install`/`update` now also writes a flow-owned Codex
  exec-policy file, `$CODEX_HOME/rules/flow.rules` (default `~/.codex`), that
  lets bare `flow message`, `inbox`, `broadcast`, `watch`, `show`, `list` and
  `transcript` run outside the sandbox with no prompt, so the message bus
  works from a sandboxed session. Every other flow command goes through
  Codex's approval prompt. `flow skill uninstall` removes the file. Codex
  matches only a bare top-level command, so the Codex SessionStart context
  now says to run flow commands without env prefixes, `cd … &&` or wrapper
  scripts.

- **`FLOW_TERM` now outranks every ambient terminal marker.** An explicit,
  valid `FLOW_TERM` beats `$TMUX`, `$ZELLIJ` and Rex's and kitty's
  variables, not just `TERM_PROGRAM`: those describe where flow happens to
  run, `FLOW_TERM` is the user saying which backend they want. Until now a
  tmux-inside-iTerm user who had always got iTerm tabs got tmux windows the
  moment the tmux backend landed, and `FLOW_TERM=iterm` could not opt out.
  With `FLOW_TERM` unset the order is unchanged: zellij, tmux, Rex, kitty,
  then `TERM_PROGRAM`.

### Fixed

- **Self-upgrade is safer before it ships to everyone** (follow-up to
  #113). A failed release check (offline, GitHub rate limit) now records
  a failed attempt, so flow waits 24 hours instead of starting another
  background upgrade and API call on every command, and the
  `flow-version-stale` hint comes back. Before a download replaces the
  binary, flow runs it with `--version` and requires the release tag; a
  build that does not run or reports another version is refused and the
  binary is left alone. The replaced binary stays beside it as
  `flow.prev` (`mv flow.prev flow` rolls back). No automatic upgrade starts
  inside the Codex sandbox (`CODEX_SANDBOX`) or inside a headless auto
  run (`FLOW_AUTO_RUN`), so a binary is never swapped mid-run. Downloads
  left by a killed upgrade are removed after an hour, and production code
  no longer imports `testing`.

- The stale-version hint fired when the latest tag only differed from the
  running version. It now fires only when the latest release is newer, by
  semantic version order.
- **`flow do` inside tmux on macOS now actually starts the harness.** The
  tmux backend typed the whole launch line (over 1 KB) into the new window
  before its shell had switched the tty to raw mode. A macOS tty in
  canonical mode takes at most 1024 bytes per line (`MAX_CANON`), so under
  zsh the line was cut inside the quoted bootstrap prompt, the window sat
  at `quote>`, and `flow do` still reported `Spawned` (rc 0) with a task
  left in-progress on a session that never started. The launch command now
  lives in a per-spawn, self-deleting script (as the Warp backend does) and
  the typed line is a few dozen bytes however long the prompt is. Linux
  (`MAX_CANON` 4096) was unaffected. `scripts/smoke-linux.sh` drives its
  control window the same way, so it passes on macOS too.

## [0.1.0-alpha.36] — 2026-11-10

### Added

- **Pick a child's harness by preference.** When both Claude Code and
  Codex are installed, the SessionStart driver and delegation blocks add
  one line: `harnesses available for children: claude, codex (flow auto …
  --harness <name>; follow the user's preference)`. With one harness the
  blocks are unchanged. The skill's delegation reference now says how to
  choose: use the user's stated preference, else ask once and save it to
  `kb/user.md`, else (headless) the caller's harness. When a child dies
  on a Claude or Codex usage limit, the driver reports the limit and its
  reset time and offers to re-run the same brief on the other harness as
  a new child. No usage reading, no automatic switching, no re-pinning.
- `dispatch.log` now records when a connector escalation is armed:
  `<id> escalate armed <dur> → <next tier>`, written before the wait. An
  armed line with no later `escalate → …` or `escalate stop` line means
  the detached dispatcher died mid-wait (reboot, sleep, upgrade) and the
  escalation was dropped, which used to leave no trace.

### Fixed

- **A dead parentless auto run no longer fails silently.** When a
  `flow do --auto` / `flow auto` run (or a playbook run) with no parent task
  ends dead — exited without `flow done`, or its supervisor was killed and
  the run is settled dead on the next read — flow now sends the human a
  normal, pinging message naming the task, its slug, the first line of its
  brief and the auto-run log path, with how to reopen it. Sent once per
  dead transition. Parented runs keep the existing parent notice; tasks
  tagged `owner:<slug>` are left to their owner's next tick.
- **A `flow done` that lands while an auto run is winding down is no
  longer lost.** The auto-run supervisor read the task status once after
  the harness exited, but `flow done` keeps deferring its close-out sweep
  to the supervisor for as long as that pid is alive. A done that landed
  after the read (a human closing the task, or a late backgrounded `flow
  done`) was neither swept nor counted: the run finalized `dead` and the
  parent got a dead-child notice for a finished task. The supervisor now
  finalizes `dead` only while the task is still not done (one conditional
  UPDATE) and otherwise takes the done path (sweep, `completed`); `flow
  done` decides whether to defer from the row as it was at the status
  flip (`UPDATE … RETURNING`), not from the copy it loaded earlier, so a
  supervisor that already finalized makes it sweep inline. (#120
  follow-up.)

## [0.1.0-alpha.35] — 2026-11-09

### Added

- **Connector priority, fallback and escalation.** With more than one
  human connector installed, every ask used to ping all of them at once.
  `flow connector priority <name> <n>` now orders them: the lowest tier is
  tried first (same number = one tier, in parallel), and the next tier
  only if every connector in it failed. `flow connector escalate <dur>|off`
  (default off, max 24h) pings the next tier when an ask is still unseen
  that long after delivery. `--urgent` asks still go to all at once, and
  with no priorities set nothing changes. The settings live in
  `$FLOW_ROOT/connectors/config.json`; `flow connector list` shows the
  order and `dispatch.log` records the path taken (e.g. `flowhub fail →
  macos ok`).

### Fixed

- `flow init` now installs the PreToolUse hook too. It used to install
  only three of the four hooks that `flow skill install` installs.
- **Codex harness.** The live-session guard now sees Codex auto runs
  (`codex exec resume <flags> <id>`), so `flow do` no longer opens a second
  writer on a thread a headless run is driving. `flow transcript` honours
  `$CODEX_HOME`. The thread-minting probe runs in the task's work_dir instead
  of the caller's cwd.
- **Codex auto runs no longer log "failed to record rollout items: thread
  … not found".** A Codex auto run's own `flow done` now defers the
  close-out sweep, and the `flow __auto-exec` supervisor runs it once the
  harness process has exited. Before, the sweep ran as a nested `codex exec`
  inside the live run. Claude and interactive `flow done` still sweep inline.
  Root cause, confirmed live: Codex's shell tool backgrounds `flow done`
  after ~10s, the agent ends its turn, and the exiting run kills the
  sweep. An inline sweep (plain or `--ephemeral`) cannot survive that.
- **Race fixes around the deferred close-out sweep.** The supervisor sweeps
  after the harness exits and before it records the run's outcome. During
  that window the task is `done`, the auto run is `running` and the
  supervisor pid is alive. Three races in that window are fixed:
  - If the supervisor dies mid-sweep, a done task is reconciled to
    `completed`, not `dead`. A done child that exits non-zero is also
    `completed`, so its parent never gets a crash notice.
  - Only one sweep runs. `flow done` on a task that is already done exits
    0 and skips the sweep. The status flip is conditional, so of two
    concurrent `flow done` calls only one sweeps. A `flow done` while the
    task's Codex auto run is alive (for example a human closing it mid-run)
    leaves the sweep to the supervisor.
  - A stale supervisor no longer overwrites a newer run. It finalizes only
    while the row still carries its own pid. If `flow do --auto --force`
    started a newer run, the old supervisor logs that the newer run took
    over. It writes no status and sends no dead-child notice.
- **Codex Stop hook output.** In Codex sessions the watcher broadcast
  nudge is emitted as `{"decision":"block","reason":…}`. Codex's Stop
  schema rejects `hookSpecificOutput`.
- **Codex `$CODEX_HOME`.** The flow skill and `hooks.json` install under
  `$CODEX_HOME` when it is set (default `~/.codex`), where Codex reads them.
- **Auto runs no longer lose mail to a background inbox listener.** An
  auto run is bound, so it was told to arm an inbox listener. Codex has no
  Monitor and took the fallback: a background `flow inbox pop --wait` loop.
  Each message sent to the child was acked into output nobody read and lost
  when the run exited. Auto runs now get the opposite rule, in the
  SessionStart hook and in the auto prompt: no Monitor, no `pop --wait`, no
  `flow watch`. When the PreToolUse notice says mail landed, and before each
  report, the child runs a one-shot `flow inbox pop` in the foreground and
  acts on it. `flow inbox pop --wait` refuses under `FLOW_AUTO_RUN` (exit 3,
  so a stray listener loop stops) and leaves the message unread.
- **Interactive Codex sessions no longer lose mail to a background inbox
  listener.** With no Monitor tool, a bound Codex session took the
  "background Bash `flow inbox pop --wait`" fallback. Measured live on
  codex-cli 0.166: Codex kills a backgrounded child under 0.5s after the
  shell command returns, so the listener never listened. Mail already
  pending when it was armed was acked at once into a log file the model
  never read, and was lost. A Codex session now gets a no-listener rule at
  SessionStart: when a flow-bus notice says mail landed or is pending, run a
  one-shot `flow inbox pop` in the foreground. `flow watch` still works.
  The pending-count and PreToolUse notices say "pop in the foreground"
  instead of pointing at a Monitor. `flow inbox pop --wait` refuses in a
  Codex shell (`$CODEX_THREAD_ID`, exit 3) and leaves the message unread.
  `flow do --auto` from a Codex parent no longer prints a Monitor recipe.
  The driver blocks and the delegation child template no longer promise an
  inbox listener. Claude's Monitor recipe is unchanged.
- **Harness-neutral SessionStart text.** The hook no longer says "This
  Claude session", "resumes Claude sessions" or "invoke the flow skill via
  the Skill tool". It uses the same wording as the prompts below, names
  `CLAUDE.md / AGENTS.md`, and asks to use AskUserQuestion only if the
  harness has it.
- **Harness-neutral session prompts.** The bootstrap, auto-run, close-out
  sweep and owner-tick prompts no longer assume Claude. They say to use the
  Skill tool if the harness has one, or else read the flow `SKILL.md` (the
  real Codex path is spelled out), and they name `CLAUDE.md / AGENTS.md`.
- **`FLOW_TERM=bg` spawns no longer fail on newer `claude --bg` output.**
  Newer Claude Code prints a `Starting background service…` line before
  the `backgrounded · <id> · <name>` banner. flow only read the first
  line, so it failed with "no background banner in output" even though
  the session had started. flow now checks every line for the banner,
  with or without ANSI color, and still reports a clear error when no
  banner line appears.

### Added

- **Install for every present harness.** `flow init`, `flow skill
  install` and `flow skill update` now install the skill and all four
  hooks (SessionStart, UserPromptSubmit, PreToolUse, Stop) for every
  harness on the machine, not just the ambient one. A harness is present
  when its binary is on `PATH` or its config home exists (`~/.claude`;
  `$CODEX_HOME`, else `~/.codex`); with none found, Claude is the
  fallback. `flow skill uninstall` removes the skill from every harness
  that has it. All four take `--harness claude|codex` to act on one
  harness; an unknown name is a usage error that lists the valid names,
  and a named harness that isn't detected is installed anyway. Output is
  prefixed per harness (`claude: …`, `codex: …`).
- The post-upgrade skill refresh now checks every harness, each against
  its own `VERSION` sidecar, and refreshes only harnesses that already
  have the skill, so a harness you removed it from stays opted out.
- Codex auto runs write the session's final message (`codex exec -o`) to
  `auto-runs/<run>.last.txt` next to the run log; `flow show task` lists it
  as `auto_run_last:` once it exists.
- **Codex hooks.** `flow skill install` now installs the UserPromptSubmit,
  PreToolUse and Stop hooks for Codex too (Codex 0.166 fires them; before,
  only SessionStart was installed). The entries have no matcher, because
  Codex tool names differ from Claude's.
- **Hooks fire in headless Codex runs.** Auto runs, the close-out sweep and
  owner ticks pass `--dangerously-bypass-hook-trust`, so hooks fire without
  a one-time interactive trust approval, as they do under Claude. Interactive
  launches keep Codex's trust prompt.

## [0.1.0-alpha.34] — 2026-11-06

### Added

- **Human connectors (opt-in).** An agent asks with `flow message user
  "<q>" --options "A|B"` and returns at once. If a connector is
  installed, flow pings the human through it, and the answer comes back
  to the asking task's inbox as a reply (`reply_to=<id>`). Nothing pings
  unless a connector is installed.
  - `flow message user` gains `--options "A|B|C"` (stored and shown in
    `flow inbox`) and `--fyi` (stored and listed, never pinged). Both are
    only for mail to the human. Broadcasts never ping.
  - The ping decision is made at send time: one ping per sender task
    while a pinged ask is still unseen, `--urgent` always pings, and a
    detached `flow connector dispatch` runs each matching connector's
    `send` (30s timeout each, in parallel, logged to
    `connectors/dispatch.log`, `notified_at` stamped).
  - `flow connector add|list|remove|test`. Each connector gets a random
    secret in the macOS keychain (service `flow-connector-<name>`,
    account `flow-<hash of the resolved FLOW_ROOT>`, so two flow homes on
    one Mac never share or overwrite a connector's secret), or a 0600
    file under `$FLOW_ROOT/secrets/` where there is no keychain.
  - `flow human reply <id> "<text>"` / `flow human seen <id>` work only
    with a connector's `FLOW_CONNECTOR_TOKEN`, so agents can't answer for
    the human. A reply records `answered_at` and delivers the text to the
    asking task. Repeats are idempotent.
  - Contract v1 is documented in the skill's `references/connectors.md`.
    `examples/connectors/macos` is a stock-macOS dialog connector. It is
    built into the binary, so `flow connector add macos` works without a
    repo checkout (`flow connector list --available` lists the built-in
    samples; an existing directory argument still installs from that path).
  - flow's own FYIs to the human (the closed-parent report in the auto
    prompt, the dead-child notice) are sent as `--fyi`.

## [0.1.0-alpha.33] — 2026-11-06

### Fixed

- **Agents no longer swallow the human's mail.** `flow inbox pop` never
  claims, acks or returns mail addressed to `user` (asks and broadcasts),
  in any mode (`--keep-unread`, `--wait`, `--as user` included), and an
  agent's `flow inbox read <id>` on it is display-only. Only bound
  sessions arm an inbox Monitor (the skill said every session should, so
  dispatch sessions drained the human's queue as `user`).
- **Human mail stays unread until a human has seen it.** A new
  `seen_at` drives one unread predicate for `flow inbox --as user`, the
  counts and the read/unread label, so mail a reader left `delivered` no
  longer disappears. Notices read "N ask(s) await you · M FYI" and list
  the top items by id. Existing human mail is marked seen on upgrade.
- **Only a prompt the human types counts.** Human mail a SessionStart
  hook surfaced is marked seen on the next human-typed prompt in that
  session, and an ask is "answered" only by one. `--with` injections,
  auto runs, owner ticks, `/loop` and wakeup firings, and flow's own
  bootstrap prompts never count.
- **Who consumed a message is recorded.** Every claim, ack and seen
  stores the consumer's bus identity and session id; `flow inbox --all`
  shows "by <identity> (<session>)" and `--json` a `consumed_by` object.
- **`user` and `self` are reserved.** `flow add task --slug user|self`
  exits 2; a bare address is always an assignee (sessions are
  `user/<slug>` only), so a task slugged after a person can't capture
  their mail; `self` is an alias for `user` (`--as self` now reads the
  human's queue). Messages no longer tell agents to `flow message self`.
- **`flow inbox read <id>` respects the recipient.** Only the message's
  addressee changes its state; anyone else gets a read-only display
  (`--as <assignee>` reads as a person's queue).
- **One child-reporting rule.** A parented auto child reports to
  `user/<parent>`; if the parent is closed it writes its update note and
  sends the human an `FYI:` message (the dead-child notice falls back the
  same way); a parentless child messages the human only when done or
  blocked. Auto runs get no Stop broadcast nudge (progress no longer
  reaches the parent twice).
- **The inbox Monitor loop backs off and stops.** `pop` exits 3 when
  the caller's bound task is done or archived, and the recipe sleeps 5s
  after a failed pop and breaks on 3:
  `while true; do flow inbox pop --wait --timeout 300 --json; rc=$?; [ $rc -eq 3 ] && break; [ $rc -ne 0 ] && sleep 5; done`.
- **`pop --json` reports the real status** (`acked`/`delivered`) of the
  row it just consumed instead of `pending`/`unread`.

## [0.1.0-alpha.32] — 2026-11-06

### Added

- **Driver tasks.** Tag a task `driver` (offered as an intake question,
  or `flow update task <slug> --tag driver` mid-session) and it owns its
  outcome end to end: its session gets a stronger `flow DRIVER task`
  block that hands any self-contained work (implementation, research,
  debugging, fix + PR, scans) to `flow auto` children instead of harness
  subagents, keeps decisions with the user, never idles, and ends turns
  with a numbered "Needs from you" list. Regular bound tasks keep the
  light delegation block. Drivers show as `◆driver` in `flow list`
  (`"driver": true` in json), `role: driver` in `flow show task`, and
  `[driver]` in the per-prompt anchor.
- **`flow do --here` prints the role block**, so a session bound
  mid-flight (missed SessionStart) gets the driver or delegation context
  immediately. Tagging/untagging the bound task as driver does the same.
- **Dead children notify their driver.** When a parented auto run ends
  `dead`, flow posts a crash notice to the parent's inbox; previously a
  crashed child went silent.

## [0.1.0-alpha.31] — 2026-11-02

### Added

- **Driver sessions delegate deterministic subtasks to auto children.**
  The SessionStart hook now gives a bound, human-driven session a short
  `flow driver delegation` block: carve scans, audits, fact-finding,
  repro debugging, bulk passes and fix + PR work off to headless children
  without asking, keep design and decisions inline, and leave live/prod
  applies to the driver. Auto runs (marked by a new `FLOW_AUTO_RUN` env
  var or a live auto run on the bound task) never get it. Skill: new
  section 4.4a plus `references/delegation.md`.
- **`flow auto "<name>" --brief <file|->`.** One shot for add task +
  write brief + `flow do --auto`, with the same parent, project and
  auto-watch as `flow add task`. Refuses without a brief, and inside an
  auto run (no grandchildren).
- **Auto child result contract.** A child with a parent writes its
  findings as an update note on its own task and names it in its final
  `flow message user/<parent>`; it is told not to spawn children itself.
- **Parents auto-watch the tasks they spawn.** `flow add task` from a
  bound session now also subscribes that session (`user/<parent>`) to the
  new task and prints `(user/<parent> now watches <child>)`.
- **Spawned auto runs report to their parent.** The `flow do --auto`
  prompt for a task with a parent authorizes and asks the child to `flow
  message user/<parent>` at milestones and when done or blocked.
  Parentless tasks keep the old "message no one unless the brief says so"
  rule.
- **`flow do --auto` parent reminder.** Launching a child with a parent
  prints whether the parent watches it and the inbox Monitor recipe.

### Fixed

- **`flow add task --mkdir` without `--work-dir` now gives the task a
  fresh workspace.** It used to be silently ignored, so the task fell back
  to the project's work_dir, including a project inherited from the parent
  task, and ran inside that repo. `--mkdir` alone now creates
  `~/.flow/tasks/<slug>/workspace` and uses it (the project link is kept).
  `flow add task` also prints the chosen `work_dir` and its source (`from
  project "<slug>"`, `new workspace`, or the explicit path). `flow update
  task --mkdir` without `--work-dir` is a usage error.
- **Monitor listener recipe.** The SessionStart hook, SKILL.md and
  `references/messaging.md` told agents to arm `Monitor(...,
  persistent: true)` with "no re-arming ever". Claude Code's Monitor has
  no `persistent` param and requires `timeout_ms` (max 1800000). The
  recipe now passes `description` + `timeout_ms: 1800000`, says to re-arm
  on the expiry notice, and notes Monitor may need loading via ToolSearch.
- **SessionStart hook re-fires after compaction.** The Claude hook matcher
  is now `startup|resume|compact`, so a compacted session gets its task
  context and listener discipline back. Re-running `flow init` (or `flow
  skill install`) migrates an existing `startup|resume` entry in place
  without duplicating it. Codex has no compact event and is unchanged.

## [0.1.0-alpha.30] — 2026-11-02

### Added

- **Rex terminal backend.** `flow do` run inside
  [Rex](https://www.superlogical.com/rex) (`$REX_SESSION` set or
  `TERM_PROGRAM=rex`, or `FLOW_TERM=rex`) opens the task in a new Rex tab.
  Previously Rex users fell through to the iTerm backend. An already-open
  task's tab is found in any Rex session and focused; switching the Rex
  app to another session needs **Remote Control** on in Rex settings, and
  without it flow prints which session the tab is in. Commands over 512
  bytes (the bootstrap prompt) go through a self-deleting temp script the
  tab sources, because a just-started shell on macOS drops typed lines
  over 1024 bytes, Enter included.
- **Project terminal groups.** `flow update project <ref> --terminal-group
  <name>` / `--clear-terminal-group` sets where `flow do` opens the
  project's task tabs; `flow show project` shows it. For Rex the name is a
  session label, created if missing. Ungrouped projects and floating tasks
  open where `flow do` ran; other terminals ignore the group. Existing DBs
  gain the nullable `projects.terminal_group` column on open.

### Fixed

- **Rex: `flow do` now actually shows the task's tab.** Focusing an open
  task's tab, or opening a new one, in the current Rex session reported
  success but left the app on the previous tab: `rex focus` and `rex
  window new` only set the server's active window, and the Rex app keeps
  showing its own selection. flow now always asks the app to select the
  tab (as it already did for other sessions); this needs Remote Control
  on in Rex settings.

## [0.1.0-alpha.29] — 2026-10-28

### Added

- **Spawned tasks inherit their parent's project.** `flow add task` run
  without `--project` from a session bound to a task now places the new
  task in that task's project (and inherits the project work_dir, same as
  `--project`). An explicit `--project` still wins. Previously, tasks an
  agent fanned out landed with no project and vanished from project views.
- **Spawned tasks record their parent.** `flow add task` run from a
  session bound to a task stores that task as `parent_slug` on the new
  task and prints `(parent: "<slug>")`. `flow show task` shows `parent:`
  on the child and `spun_off:` with the child slugs on the parent. Tasks
  created from an unbound session have no parent. DBs that already carry
  a legacy `parent_slug` column are reused as is.
- **`flow update task <ref> --project <slug>` / `--clear-project`** to move
  a task between projects or make it floating. work_dir is not changed, so
  an attached session keeps working.

### Fixed

- **`flow do --auto` re-runs resume instead of dying.** Re-running auto on a
  task whose session already ran failed with "Session ID already in use";
  it now continues the session (`claude --resume`), so a paused auto keeps
  its context.
- **Codex hooks see the bound session.** Codex passes its thread id to hooks
  only in the stdin payload, not `$CODEX_THREAD_ID`, so every hook in a bound
  Codex session treated it as unbound. Hooks now read `session_id` from the
  payload, falling back to the env var.

## [0.1.0-alpha.28] — 2026-09-07

### Added

- **Mail-model inbox.** The message bus adopts unread/read ("mail")
  nomenclature and gains read-side reach: `flow inbox --all` lists everything
  still retained (read + unread) with per-message status; `flow inbox read
  <id>` shows and acks one specific message out of `pop`'s oldest-first order;
  and `flow inbox pop --wait --keep-unread` is the reader/relay wake primitive
  — it returns newly arrived mail without acking it (claims it `delivered` so
  it neither re-loops nor can be swept), so a forwarder is woken without
  consuming a message it only relays. `flow message … --reply-to <id>` stamps
  a parent message id so a routed reply carries lineage (validated at send
  time), and the receiver is shown which message it answers. Skill §4.18 and
  `references/messaging.md` are rewritten around the two real purposes
  (reach-out-to-user vs peer-collab) with two Monitor recipes (consumer
  `pop --wait` vs reader `pop --wait --keep-unread`).

### Changed

- **`flow message` body cap raised 200 → 500 chars** (non-breaking; short
  messages unaffected).
- **`flow message` argument parsing is now order-independent and typo-safe**
  ([#95](https://github.com/Facets-cloud/flow/pull/95) by
  [@anshulsao](https://github.com/anshulsao)). The body may be positional or
  `--body "<text>"`, and `--urgent` / `--body` / `--reply-to` may appear in any
  order; an unknown `--flag` is now rejected with an error instead of being
  silently stored as the message body.
- **Headless `flow do --auto` guidance:** agents should post regular progress
  via `flow message user` / `flow broadcast` as milestones land — a silent
  unwatched run looks stuck.

## [0.1.0-alpha.27] — 2026-09-02

### Added

- **Message bus: `flow message` / `flow broadcast` / `flow watch` / `flow inbox`.**
  Sessions call for the user's attention, message each other's tasks, and
  broadcast one-liners to watchers — queued in flow.db, CLI-only (no
  notification UI; script your own on `flow inbox due`). Directed messages to
  a human stay pending on an escalating notify schedule (1m→30m cap) until
  answered; the user's reply in the sending session acks automatically and the
  agent is told how long it waited (`flow inbox stats` aggregates). Broadcasts
  fan out on write to current watchers of the task, its project, or its
  assignee and never interrupt. `flow inbox pop` atomically claims the oldest
  message (exactly-once under concurrent consumers); `pop --wait` blocks until
  mail arrives — the canonical agent listener is one persistent Monitor loop
  (`while true; do flow inbox pop --wait --timeout 300 --json || true; done`).
  `--as <assignee>` consumes any human queue (`--as self` from inside a bound
  session; other assignees for monitor/transport workers). Hooks are strictly
  inform-only (pending counts; they never consume mail): SessionStart also
  teaches the listener discipline, UserPromptSubmit carries the ack contract,
  and a new Stop hook nudges watched tasks to broadcast (30m→4h decline
  backoff, `stop_hook_active` loop guard; needs Claude Code ≥ v2.1.163).
  Retention is row-count based (newest 1000 rollable rows; pending directed
  messages never expire) and task close-out cleans the task's bus footprint.
  Skill: new §4.18 plus `references/messaging.md`.

## [0.1.0-alpha.26] — 2026-08-17

### Added

- **Codex harness support.** Tasks can now launch and resume Codex threads,
  persist their harness and transcript path, install the flow skill and
  SessionStart hook under `~/.codex`, and use Codex for transcript rendering
  and close-out sweeps. `flow do <task> --harness codex` explicitly chooses
  Codex for a task's first session; a task with an existing session remains
  pinned to its original harness and cannot be transferred implicitly.
  This implementation builds on the Codex-session groundwork from
  [#22](https://github.com/Facets-cloud/flow/pull/22) by
  [@sillanaresh](https://github.com/sillanaresh).

### Changed

- **Skill token footprint cut ~55% via progressive disclosure.** The flow
  skill's `SKILL.md` is loaded resident by the Skill tool and re-billed as
  cached tokens on *every* turn, making it the dominant contributor to
  flow's per-session cost (~28K tokens, and multiplied across a long
  session). The skill is now a **lean resident core** (~50 KB, down from
  ~111 KB / ~27.7K → ~12.6K tokens) plus twelve on-demand
  `references/*.md` files that hold rarely-needed workflows (playbooks,
  owners, upgrade, weekly review/archive, tagging, session-binding
  detail, project intake, first-run setup, brief templates, the work_dir
  recipe, cross-task transcripts & field-edit semantics). The core keeps a
  one-line trigger pointing at each reference, so the model loads a
  workflow's full text only when it's actually needed — paid once, not
  every turn. No workflow content was removed; sections were relocated and
  the resident prose tightened. The embed changed from a single
  `//go:embed skill/SKILL.md` to the whole `skill/` directory, and
  `Harness.InstallSkill` now writes the tree (`SKILL.md` + `references/`)
  under `~/.claude/skills/flow/`. New guards: `TestSkillCoreIsLean` caps
  the resident core, `TestSkillReferencesAreReachable` forbids orphan
  references, and content assertions run against the full corpus so a
  future relocation can't silently drop a section.

## [0.1.0-alpha.24] — 2026-07-06

### Added

- **UserPromptSubmit hook — bound-session drift/close-out anchor.** In a
  Claude session bound to a flow task, `flow hook user-prompt-submit`
  injects a tiny (~45-token) per-prompt anchor naming the task and
  re-running the skill's lifecycle-transition checks: if the prompt is
  unrelated work it offers a new task (§4.11), and if the prompt signals
  the task is finished it offers to close it out (§4.7). Unbound sessions
  are a pure no-op. This is distinct from — and not a revival of — the
  per-prompt *unbound* skill nudge retired in v0.1.0-alpha.7: that one
  duplicated the SessionStart hint, whereas drift and close-out are
  per-prompt signals SessionStart structurally cannot catch. Both
  `flow skill install` and the auto-upgrade path now install the hook
  (leaving any unrelated user-defined hooks in the same event untouched).

## [0.1.0-alpha.22] — 2026-06-24

### Added

- **`flow stats` — local usage & ROI analytics.** A new read-only command
  that mines your own flow history (harness session transcripts, the task
  DB, and the on-disk KB/updates) to show how much context flow has
  re-established for you without re-typing: context recalls broken down by
  kind (resume · reference · cross-task · kb), tokens processed, tasks
  shipped, KB facts, automation runs, and estimated time/$ saved. Ground-
  truth counts are exact; time/token figures are estimates.
  - `flow stats` (all-time terminal report); `--since all|<N>d|RFC3339`
    (window); `--project <slug>` (scope to one project).
  - **Shareable cards.** `flow stats --card` writes a flow-branded HTML
    card; `flow stats --png` renders the same card to a self-contained PNG
    with no browser or runtime dependency (pure-Go drawing via
    `fogleman/gg` + embedded fonts; CGO stays off — costs ~+1.27MB binary).
    The PNG card is flow-branded — embedded wordmark logo, gradient hero
    number, dark palette. `--out <path>` overrides the default
    `<flow-root>/stats-card.{html,png}`.
  - **Estimates are tunable and grounded.** Savings figures derive from an
    optional `~/.flow/stats.json` (built-in defaults apply when absent, so
    create it only to override); context-token savings are file-size-
    grounded. A derived `~/.flow/stats-cache.json` (keyed by mtime+size)
    keeps re-scans cheap — safe to delete; gitignore it if you track
    `~/.flow` in git.

## [0.1.0-alpha.21] — 2026-06-11

### Added

- **Owners — autonomous, self-prompting controllers (`flow owner`).** A new
  durable primitive that takes ongoing responsibility for an outcome:
  re-wakes on its own, re-evaluates, and acts until done — vs. the one-shot
  `flow do --auto`. An owner is **not** a long-running session; it is state
  (a `charter.md` operating manual + a journal + a clock). Each tick is a
  *fresh headless run* that reads its charter and journal, **orchestrates**
  (routes work through tasks/playbook-runs that self-close with the
  `flow done` KB sweep — it never executes work inline), parks human
  decisions as `question`-tagged tasks, **self-paces** its next wake, and
  journals. Cheaper and more durable than keeping a mind alive between
  events.
  - Commands: `flow add owner "<name>" --work-dir <p> [--every <dur>]
    [--slug] [--project] [--mkdir]`; `flow owner list | show <slug> |
    start | pause | tick [--auto] | next (--in|--at) | retire [--delete]`.
    `list`/`show` also as verb-first aliases `flow list owners` /
    `flow show owner <slug>`.
  - **Tags, not new tables** — owner↔task linkage and the human-question
    marker reuse the tag system (`owner:<slug>`, `question`);
    `flow add task --tag` and `flow list tasks --tag` are now repeatable
    (intersection).
  - **Self-paced scheduling** — each tick sets its own next wake; `--every`
    is a fallback heartbeat floor (default 24h). Overdue ticks (e.g. after
    the laptop sleeps) fire once on wake, never stack.
  - **Event-driven owners (advanced)** — for a bounded reactive window a
    tick can dispatch a watcher task (Monitor tool) that fires a focused
    `flow owner tick --auto` on an event, then exits; the manual `--auto`
    tick is overlap-guarded.
  - **No daemon / no OS-specific scheduler code** — flow ships only
    `flow owner tick-due`; the recurring heartbeat is a launchd (or
    systemd/cron) agent the flow skill sets up once per host.
  - Live tick indicator (`tick_pid`/`tick_started`) with overlap guard,
    dead-/stale-pid reconciliation, and targeted-column writes that commute
    across the scheduler and the detached tick (no lost updates).

## [0.1.0-alpha.20] — 2026-06-10

### Fixed

- **`$FLOW_TERM=bg` spawn could fail to capture the session id.** The
  `claude agents --json --all` lookup that resolves a freshly-spawned bg
  session's id had a 5s timeout, but immediately after `claude --bg` the
  daemon is busy registering the new agent and the query routinely takes
  ~10s — so the spawn errored (`signal: killed`) and rolled back, leaving
  an orphaned agent. The backstop timeout is now 30s (it only guards
  against a genuinely stalled daemon, not normal post-spawn latency).
  Fixes bg spawn introduced in alpha.19.

## [0.1.0-alpha.19] — 2026-06-10

### Added

- **Terminal-free background-agent spawn backend (`$FLOW_TERM=bg`).** Set
  `FLOW_TERM=bg` and `flow do <task>` launches the session as a Claude Code
  **background agent** (Agent View, `claude agents`) instead of opening a
  terminal tab — for users who live in the Agent View. flow spawns
  `claude --bg --name "<project>/<task>" <prompt>` (in the task's
  `work_dir`), parses the launch banner, and resolves the **real**
  session id via a single `claude agents --json --all` lookup — so a
  `--bg`-injecting `claude` alias no longer defeats flow's session-id
  binding (flow captures the harness-minted id instead of recording a
  phantom one). Re-running is idempotent: a still-live session is reported
  as open in the Agent View; a not-running or removed one is brought back
  via `claude --bg --resume` (which inherits the prior conversation under
  a new id, so flow re-records it). `flow show` / `flow list` surface live
  bg status (and `flow transcript` resolves a bg session's jsonl by
  globbing the session id, handling the git-worktree relocation case).
  Background mode is Claude-only; pointing `FLOW_TERM=bg` at a task pinned
  to another harness fails cleanly rather than silently opening a tab.

## [0.1.0-alpha.18] — 2026-06-08

### Added

- **`flow do --auto` / `flow run playbook --auto` — autonomous, headless
  background runs.** Instead of opening a terminal tab for a human to
  drive, `--auto` launches a detached supervisor (`flow __auto-exec`,
  hidden) that runs the task's harness headlessly — pinned to the
  pre-allocated session id, cwd at `work_dir`, stdout/stderr captured to
  `tasks/<slug>/auto-runs/<timestamp>.log` — and returns immediately. The
  session works end to end on best judgment (no `AskUserQuestion`,
  persisting toward a closeable state rather than giving up early) and
  calls `flow done` on **itself** when the brief's *Done when* is met,
  which still fires the close-out KB/project sweep. `--auto` implies
  `--dangerously-skip-permissions` (no human to approve tool calls) and
  accepts `--with` / `--with-file` for a one-off directive layered on the
  brief; `--auto` + `--here` is rejected. The headless-with-session-id
  invocation is a third harness execution shape, added to the harness
  interface as `AutoRunArgv` — claude implements it; codex/gemini inherit
  auto mode by implementing the one method. A per-run status —
  `running → completed | dead`, with read-time pid reconciliation so a
  crashed supervisor surfaces as `dead` — shows in `flow show task` and a
  dedicated `AUTO` column in `flow list tasks` (a running row shows the
  pid). New nullable `tasks` columns: `auto_run_status`, `auto_run_pid`,
  `auto_run_started`, `auto_run_finished`, `auto_run_log` (additive
  migration). Non-blocking hardening follow-ups are tracked in
  [#68](https://github.com/Facets-cloud/flow/issues/68).
  ([#67](https://github.com/Facets-cloud/flow/pull/67) by
  [@anshulsao](https://github.com/anshulsao))

### Changed

- **Hardened iTerm2 tab spawning.** Raises the file-descriptor `ulimit`
  before spawning and uses more robust AppleScript quoting, preventing
  tab-spawn failures under constrained descriptor limits or when the
  command contains characters that tripped the previous quoting.
  ([#64](https://github.com/Facets-cloud/flow/pull/64) by
  [@ishaankalra](https://github.com/ishaankalra))

## [0.1.0-alpha.17] — 2026-05-29

### Fixed

- **`flow transcript` elided pre-bind work on retrospective `--here`
  binds, silently starving the close-out KB sweep.** `flow transcript`
  filtered out every jsonl entry before `tasks.session_started`, on the
  assumption that `session_started` ≈ the conversation's start. That
  holds for `flow do` spawns (the UUID is pre-allocated, so the first
  message lands just after `session_started`) but breaks for a
  retrospective `flow do --here` bind: there `session_started` is
  stamped at *bind time*, after all the real work. The cutoff then
  dropped the entire conversation, so the `flow done` close-out sweep
  mined an empty tail and wrote nothing to the KB — silent knowledge
  loss. Hit live on 2026-05-29 (task `cp-mgmt-skill`), whose whole
  session had to be hand-distilled into the KB. The fix removes the
  time cutoff entirely: `flow transcript` (and therefore the sweep)
  now always renders the full session. An over-inclusive sweep was
  already the documented preference over silent data loss; the
  dispatch-chatter-stripping the cutoff bought for early binds was
  deemed not worth the failure mode. `RenderTranscript`'s `cutoff`
  parameter is gone from the harness interface.
  ([#65](https://github.com/Facets-cloud/flow/pull/65) by
  [@rr0hit](https://github.com/rr0hit))

## [0.1.0-alpha.16] — 2026-05-28

### Fixed

- **Migration silently drops `tasks.harness` on older DBs.** The
  session-invariant table rebuild in `migrateTasksSessionInvariant`
  hardcoded `tasks_new`'s DDL and omitted the `harness` column added
  one statement earlier in the same `runMigrations` pass. DBs
  upgrading from a version that predated the rebuild (e.g.
  `v0.1.0-alpha.4` → `v0.1.0-alpha.15`) had `harness` added by
  `ALTER TABLE` and then silently dropped by the rebuild that
  recreates `tasks` without listing it. Symptom: every subsequent
  `SELECT` using `TaskCols` errored with `no such column: harness`,
  making `flow list tasks` and most other commands unusable after
  upgrading to alpha.15. Fix adds `harness TEXT` to `tasks_new`'s
  DDL and to both column lists in `INSERT INTO tasks_new (...)
  SELECT ... FROM tasks`. Users who already hit the bug recover
  automatically on next upgrade: `columnExists` re-runs the
  `ALTER`, and the rebuild's idempotency guard
  (`strings.Contains(ddl, "session_id IS NOT NULL")`) short-circuits
  because the broken table already carries the CHECK. No data loss
  in either direction — `harness` is nullable with `NULL` = "claude"
  back-compat.
  ([#63](https://github.com/Facets-cloud/flow/pull/63) by
  [@rr0hit](https://github.com/rr0hit))

## [0.1.0-alpha.15] — 2026-05-27

### Added

- **GitHub Pages site.** A static one-page site at
  `https://facets-cloud.github.io/flow/` introducing flow at a glance:
  dark terminal-aesthetic hero, brief-styled (What / Why / Done-when)
  feature sections, four-act demo embedded as MP4 video with poster
  + reduced-motion fallback, inline-SVG diagrams from the README, and
  a one-shot install block. Pure HTML/CSS/vanilla JS, zero build step,
  ~50 KB above the fold. CI workflow (`.github/workflows/pages.yml`)
  force-pushes `site/**` + `docs/demo/**` to a `gh-pages` orphan
  branch on every push to main. **One-time setup after upgrade:**
  Repo Settings → Pages → Source = "Deploy from a branch", Branch =
  `gh-pages` / `/(root)`.
  ([#60](https://github.com/Facets-cloud/flow/pull/60) by
  [@pramodh-ayyappan](https://github.com/pramodh-ayyappan))
- **Pluggable agent harnesses.** Internal refactor that moves
  Claude-specific code behind a 14-method `internal/harness`
  interface, with codex/gemini adapters ready to drop in as one
  line each in `allHarnesses()`. Adds `tasks.harness` (per-task
  adapter pinning; NULL = claude for back-compat) and
  `tasks.session_cwd` (fixes a pre-existing `flow transcript`
  not-found for `--here`-bound sessions started in a directory ≠
  `task.work_dir`; session identity is now keyed on
  `(cwd, session_id)` to match claude's on-disk layout). Ambient
  harness detection probes `$CLAUDE_CODE_SESSION_ID` /
  `$CODEX_THREAD_ID` / `$GEMINI_SESSION_ID`; defaults to claude.
  `flow do --here --force` on a task pinned to a different harness
  switches the pinning alongside the session rebind, with a
  warning that the prior transcript is orphaned. Schema changes
  are additive and nullable — no backfill, no behavior change for
  existing rows.
  ([#58](https://github.com/Facets-cloud/flow/pull/58) by
  [@rr0hit](https://github.com/rr0hit))
- **Focus existing tab on `flow do`.** When the task's `session_id`
  is already running, `flow do <task>` switches to the existing tab
  instead of erroring with the "use `--force`" message. Implemented
  via `spawner.FocusSession` with per-backend implementations across
  iTerm2, Terminal.app, and zellij — each maps the running claude
  PID back to a tab/pane and selects it. Exits 0 with `Already open:
  <slug> — switched to existing tab` on focus; preserves the old
  error on focus miss so `--force` semantics are unchanged. Warns on
  stderr when more than one claude process is detected for the same
  UUID (prior `--force`, or a manual `claude --resume`).
  ([#28](https://github.com/Facets-cloud/flow/pull/28) by
  [@pa](https://github.com/pa))

### Changed

- **README — Claude shell aliases.** New "Optional: Claude shell
  aliases" subsection in Install with two aliases: `claude` →
  `claude --dangerously-skip-permissions --bg` (skip per-tool prompts,
  run in background) and `ca` → `command claude agents` (Claude
  agents-mode shortcut; `command` bypasses the first alias so the
  `agents` subcommand sees a clean argv). Source two lines to enable
  agents mode without typing the flag each time.
  ([#57](https://github.com/Facets-cloud/flow/pull/57) by
  [@rr0hit](https://github.com/rr0hit))

## [0.1.0-alpha.14] — 2026-05-18

### Added

- **`flow do --with` / `--with-file`.** Inject a one-shot instruction
  as the resumed/started session's first user message (prefixed with
  `[via flow do --with]` so the model can distinguish injected from
  typed input). `--with-file <path>` points the session at a file
  (`read instructions at <abs-path>`) instead of embedding contents —
  no size limits. `--with` on a `done` task auto-rolls it back to
  in-progress. Rejected in combination with `--here` (no spawned
  session to inject into). `flow run playbook <slug>` accepts the same
  flags. The lane for nudging parked tasks and feeding ad-hoc
  instructions to scheduled playbook runs without opening the tab.
  ([#50](https://github.com/Facets-cloud/flow/pull/50) by
  [@anshulsao](https://github.com/anshulsao))
- **kitty as a first-class spawn backend.** `flow do` opens new tabs
  in kitty via `kitty @ launch --type tab` when invoked from a kitty
  shell. Requires `allow_remote_control yes` in kitty config.
  ([#37](https://github.com/Facets-cloud/flow/pull/37) by
  [@unni-facets](https://github.com/unni-facets))
- **Warp as a first-class spawn backend.** `flow do` opens new tabs
  in Warp when invoked from a Warp shell (`TERM_PROGRAM=WarpTerminal`).
  Uses `warp://action/new_tab` to open the tab and osascript to
  keystroke a self-deleting bootstrap script, since Warp has no
  AppleScript dictionary or command-running CLI. Requires macOS
  Accessibility for Warp.
  ([#46](https://github.com/Facets-cloud/flow/pull/46) by
  [@swapnildahiphale](https://github.com/swapnildahiphale))
- **Ghostty as a first-class spawn backend.** `flow do` opens new
  tabs in Ghostty when invoked from a Ghostty shell.
  ([#53](https://github.com/Facets-cloud/flow/pull/53) by
  [@cyphernext](https://github.com/cyphernext))
- **`FLOW_TERM` env override.** Set
  `FLOW_TERM=warp|iterm|terminal|zellij|kitty|ghostty` to force a
  specific spawn backend regardless of `$TERM_PROGRAM`. `$ZELLIJ`
  still wins; unrecognized values fall through to `$TERM_PROGRAM`
  detection.
  ([#46](https://github.com/Facets-cloud/flow/pull/46))
- **`flow run playbook --here`.** Bind THIS Claude session to a
  playbook-run task without spawning a new tab — mirrors `flow do
  --here` for run-tasks. Includes a close-out sweep refactor.
  ([#48](https://github.com/Facets-cloud/flow/pull/48) by
  [@vishnukv-facets](https://github.com/vishnukv-facets))

### Changed

- **`flow list` rendering.** Tabwriter-aligned columns,
  `--format json|tsv` for machine-readable output, ANSI color when
  stdout is a TTY.
  ([#44](https://github.com/Facets-cloud/flow/pull/44) by
  [@unni-facets](https://github.com/unni-facets))
- **README wordmark logo.** Theme-aware SVG logo at the top of
  the README.
  ([#35](https://github.com/Facets-cloud/flow/pull/35) by
  [@pa](https://github.com/pa))

### Fixed

- **flowdb concurrent-open race.** `busy_timeout` is now applied at
  `OpenDB` time so concurrent opens don't race the pragma.
  ([#36](https://github.com/Facets-cloud/flow/pull/36) by
  [@pa](https://github.com/pa))
- **e2e spawner override leak.** Pin `spawner.Override` in the e2e
  test so a real kitty tab isn't spawned during CI.
  ([#42](https://github.com/Facets-cloud/flow/pull/42) by
  [@unni-facets](https://github.com/unni-facets))

## [0.1.0-alpha.8] — 2026-05-09

### Added

- **zellij as a first-class spawn backend.** `flow do` now opens new
  tabs inside the current zellij session when `$ZELLIJ` is set, via
  `zellij action new-tab` + `zellij action write-chars`. Behavior is
  unchanged for non-zellij users — selection priority is `$ZELLIJ` →
  `Apple_Terminal` → `iTerm.app` → iTerm-default. Requires zellij ≥
  0.40. Embedded skill (`SKILL.md`) wording neutralized from
  "iTerm tab" to "terminal tab" so it reads correctly across all
  backends; the Terminal.app Accessibility section stays backend-specific.
  ([#21](https://github.com/Facets-cloud/flow/pull/21) by
  [@pa](https://github.com/pa))

## [0.1.0-alpha.7] — 2026-05-09

### Removed

- **UserPromptSubmit hook.** Per-prompt skill nudge in ad-hoc Claude
  sessions retired — the ~200 words of `additionalContext` injected
  on every user prompt cost more in tokens than it returned in
  marginal §4.14 reliability over the SessionStart hook alone. The
  command itself (`flow hook user-prompt-submit`) is now a permanent
  no-op so any stale entry left behind in older `~/.claude/settings.json`
  files doesn't error; both `flow skill install` and the auto-upgrade
  path actively remove the entry, leaving any unrelated user-defined
  hooks in the same event untouched.

## [0.1.0-alpha.6] — 2026-05-08

### Added

- **Free-form tags on tasks.** New `task_tags(task_slug, tag,
  created_at)` table; values normalized lowercase + trimmed. Add via
  `flow update task <ref> --tag <t>` (repeatable, idempotent), remove
  via `--remove-tag`, wipe via `--clear-tags`. Filter task listings via
  `flow list tasks --tag <t>`. Aggregate listing via `flow list tags`
  (distinct tags + per-tag task counts) so tag vocabulary stays
  consistent over time.
- **Assignee on tasks.** `tasks.assignee TEXT`. Set at create time via
  `flow add task --assignee <name>`; post-creation via `flow update
  task --assignee` / `--clear-assignee`. NULL = self (default);
  non-null renders as `[@name]` in list/show output.
- **Live-session detection.** `flow list tasks` and `flow show task`
  mark `[live]` next to tasks whose `session_id` matches a running
  Claude process (parsed from `ps`). `flow do <ref>` refuses to spawn
  a duplicate when the task's session is already running elsewhere;
  `--force` overrides.
- **`flow find-session <marker>`.** Scans
  `~/.claude/projects/*/*.jsonl` for a marker and prints the matching
  session UUID — the reliable in-flight session-ID capture path.
  Errors deterministically on zero or multiple matches.
- **`flow update project <ref> --priority`.** Project priority is now
  editable after creation.
- **Reverse status transitions.** `flow update task <ref> --status
  in-progress` works on `done` tasks, letting `flow do` reopen them.

### Changed

- **`flow update task` is now the canonical lane for all in-place
  field edits.** New flags: `--status`, `--priority`, `--assignee` /
  `--clear-assignee`, `--due-date` / `--clear-due`, `--waiting` /
  `--clear-waiting`, repeatable `--tag` / `--remove-tag`,
  `--clear-tags`. The existing `--session-id` and `--work-dir`
  escape hatches stay.
- **Close-out sweep prompt rewritten with two-tier discipline.** KB
  step is strict — default = write nothing; three bars (durable /
  surprising / future-relevant); distill the essence rather than
  quote-dump (deliberate departure from §4.10 real-time scoop). The
  project-log step is more permissive — narrative is fine when the
  session moved the project forward. Floating-task prompts omit
  project-update concepts entirely.
- **Skill (`SKILL.md`).** New §4.16 (binding an in-flight session to
  a task via marker-grep). New §4.16a (tagging — vocabulary
  discipline rule that says read `flow list tags` before inventing).
  §4.2 intake gets an optional tag step at the end (offers existing
  tags via multi-select AskUserQuestion) and a subtle
  retrospective-capture hint pointing at §4.16. §4.6 waiting
  workflow rewired through `flow update task --waiting`. Cheat sheet
  rewritten.

### Removed

- **Legacy field-setter mini-commands consolidated into
  `flow update task`:** `flow priority`, `flow due`, `flow waiting`,
  `flow assignee`, `flow tag`, `flow tags`. The aggregate listing
  for tags moved to `flow list tags`. One canonical verb for
  in-place edits — fewer commands to learn, no parallel paths for
  the same field.

## [0.1.0-alpha.1] — 2026-05-04

Initial public release.

### Added

- **Tasks and projects.** `flow add task` / `flow add project` with
  interview-driven intake; SQLite metadata at `~/.flow/flow.db`.
- **Knowledge base.** Five markdown files
  (`user`, `org`, `products`, `processes`, `business`) under
  `~/.flow/kb/`, surfaced in every task/project context.
- **Sessions.** `flow do <task>` pre-allocates a session UUID and spawns
  a Claude Code session in a dedicated iTerm tab. Resume with the same
  command.
- **Progress notes.** Append-only markdown logs under each task and
  project (`updates/YYYY-MM-DD-*.md`).
- **Playbooks.** `flow add playbook` + `flow run playbook <slug>` for
  reusable, snapshotted run definitions.
- **Transcripts.** `flow transcript <task>` produces a readable
  conversation transcript from a task's Claude session jsonl.
- **Manual repair.** `flow update task --session-id … --work-dir …` for
  cases when the DB drifts from reality.
- **Embedded skill.** `~/.claude/skills/flow/SKILL.md` — natural-language
  interface to flow commands, installed by `flow init`.
- **SessionStart hook.** Re-injects task brief, updates, and CLAUDE.md
  context on every session resume.
- **`flow --version`.** Build-time `-ldflags '-X main.version=…'`
  populated from `git describe`.
- **Auto skill upgrade.** Released binaries detect a version bump and
  refresh the skill + hook on next invocation; `dev` builds opt out.
- **Prebuilt binaries.** Darwin arm64 + amd64 published on the GitHub
  Releases page.
- **CI.** `.github/workflows/ci.yml` runs `go vet` + `go test ./...`
  against `macos-latest` and `ubuntu-latest`.
- **License.** MIT.

[Unreleased]: https://github.com/Facets-cloud/flow/compare/v0.1.1...HEAD
[0.1.1]: https://github.com/Facets-cloud/flow/releases/tag/v0.1.1
[0.1.0-alpha.24]: https://github.com/Facets-cloud/flow/releases/tag/v0.1.0-alpha.24
[0.1.0-alpha.20]: https://github.com/Facets-cloud/flow/releases/tag/v0.1.0-alpha.20
[0.1.0-alpha.19]: https://github.com/Facets-cloud/flow/releases/tag/v0.1.0-alpha.19
[0.1.0-alpha.18]: https://github.com/Facets-cloud/flow/releases/tag/v0.1.0-alpha.18
[0.1.0-alpha.17]: https://github.com/Facets-cloud/flow/releases/tag/v0.1.0-alpha.17
[0.1.0-alpha.16]: https://github.com/Facets-cloud/flow/releases/tag/v0.1.0-alpha.16
[0.1.0-alpha.15]: https://github.com/Facets-cloud/flow/releases/tag/v0.1.0-alpha.15
[0.1.0-alpha.14]: https://github.com/Facets-cloud/flow/releases/tag/v0.1.0-alpha.14
[0.1.0-alpha.8]: https://github.com/Facets-cloud/flow/releases/tag/v0.1.0-alpha.8
[0.1.0-alpha.7]: https://github.com/Facets-cloud/flow/releases/tag/v0.1.0-alpha.7
[0.1.0-alpha.6]: https://github.com/Facets-cloud/flow/releases/tag/v0.1.0-alpha.6
[0.1.0-alpha.1]: https://github.com/Facets-cloud/flow/releases/tag/v0.1.0-alpha.1
