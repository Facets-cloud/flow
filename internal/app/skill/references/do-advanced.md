# flow do — edge cases & surgical instructions

> Loaded on demand from the flow skill's resident core (SKILL.md). This file holds the full workflow; the core keeps a one-line trigger pointing here.

### Auto run status

`flow show task <slug>` shows the auto status and the log path.
`flow list tasks` shows the AUTO column. A completed run closed its task.
An ended run exited cleanly without closing, quietly. A dead run exited
abnormally (crash, signal, non-zero exit, no final turn) and mailed the
human. Use the log to diagnose a dead run.
After launching a run, leave routine progress to Flow's delivery.

#### Special case: live-session guard

`flow do` refuses to spawn when the task's `session_id` is already
running in another process of the task's harness — typically because the user has the
task's tab open elsewhere and forgot. The error names the running
session ID and points at `--force`. When you see it:

1. Tell the user, in plain language, that the task already has a
   running session in another tab. Suggest they switch to that tab.
2. Offer the choice (header: "Open another?", options:
   "Switch to the existing tab" / "Open another anyway") whether to
   bypass the guard. On "Open another anyway", retry with `--force`.

Don't auto-retry with `--force`. The guard exists because two live
sessions on the same task fork the conversation and cause confusion;
bypassing it should be an explicit choice.

#### Special case: macOS Accessibility error from the Terminal.app backend

When `flow do` runs from a stock Terminal.app shell and macOS hasn't
granted Accessibility, the binary returns a multi-line error that
explicitly names "Terminal" as the app needing the grant and includes
a `open "x-apple.systempreferences:..."` URL to jump straight to the
right Settings pane. When you see that error:

1. **Trust the error verbatim.** It says "Terminal" because macOS
   attributes Accessibility to the responsible parent app, which is
   Terminal.app — NOT Claude Code or Codex, and NOT the flow binary. Do not advise
   the user to toggle "Claude" or "flow"; that wastes their time.
2. **Open the Accessibility pane for them**: run
   `open "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"`.
3. **Tell the user, in plain language**, what to do next: enable the
   toggle for "Terminal" in the list (or click + and add Terminal.app
   from `/System/Applications/Utilities/` if it isn't shown).
4. **Wait for the user to confirm** they've granted it. Don't poll
   or retry on a timer.
5. When they confirm, retry the original `flow do` invocation with
   the same flags they originally chose (session mode, `--fresh`,
   etc.).

Macros for this: do not invent more candidate apps to toggle, do not
suggest the user reinstall flow, do not attempt to grant Accessibility
yourself. macOS guards Accessibility deliberately — there is no CLI to
self-grant it, and an agent cannot bypass that.

#### Special case: no supported terminal (Linux outside tmux/zellij/kitty)

flow opens tabs through the terminal it is running in. On macOS that is
iTerm2, Terminal.app, Warp, Ghostty, Rex, kitty, zellij or tmux; on Linux it is
tmux, zellij or kitty only. When none is detected, `flow do` exits 0 and
prints a handoff instead of a tab:

```
<slug>: no supported terminal detected on this host, so no tab was opened.
The session is reserved for you — run this in any terminal to start it:

  cd '<work_dir>' && claude --session-id <uuid> '<bootstrap prompt>'

Or skip the tab:
  flow do --here <slug>   bind the harness session you are already in
  flow do --auto <slug>   run it headless in the background
```

The task is already in-progress with that session id, so running the
printed command lands in a bound session (the SessionStart hook finds the
task). A later `flow do <slug>` prints the command again — with
`--session-id` until the session has actually been started once, then
`--resume`. When you see it:

1. **Do not run the printed command yourself** — it starts an interactive
   harness and would hang the shell tool. Relay it to the user verbatim.
2. Offer the choice (header: "No tab here", options:
   "I'll paste the command" / "Bind this session (--here)" /
   "Run it headless (--auto)"). `--here` only makes sense when the user
   is already inside the harness session they want to use for the task.
3. Mention once, not every time: starting their shell inside tmux
   (`tmux` — `apt install tmux` / `dnf install tmux`) or zellij makes
   future tabs open automatically; `FLOW_TERM=tmux|zellij|kitty` forces a
   backend when auto-detection misses.

#### Surgical instructions: `--with` and `--with-file`

**Triggers:** the user wants to *fire a one-off instruction at a task*
without opening the tab to type it themselves. Phrasings:

- "tell <task> to <do X>"
- "nudge <task> to check <Y>"
- "have <task> verify <Z>"
- "fire <instruction> at <task>"
- "ping <task> with <instruction>"
- "ask <task> whether <Q>"

**Recipe:** add `--with "<instruction>"` to the `flow do` invocation.
Quote the instruction as a single shell-safe string. The session
receives it as its first user message, prefixed with
`[via flow do --with]` so the model knows it's an injected instruction
rather than typed input.

**Use `--with-file <path>` when:** the instruction is a longer brief
the user already wrote down (a checklist, a multi-step recipe, a
one-pager). flow does NOT embed the file contents — it injects
the path and checks that the file exists. Keep the file short and readable
by the receiving session. Use this whenever the user references a
file ("the brief in ~/notes/X.md", "the checklist at triage.md").

**The flags are mutually exclusive.** If the user mixes them, ask
which one they meant.

**`--with` on a `done` task** auto-rolls it back to in-progress and
proceeds. This is the supported lane for "nudge a parked task" — do
NOT pre-flip status yourself; just pass `--with` and let `flow do`
handle the reopen. The binary prints a stderr notice
(`--with on done task "X": reopening as in-progress`) — relay it
verbatim.

**`--with` is incompatible with `--here`.** `--here` binds the
current session with no spawn, so there's no first message to inject;
the binary rejects the combination with rc=2. If the user wants to
both bind-here AND act on an instruction, they're already in the
session — just do the work directly, no `--with` needed.

**Same flags work on `flow run playbook <slug>`** — use them when the
user wants a one-off instruction layered on top of a fresh playbook
run (e.g. a scheduled run that today should also "double-check the
Acme deal status").

**When NOT to use `--with`:** if the user is opening the tab to work
in it themselves. `--with` is for fire-and-forget nudges, not for
"open the tab with this prompt pre-typed for me". When the user will
be at the keyboard, run plain `flow do <slug>`.

## 9. Execution-session bootstrap

**If you are the execution session spawned by `flow do`:**

Do ALL of the following in order, before touching any code or
proposing any plan:

1. **Load the Flow skill.** Use your harness's skill capability or read
   the installed `SKILL.md`.

2. **Load the task context:**
   ```
   flow show task
   ```
   From its output, read:
   - The file at the `brief:` path (the task brief — the problem
     statement the user captured when creating this task).
   - Every file listed under `updates:` (prior progress notes, in
     chronological order — skim for blockers and decisions).

   **Do NOT read the `kb:` files at bootstrap.** They're lazy-loaded
   on demand — see Knowledge-base facts for when to read them.

   **If `flow show task` indicates `kind: playbook_run`:** also run
   `flow show playbook <playbook-slug>` first (for context: the playbook's
   intent and recent runs). Note any files under its `other:` section —
   they're sidecar references you can load on demand. Then read your
   task's `brief.md` — that's the snapshot taken when this run started,
   and it's your authoritative instructions. The playbook's live
   `brief.md` may have evolved since; you don't need to re-read it.

   **Files listed under `other:`** in any `flow show` output are sidecar
   references (research notes, decision trees, design docs). Do **not**
   read them eagerly; read on demand when the brief, user input, or the
   work makes them relevant (same lazy-load rule as KB files, Knowledge-base facts).

3. **Load project context if listed.** Run `flow show project <project-slug>`
   and read its brief and the last 3 project updates listed. Search the full
   update list by topic and read any older notes the task needs. Before
   departing from an earlier decision, search older project notes and
   read the relevant decision. Older notes stay available in the list.

4. **Load repo conventions.** Read `CLAUDE.md` or `AGENTS.md` in your `work_dir`
   and any nested instruction files in subdirectories you plan to modify. These are authoritative for build commands,
   test commands, style, and gotchas — they override any assumption
   you might make from the brief.

5. **Only then begin work.** Follow **Session modes and decisions** for
   unclear sections or missing acceptance criteria.

For ongoing knowledge-base updates and lazy reading, use the rules in
**references/templates.md**.

### Deferred-section prompt

If any section body in your brief is the literal `*Deferred — fill in at
task start.*` or `*Deferred*`, apply **Session modes and decisions**. If a person is present, offer:

- **Fill in now** — run a short interview for just the missing
  sections (Why, Done when, Out of scope, Open questions). Save the
  filled-in brief by overwriting the existing `brief.md`.
- **Skip — proceed** — accept that scope is implicit. Reasonable for
  small/known tasks.

This shifts the intake burden from intake-time to task-start-time, where
the user has more context.

Applies only to regular tasks (kind=regular). Playbook-run briefs are
snapshots and should not be edited; if the live playbook brief had
deferred sections, those should have been resolved at playbook intake.

### Failed turns

If `flow status` reports a failed turn because of a usage limit, wait for
the limit to reset before nudging or retrying the session.
