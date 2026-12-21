# flow upgrade notes — what changed for a running session

> Loaded on demand from the flow skill's resident core (SKILL.md). Read it
> when a `[flow-upgrade]` notice says flow was upgraded while your session
> was running. Newest first; act on every entry newer than the version you
> started on (if that version is unknown, the newest entry). Then re-load
> the flow skill: SKILL.md and its references changed with the binary.
>
> Each section is a release tag (`## Unreleased` until it ships). Only
> changes that alter how an agent should behave belong here.

## Unreleased

- Use subcommand help for flags. The skill distinguishes tabs, attachable background sessions, and unattended runs. Write the result before closure because the close-out sweep is best effort. Keep broadcast activity out of user-facing replies.
- At startup, read every task update, then the project brief and last 3 project updates listed. Search the full project list for older notes relevant to the task or an earlier decision.
- Follow the session mode before asking. Interactive sessions use a question tool or chat, auto runs decide within the brief and report blockers, and owner ticks dispatch work.
- Use `flow add task --tag` or `flow update task --tag` to add task tags. For recent playbook activity, use `flow list tasks --kind playbook_run --include-done --since <date>`.
- `flow message` to a done or archived task now errors. Use `flow message <assignee>/<task> "<body>" --wake` to request a resume for an in-progress task that is Down.
- For timed or external waits, prefer `flow remind` and end the turn after arming it.
- Use `flow remind in 30m --with "<instruction>"` for a one-shot task wake. Done tasks reopen when the reminder rings.
- Use `flow remind when '<cmd>' --matches '<regex>' --with '<instruction>'` to wake when a successful shell check matches.

## v0.1.11

- Antigravity trusts the exact workspace Flow creates for a task before launching it.
- Use `flow stop <task>` to stop a verified session while keeping its task open. Use `flow done --stop <task>` to stop after the sweep. Plain `flow done` keeps the session running.

## v0.1.10

- Mail can wake an idle Antigravity task in an unattached Flow-owned tmux pane when its input is empty. An occupied or busy pane receives mail through the existing hooks.

- Codex and Antigravity tasks support `flow do --bg` in a Flow-owned tmux server. Run `flow do <task>` to attach to its live pane. Explicit wake resumes a Down task on the same conversation. Both harnesses check workspace trust before hosting. Codex also checks hook trust.

- `flow message --wake` resumes Down auto tasks on their pinned harness. Check `flow wake log [<task>]` for wake outcomes. Closing a task bounces its unread directed mail.

## v0.1.8

- Background resume reads pending mail immediately before launch. Claude's
  fallback waiter exits silently when the Flow executable changes on disk.

- **Task mail arrives inline.** Act on the message bodies in wake and hook
  notices. Pop only when a notice asks for it. `FLOW_WAKE_INLINE=off`
  preserves count-only delivery.
- The `bus:no-auto-wake` task tag disables automatic mail wakes only:
  pushes, the Claude rewake waiter and retries, Stop blocks, PreToolUse
  notices, SessionStart and UserPromptSubmit inbox counts, and the
  unread-mail-while-idle Stuck nudge. Mail stays pending for
  `flow inbox pop`. Anyone can still wake the task explicitly with
  `flow wake <slug> --notice-file <file>`, which pushes the file's text
  through the task's live harness Waker.

## v0.1.6

- **Failed turns read Stuck.** When an API error ends a turn (e.g. a usage
  limit), `flow status` shows `Stuck · turn failed <ago>: <error> (<message>)`
  instead of Working. It stays that way until a new turn starts. A
  supervisor that sees this should wait for the limit to reset before it
  retries, not nudge right away. A session whose recorded pid was reused
  reads Down.

## v0.1.5

- **Driver prompt reminder.** On every prompt, tasks whose brief says
  `Role: driver` or that have child tasks get a one-line reminder to stay
  available for the user and delegate to auto children. Plain tasks do not.

## v0.1.4

- **Session STATE.** `flow status [<slug>]` (and a `state:` line in `flow
  show task`, a STATE column in `flow list tasks`) reports each task's
  session as Working / Waiting / Idle / Stuck / Down / Done / Backlog, from
  hook events every harness now records (PostToolUse is installed again for
  this). A supervisor nudges on held states: if you end a turn on purpose,
  report the wait (an ask, `--waiting`, child tasks) so you read as Waiting,
  not Idle. `flow message <a>/<task> "..." --wake` resumes a recipient whose
  session is Down so it reads its mail. `flow status --json` adds turn
  facts (turn start, origin, open tool + a redacted summary such as `git
  push` — never the raw tool input) for supervisors.
- **FYI and broadcast messages no longer wake an idle session**: they wait,
  unread, for your next turn. Send a plain message when the recipient must
  act now.

## v0.1.3

- **Antigravity (`agy`) is a flow harness** (`--harness antigravity`; an
  agy shell is detected by `$ANTIGRAVITY_CONVERSATION_ID`). The skill
  installs to `~/.gemini/config/skills/flow/` and the hooks ship as a
  flow-owned agy plugin (`~/.gemini/config/plugins/flow/`); the user's own
  `~/.gemini/config/hooks.json` is never edited. In an agy session the
  per-prompt anchor and flow-bus notices arrive as system messages before
  model calls (agy has no UserPromptSubmit event), and the session-start
  reload arrives with the first turn after a `flow do` spawn or resume
  (agy fires SessionStart for new conversations only). Like Codex and
  prx: no inbox listener (`flow inbox pop --wait` is refused), pop in the
  foreground when a notice says mail landed; an auto run's close-out
  sweep is deferred to the supervisor. agy's terminal sandbox (on unless
  launched with `--dangerously-skip-permissions`) can't reach flow's
  state outside the workspace: run every `flow` command with
  BypassSandbox set to true.
- **`flow do <slug> --bg`** spawns or resumes the task as a terminal-free
  background agent (`claude --bg`), the same as `FLOW_TERM=bg`; it can't
  combine with `--auto` or `--here`. `flow do` and `flow run playbook` now
  refuse leftover arguments, including anything after `--`: the old
  `flow do <slug> -- --bg` silently dropped `--bg` and opened a foreground
  tab. Use `--bg` itself; flow forwards nothing to the harness.

## v0.1.2

- **Moving a task that has a session:** `flow update task <slug>
  --work-dir <new> --fresh` detaches the session (kept in history), moves
  the task and drops it to backlog; the next `flow do` starts in the new
  folder. `flow done` does not release a session — never suggest it for a
  move. `flow do --here <slug> --force` from a session started elsewhere
  now takes the task over and moves work_dir to that session's folder.
- `flow update project <slug> --work-dir <path>` exists (new tasks only).
- `flow archive --delete <ref>` permanently deletes a task or an empty
  project; ask the user first.
## v0.1.0

- **Claude Code: flow's hooks now come from the flow plugin** inside the
  skill folder (`~/.claude/skills/flow/`, `flow@skills-dir`), not from
  `~/.claude/settings.json`; flow no longer writes that file. A session
  started before the upgrade keeps its old hooks until it restarts
  (`/reload-plugins` or a restart switches it over); nothing fires twice
  meanwhile. flow removes its old `settings.json` entries by itself only
  when the plugin's own SessionStart runs (proof the plugin loads) and no
  other Claude session flow can see is live; that session needs no
  restart. The strip leaves an FYI in the user's inbox. `flow skill update
  --strip-legacy` forces it (and prints a stderr line). If the plugin never
  loads (older Claude Code, a policy that blocks plugins, the plugin
  disabled), the old entries stay and keep working. A plain `claude`
  started outside flow before the strip is invisible to the live check and
  may lose flow hooks until restarted. The skill is still named `flow`. If
  the user disabled the plugin, the plugin's hooks stay off — leave that
  choice to them; any old `settings.json` entries still run until the user
  runs `flow skill update --strip-legacy` (or uninstalls the skill).
- **Rolling flow back** to a version without the plugin re-adds the
  `settings.json` entries while the plugin stays in the skill folder. The
  newer binary's hooks re-read `settings.json` on every invocation and
  claim again, so nothing doubles while a plugin-aware flow runs the hooks.
  An older binary has no claim guard: until the user upgrades again, every
  flow hook can fire twice per event (doubled SessionStart context or
  nudges; harmless but noisy). To roll back cleanly, run `flow skill
  uninstall --harness claude` with the newer binary first, then install
  the older one.
- **Database upgrade notices.** If a hook upgraded flow.db and the backup
  failed or tasks were demoted to backlog, the next SessionStart context
  carries that notice: tell the user at the start of your reply, as it says.
- **Drivers stay available.** references/driver.md now says the main
  driver conversation must always stay available to receive the user's
  messages: don't block it doing the work yourself; delegate it.
- **Delegate by default.** driver.md no longer says "small work may stay
  inline". Keep work inline only if it is one coherent step of about 15
  minutes, or glue/verification; anything with separable parts or longer
  goes to `flow auto` children. Re-read references/driver.md.

## v0.1.0-alpha.41

- **Re-pin a task to another harness with the CLI.** `flow do <slug>
  --harness <h> --fresh` starts a new session on `<h>` for a task that
  already has one and keeps the old session in history. The harness
  transfer recipe (references/harness-transfer.md) no longer edits
  flow.db — never use the old sqlite un-pin. Every `--fresh` now records
  the replaced session too.
- **Machine-readable views.** `flow show task --json` and `flow transcript
  --json` (references/commands-advanced.md) are for tools; keep reading
  the text views yourself.

## v0.1.0-alpha.40

- **Pick a model per task.** `flow do`, `flow do --auto`, `flow auto` and
  `flow run playbook` take `--model <m>` and `--effort <e>`, passed to the
  harness as given. The task keeps them, so resumes reuse them; `flow show
  task` prints `model:`/`effort:` when set. `--here` refuses both (exit 2).
  Drivers: see "Choosing the child's model" in references/delegation.md
  before putting a routine child on a cheaper model. The task's close-out
  sweep runs on its stored model too. Owners take the same flags on `flow
  add owner` and `flow owner start`; every tick runs on them, and the tasks
  an owner dispatches keep their own (references/owners.md).
- Restart running Codex sessions after upgrading, then review the pending hooks (`/hooks`) and trust flow's hooks.
- **Every interactive task is a driver.** Rules: references/driver.md
  (flow's session line and a brief's `Role: driver` line point there).
  New work goes through §4.2 "Start a driver": goal + ONE project question
  (never "no project"), create, bind, announce "Created driver task …".
  Never ask "driver or not?". While flow prints `INTAKE TURN`, end the turn
  at the goal + proposed Done when + "Needs from you:".
- **`flow do --here` needs the directory the session STARTED in.** If you
  `cd` into a worktree, `$PWD` is not that directory. When the bind is
  refused, run the `flow update task … --work-dir` command only if it shows
  a real path. If it shows `<real-cwd>`, or says the task is still bound to
  another session, open the task in a new tab with `flow do <slug>`.

## v0.1.0-alpha.38

- **Mail reaches you automatically (harness wake).** flow now pushes a
  `[flow-bus wake]` notice into an idle session, and your own hooks surface
  new mail before your next tool call or at turn end. If you armed an inbox
  Monitor loop (`flow inbox pop --wait`), stop it now (TaskStop) and do not
  re-arm it. The old instruction to pop after every notice is
  superseded for inline notices. Act directly on inline mail. When a
  notice asks you to pop, run `flow inbox pop` in the foreground and
  repeat until empty.
  Exception: with `FLOW_NO_WAKE=1` set, keep the Monitor recipe in
  references/messaging.md.
- **Codex: run flow commands bare.** Regular Codex sessions run in the
  workspace-write sandbox; flow's exec-policy allow-list (`flow.rules`)
  only matches a bare top-level command. No `VAR=… flow`, no
  `cd … && flow`, no wrapper scripts — otherwise flow fails with
  "readonly database".
- **Upgrade notices.** When flow changes under a running session, the
  next prompt or tool call carries one `[flow-upgrade]` notice pointing
  here. It does not repeat.
