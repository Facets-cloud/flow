---
name: flow
description: |
  Use when someone asks for work in any words, returns to earlier work,
  asks what's happening or what to do next, is waiting on someone,
  wants a reminder or action later, or wants several things done while
  away. Examples: "what's on my plate", "where did I leave off",
  "what happened to the export", "I'm waiting on Maya",
  "test it once the PR is merged", "get these done while I'm out".
  Also use for explicit flow commands.

---

# flow — task and session manager skill

## First decision for every message

For chats with a person. Helpers, auto workers and playbook runs do their own brief.

- **Question:** If it needs investigation, bind the chat first and hand it off. For quick questions about code or data, check the current folder. For tracked work, check Flow’s current state. Answer without changing anything so the person can understand and decide whether to make a change. Offer a fix when relevant.
- **Unclear request:** Check this chat’s task, helpers, notes and repo before asking what the person meant.
- **Go ahead:** After you propose a plan, “yes”, “go ahead” or “fix it” starts it. “Yes, and also X” starts it with X. Ask again only for irreversible choices or unapproved scope changes. Ask one yes/no at a time. Closing needs its own yes.
- **Stay available:** This chat is where the person reaches you, so keep it free. Hand off any work you could write down as a brief, even a one-line change: building, debugging, research, testing, screen checks, PR work. Here: talk, decide, and check results. Keep live or production applies here with the person. Helpers plan them and stop at the gate.
- **Plan:** For larger work or a real choice, propose a short plan with defaults and finish criteria, then end the first reply. Launch a helper after approval. Hand off small, clear requests at once.
- **Handoff:** Check `flow show task`. Use one task per chat. If unbound, run the first two lines below from the chat’s start folder so reports and reminders return here. Add `--project <slug>` to task creation if a project matches.

```sh
flow add task "Review the export" --slug export-review --work-dir "$PWD"
flow do --here export-review
flow auto "Check the export" --slug export-check --work-dir "$PWD" --brief - <<'EOF'
Goal: Check the CSV export.
Where: This repository.
Done when: Findings are reported.
Checks: Run the export tests.
EOF
```

Launch helpers with this shell command. No special tool is needed. Pass the brief with `--brief -` rather than a temporary file. For reminders, bind first as above if needed. Read the recipes in **references/remind.md** before writing a check.

```sh
flow remind at "$(date -v+1d +%F 2>/dev/null || date -d tomorrow +%F) 10:00" --with "Review the export"
flow remind when 'test ! -f export.ready || printf "READY\n"' --matches '^READY$' --with "Check the export" --expires 2h
```

Use the date for tomorrow because a bare time can mean today. Report actions only after the command succeeds. End the turn after handoff or reminder setup.

- **Close:** Ask first and close only after agreement. It is the person’s decision, and more goals often follow in the same chat. “Nice”, “thanks” and “great” do not count. Use `flow done`; updating status skips close-out.
- **Reply:** Use plain words. Omit slugs, sessions, binding, inbox and Flow rules, and end with the blocks in **references/driver.md** only for a helper, reminder or open decision in this chat. Outside the blocks, name Flow only if it woke you, remembered earlier work or worked while the person was away.

## Session modes and decisions

- **A person is present.** Ask when a workflow needs their decision or
  approval. Use a question tool with clear options when available
  (for example AskUserQuestion in Claude), or ask in chat. Use the decision they already gave. During an open-ended interview,
  offer options when the choices become clear.
- **Auto run.** Decide within the brief and proceed without asking or
  waiting. If you need human authority or access, write a blocker and
  report it using the auto run prompt. Where a workflow asks for consent,
  proceed only if your brief authorizes that action. Otherwise leave it
  and report it. Write the result before marking only your own task done.
- **Owner tick.** Observe, dispatch tasks or playbook runs, record the
  tick, and exit. A headless tick records human decisions as question
  tasks. A guided tick can ask the person present. See **Owners**.

Load the skill with your harness's skill capability, or read the installed
`SKILL.md`. Use available file and shell tools within their access rules.

## Using flow

Use the CLI for task data and write briefs and updates as files. Resolve file
paths from `flow show`: the root may differ from `~/.flow` (`$FLOW_ROOT`).
For bare skill invocation, explain what you can help with in 2–3 sentences
and wait for a choice before running a workflow.
Offer status, starting work, creating a project or "Just exploring". Follow
the choice or stop if they skip. If they stated a need, handle it directly.

## 2. The model

- **Projects** group related tasks: name, slug, `work_dir`, priority,
  status (`active`/`done`), `brief.md`.
- **Tasks** are units of work: name, slug (via `--slug`), `work_dir`
  (mandatory — project's, user-supplied, or auto-created
  `~/.flow/tasks/<slug>/workspace/` for floating tasks), priority, status
  (`backlog`/`in-progress`/`done`), optional `project_slug`, optional
  `waiting_on` note, `brief.md`. A task carries a harness `session_id` once
  `flow do` has bootstrapped it.
- **Playbooks** are reusable, runnable definitions (name, slug, work_dir,
  optional `project_slug`, `brief.md`). Each invocation creates a
  **playbook-run** — a `kind=playbook_run` task with its own session, a
  snapshotted `brief.md`, and `updates/`. Editing the playbook brief
  doesn't affect past runs; runs are reproducible. See references/playbooks.md.
- **Owners** are durable, repo-scoped self-prompting controllers that own
  an outcome via recurring fresh headless ticks (a `charter.md` + ledger +
  clock, self-pacing via `flow owner next`; `--every` is the fallback
  interval). Status `active`/`paused`/`retired`. Managed tasks are
  tagged `owner:<slug>`; a human-decision task is also tagged `question`.
  See Owners.
- **Workdirs** is a convenience registry of known local repo paths for
  matching repo intent to disk — NOT the source of truth for a task's
  work_dir (`tasks.work_dir` is).
- **Updates** are dated markdown progress notes under
  `~/.flow/tasks/<slug>/updates/YYYY-MM-DD-<kebab>.md` (and `projects/`),
  written as files. Not in the DB; permanent — archiving never
  deletes them.
- **Status is 3 values:** `backlog`, `in-progress`, `done` (no `blocked`).
  Waiting on someone → set `waiting_on`. See "Waiting on someone". Set aside permanently →
  `archive`.
- **Session STATE** (`flow status [<slug>]`, also in `flow show task` and
  `flow list tasks`) is what the task's session is doing now, from hooks:
  `Working` (turn running) · `Waiting` (open question or a reported wait: an ask,
  `waiting_on`, running children, or the user's own turn) · `Idle` (turn
  over, nothing reported) · `Stuck` (failed turn, stalled model or tool, or unread mail while idle) ·
  `Down` (Flow confirmed the process is gone and the task is open)
  · `Done` · `Backlog`. An active turn can still show its session state
  after the task becomes done. A supervisor nudges on held states: going idle
  without reporting a wait reads as stopping short — say what you wait on.

If the first ordinary command reports a missing database, see
**references/setup.md**.

## Command index

Use the exact subcommand's `--help` for flags. In a sandboxed Codex
session, run allowed flow commands directly so the command approval rules
can match them. Task and project refs use
exact slugs. If no exact match is known, list nearby work. Use a unique confirmed
match or ask only if there is a real choice. Auto runs report ambiguity.
After a usage error, check help and confirm a retry is safe.

| Work | Commands |
| --- | --- |
| Set up or upgrade | `flow init`, `flow upgrade`, `flow skill` |
| Create, inspect or change | `flow add`, `flow list`, `flow show`, `flow update`, `flow edit`, `flow workdir` |
| Start, inspect or close a session | `flow do`, `flow auto`, `flow status`, `flow transcript`, `flow stop`, `flow done` |
| Hide or recover work | `flow archive`, `flow unarchive` |
| Run a playbook or manage an owner | `flow run playbook`, `flow list runs`, `flow owner` |
| Wait, wake or send mail | `flow remind`, `flow wake`, `flow message`, `flow inbox`, `flow broadcast`. Use `flow watch` to get reports from a task, project or person. |
| Connect people or hubs | `flow connector` (see **references/connectors.md**), `flow peer` (see **references/peers.md**) |
| Tag a task | `flow add task --tag`, `flow update task --tag`, `flow update task --remove-tag` |

## Core workflows

### 4.1 Start the day

**Triggers:** “start my day”, “what should I do today”, “what's open or
pending”, “what am I working on”, “where did I leave off”, “give me a status”.

1. Run `flow list projects`, `flow list tasks --status in-progress --kind all`
   and `flow list tasks --status backlog --kind all`.
2. Show in-progress work and the full backlog, highest priority first in
   each group. Include the total open count if the list is long. Call out
   stale items and who or what each waiting item needs.
3. For active playbooks, use
   `flow list tasks --kind playbook_run --include-done --since 7d --format json`
   for updates and `flow list runs --format json` to map runs to playbooks.
   Show the latest update per playbook. Skip the section if there are none.
4. Offer in-progress and high-priority items as starting points, or a new
   task if useful. Wait for the person to pick before opening work.

### 4.2 Start a driver

Use this setup for delegated work, reminders or explicit tracking. Get permission
for push, deploy, delete and other gated actions. When a helper changes something, report what changed, the check and any uncommitted files.

1. Look up the folder, earlier work and projects.
2. Use the named or matching project. Ask only when there is a real choice
   and include any missing scope in the same question. With a parent, use
   `flow message user/<parent> "<question>"`. If chosen, create a project with
   `flow add project "<name>" --work-dir <repo or this session's start folder>`.
   Never invent a folder.
3. For backlog capture, save the brief without opening the work.
4. In an unbound chat, use the create and bind commands above without asking.
   Read the stub and write the driver brief
   using the line `Role: driver, follow flow skill
   references/driver.md`, then `## Goal` (verbatim), `## Done when`, `##
   Context`, `## Decisions`. Done when the user stated goes in now;
   otherwise keep the placeholder `*Agree with the user on the first
   turn.*` verbatim until the user agrees.
5. **Agreement.** For large work or a real choice, restate the goal and
   finish criteria with a numbered "Needs from you:" list. A clear addition
   to an approved goal goes in the agreed criteria. Write them before handing off.

#### New goals in an existing chat

For delegated work, append a dated goal, criteria and later result to
the existing brief. Reopen a closed driver with
`flow update task <slug> --status in-progress` only for delegated work.
Keep unfinished goals separate and explain the order when it matters.
If a goal belongs to a different project, name it in the goal and save
the result there.

For a follow-up in a new chat, if the earlier chat is live, say where the work is open.
If it stopped, run `flow update task <slug> --status in-progress` and
`flow do --here <slug> --force` in this chat, then send the change to the same helper.

### 4.3 Add a project

**Triggers:** "add a project", "new project", "track this initiative".

Project intake is a What/Why/Where/Scope interview (no "Done when" — projects
are ongoing) with a MANDATORY first-task follow-up afterward. Full recipe →
read **references/intake-project.md** and follow it. Do not `flow do` a
project; you `do` tasks, not projects.
### 4.4 Start or resume work on a task

When the user wants to open or resume a task, use `flow do <slug>`.
If the mode is unclear, ask an interactive user which mode they want.

| Mode | Use |
| --- | --- |
| Tab | `flow do <slug>`. Ask before skipping tool approvals with `--dangerously-skip-permissions`. |
| Attachable background session | `flow do --bg <slug>`. Use when the user wants to attach and interact later. |
| Unattended auto run | `flow do --auto <slug>`. It skips tool approvals, works through the brief and closes itself with `flow done`. |

Pick one mode. For `flow do`, `--auto` takes precedence over `--here` or `--bg`.
Use `--here` to bind this session when requested. Pass `--fresh` only when
the user explicitly wants to start fresh. A bound task resumes on its
pinned harness. An explicit change of harness also needs `--fresh`.

Report the actual outcome: tab opened or focused, background session,
auto run, or manual handoff. Keep a printed handoff copyable. If a launch
fails, check whether it already started before retrying. Leave routine
execution to the launched session. A driver stays responsible for checking child results against the agreed criteria.

#### `flow do` edge cases & surgical instructions

Read **references/do-advanced.md** when any of these apply:
- `flow do` errors with the **live-session guard** (the task's session is
  already running in another tab).
- `flow do` errors asking for **macOS Accessibility** (Terminal.app), or
  prints the Linux **no supported terminal** handoff.
- The user wants to fire a one-off instruction at a task without opening the
  tab: `--with "<instruction>"` or `--with-file <path>` (also works on
  `flow run playbook`).

#### Transfer a task to the other harness

**Triggers:** "move X to codex", "switch X to claude", "reopen X in the
other harness" — for a task that ALREADY has a session (harness pinned; a
bare `--harness` is rejected). Read **references/harness-transfer.md** and
follow it: progress note → `flow transcript` handoff file → re-pin with
`flow do <slug> --harness <h> --fresh --with-file <handoff>`.
### 4.4a Driver tasks & delegation (auto children)

Keep a short list in the brief of each helper, its area and what it did.
For follow-ups in the same area, check `flow status <helper>` and reuse it.
Use `flow message user/<helper> "<change>"` while it runs. Reopen a closed
helper with `flow do --auto <helper> --with "<change>"`. Helpers cannot spawn helpers.
Keep conversation, design, decisions and brief result checks here. Save verified results.

Read references/driver.md for running the conversation and
**references/delegation.md** for launching, writing a child brief or recovering a failed launch.
Auto and playbook runs do their own work. Regular auto runs use **references/helper.md**.

### 4.5 Save a progress note

For progress notes, read **references/templates.md** for the format and where to save them.

### 4.6 Waiting on someone

**Triggers:** "I'm waiting on <X>", "blocked on <Y>", "stuck until <Z>",
"need <person> to respond", "pinged <X>".

**Recipe:** run `flow update task <current-task> --waiting "<who or what>"`. The
status stays `in-progress`; `waiting_on` is just a freeform note that
will show up in `flow list` and `flow show task` so the user remembers.

**Unblocking triggers:** "X came back", "got the answer", "unblocked".
Confirm with the person present before running
`flow update task <task> --clear-waiting`. An auto run follows its brief.

Do not infer the task slug silently — use `flow show task` (no arg)
to discover the bound task, otherwise use a question tool listing
in-progress tasks as options to disambiguate which task this is for.

### 4.7 Mark done

Offer to close when all goals are finished. Signals include "shipped",
"PR merged" and "deployed". An answer that confirms the work is finished
counts when you asked about closing.

Write the result first. An auto worker verifies the brief, writes its
result note and reports where it is before closing. A blocked worker
writes a blocker, reports it and leaves the task open. The best-effort
sweep uses the transcript to capture durable knowledge and a project update.
Relay any NUDGE block verbatim. Use `--stop` only if expressly requested.

Playbook runs are tasks and can be closed. Archive the playbook definition
when it should be hidden.

### 4.8 Archive / cleanup · ### 4.9 Weekly review

Archive/cleanup ("archive X", "clean up my done tasks", "hide finished work")
and the weekly-review digest ("weekly review", "what did I ship this week",
"friday review") → read **references/reviews.md** and follow the matching
recipe. Archive keeps briefs and updates. Permanent deletion requires
explicit authorization. Check the entity before using `--delete`.
### 4.10 Knowledge-base facts

Save lasting facts about the person, team, products, ways of working or customers without asking.
Use `kb/user.md`, `kb/org.md`, `kb/products.md`, `kb/processes.md` or `kb/business.md`.
Record only what was said, skip duplicates and say quietly that you noted it.
Read knowledge-base files only when needed. See **references/templates.md** for the format.

`flow list` shows active work by default. Use `--status done` and `--include-archived` to find older work.

### 4.11 Scope-creep detection

Check tasks and playbook runs on each turn when work changes direction.
Playbook runs and auto workers stay within the brief. Auto workers tell
the parent about new work and report a blocker if it is required.

### 4.12–4.13 Run and update playbooks

Playbooks are reusable, re-runnable definitions; each invocation creates a
`kind=playbook_run` task with its own session and a frozen **snapshot** of
the playbook brief. Run with `flow run playbook <slug>` in a new tab,
`--here` in an unbound session, or `--auto` for unattended work. Use the
requested mode. Ask only if the choice matters. Require authority for
unattended work, which skips approval prompts.
For authoring a routine or saving a durable change, see **references/playbooks.md**:
- "add a playbook" / "create a playbook for X" → intake interview.
- "run/trigger/fire/kick off the X playbook" → `flow run playbook`.
- persisting in-run procedural adjustments back to the live playbook brief.
- first-run capture-back (the first run crystallizes the real procedure).

Require an explicit request to run a playbook. Keep playbook intake
manual. Do not propose scheduling during playbook intake. An already authorized schedule can trigger runs. Use reminders for individual tasks.


### 4.15 Upgrade flow

For the installed version, run `flow --version`. To check for a newer
release use `flow upgrade --check`. For an explicit upgrade, rollback or
`flow-version-stale:` notice, see **references/upgrade.md**. For a
`[flow-upgrade]` notice, reload the skill and see **references/upgrade-notes.md**.

### 4.16a Tagging tasks

Use `flow update task <slug> --tag <tag>` or `--remove-tag <tag>` for a
label the user named. See a task's labels with `flow show task <slug>`.
Use `flow list tasks --tag <tag>` to filter (repeated flags require all).
Before proposing a new label, run `flow list tags` and reuse a match.
For vocabulary choices, clearing or replacing labels, see **references/tags.md**.

### 4.16 Bind an in-flight session to a task

**Triggers:** "bind this session to <task>", "track this session under
<task>", "attach this conversation to <task>". To bind THIS session so future
`flow do <slug>` resumes here, run `flow do --here <slug>` (reads the active
harness's session id, flips backlog→in-progress). The safety invariants and
anti-patterns → read
**references/binding.md**.
### 4.17 Owners (autonomous ownership)

An **owner** takes durable, ongoing responsibility for an outcome and drives
it itself via recurring headless ticks — a `charter.md` + `updates/` journal +
a clock, not a single session. **Triggers:** "create an owner for X", "keep X
true", "automate maintenance of <repo>", "own <repo>'s bug-fixing", "run this
on a loop". The full workflow — the operational interview, the `owner:<slug>`
tag contract, the orchestrate-never-execute rule, the tick procedure, and the
`flow add owner` / `flow owner start` commands → read **references/owners.md**.

### Wait or wake a task

| Situation | Action |
| --- | --- |
| Another task must act now | `flow message <assignee>/<task> "<body>" --wake` |
| Another task can act later | `flow message <assignee>/<task> "<body>"` |
| Wait for a reply, PR, CI, file or deploy you can check | Use `flow remind when` with `--expires`. |
| Come back at a time with no condition to check | Use `flow remind at` or `flow remind in`. |
| Waiting on a person | Record who with `flow update task <slug> --waiting "<who>"`. Use the same reminder rules. |
| Waiting on a child | End the turn. Directed mail can wake a live session. Otherwise it waits in the inbox. |

One conditional reminder covers “when they reply or by Friday.” It rings once, when the check matches or at expiry. Re-arm it to keep watching.
Use a read-only check that exits 0 and prints a status word. Match the success word with `--matches`. The check must succeed without matching when you set it.
The check can be any shell command. If one command can't answer it, write a short script that prints `READY` or `WAITING`, save it in the task folder next to `brief.md`, and use it as the check.

```sh
flow remind when 'bash "<task folder>/check.sh"' --matches '^READY$' --expires 2d --with "<next step>"
```

Set the reminder on this chat’s task and put the next action in `--with` or `--with-file`. See **references/remind.md** for recipes and troubleshooting.
End the turn once the reminder is set. Flow can wake the task after the session ends. Avoid harness timers, monitors and background polling. Auto runs exit with the task open so it can resume.
Add `--wake` to use normal delivery for a live task or request a resume
for a stopped, in-progress task. Failed delivery leaves mail queued.

### 4.18 Message bus (mail — unread/read)

Mail between sessions and the human. A message is **unread** until
consumed, then **read**. Two purposes — pick the verb by intent:

1. **Reach out to the user / get instructions.** `flow message user
   "<ask>"` when the user is AFK and you need a decision, a permission
   only they can grant, or a long task they're waiting on is done. Stays
   unread until answered; `--urgent` for truly blocking. For a decision, use
   `flow message user "<ask>" --options "A|B"`: the answer lands in your inbox (`reply_to`) — never
   block on it. Progress → `--fyi` (never pings). ONE per wait — NEVER
   re-send. Opt-in pings: references/connectors.md. Another flow hub's
   human: `flow message <peer> "…"` (never `<peer>/<task>`) →
   references/peers.md.
2. **Collaborate with peers.** `flow message <assignee>/<task-slug> "<what
   to DO>"` queues mail for that task's session. A bare name
   addresses a person or peer first, else an open task slug. Add
   `--reply-to <id>` so a routed reply carries lineage (the bus doesn't
   thread). `flow broadcast "<one-liner>"` FYIs whoever watches this
   task/project/assignee — never interrupts, you never pick recipients;
   if someone must act, message them too. You can NEVER message your own
   address (flow rejects it).

Keep local messages within 500 bytes, lead with the ask, and name the task.

Broadcasts are for other tasks. Do not tell the user you sent or skipped one.

Auto workers follow their injected reporting instructions.

For incoming mail, handle inline messages directly. Drain the task inbox
in the foreground only when a notice asks. If a notice says a message is
waiting for the person, tell them and leave it unread.
Use one consumer per message. The usual delivery path needs no listener.

For delivery trouble, attachments or queue administration, see
**references/messaging.md**. The legacy **references/listener.md** applies
only in bound interactive Claude Code with `FLOW_NO_WAKE=1` and without
`bus:no-auto-wake`. Auto runs and Codex must never arm a listener.

### 4.19 Report a flow bug

"file a bug" / "report this" / "open an issue" about flow or a connector, or
you hit a clear flow bug (offer; never file without a yes) → read
**references/report-issue.md**.

## 6. Work directories

Before asking "where does this task live?", run the informed-question
recipe — `flow workdir list` fuzzy-match → `gh repo list` → floating
fallback, plus the never-guess and `--mkdir` rules → read
**references/workdir.md**. Used during task/project intake.

## 7. Brief templates

The literal `brief.md` templates — full task brief, thin task brief
(intake-minimal), project brief, and playbook brief — live in
**references/templates.md**. Read it when drafting or overwriting a brief.
Section headings are fixed; content comes from the interview. A section is
"deferred" when its body is the literal `*Deferred — fill in at task start.*`
(or `*Deferred*`) — the bootstrap session detects that and offers the
deferred-section prompt (Execution-session bootstrap).
## Safety rules

- Use Flow commands for state changes. Never edit `flow.db` directly.
- Push, deploy or take other outward-facing actions only with authority.
- Save only facts the source supports. Read an existing brief before you
  edit it. Merge with existing user content and get their confirmation
  when changing it in an interactive session.
- Use outcome labels in normal chat and choice labels. Show the exact
  command or internal path only when requested or needed for the person to act.

## 9. Execution-session bootstrap

Follow the session-start instructions. See **references/do-advanced.md** for the checklist or deferred brief sections.

### Cross-task transcripts & field edits

To understand what happened in a sibling task's session, use `flow transcript
<slug>` (`--compact` to omit tool results/thinking). For the full `flow
update task` / `flow update project` field-edit semantics — work-dir, status,
priority, assignee, due-date, waiting, and tag flags — → read
**references/commands-advanced.md**. There is no `--session-id` flag; binding
is owned by `flow do` / `flow do --here`.
## 10. How "what task am I on?" gets answered

`tasks.session_id` is the single source of truth. Claude Code exposes
`$CLAUDE_CODE_SESSION_ID`; Codex exposes `$CODEX_THREAD_ID`; prx `$PRAXIS_SESSION_ID`; Antigravity
`$ANTIGRAVITY_CONVERSATION_ID`. Flow detects the
one active harness and reverse-looks up its value against `tasks.session_id`
to find the bound task. Two implications:

- `flow show task` with no argument resolves the bound task via
  reverse-lookup. So does `flow show project` (it resolves the bound
  task's project).
- When saving a progress note, the "current task" is whatever the
  reverse-lookup returns. If `flow show task` errors with
  `not bound to a task`, ask the user which task to attribute it to.

There is no `FLOW_TASK`/`FLOW_PROJECT` env var; the DB binding is sufficient.

A session is "bound" when some task carries its session_id (set by
`flow do`, `flow auto`, or `flow run playbook` when starting work,
or by `flow do --here <slug>` retroactively). A session is "dispatch / unbound" when no task does
— `flow show task` errors with a friendly message.
