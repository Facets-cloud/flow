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

**Triggers:** "start my day", "what should I do today", "what am I
working on", "where did I leave off", "give me a status".

**Recipe:**

1. Run `flow list projects` and `flow list tasks --status in-progress`.
2. Run `flow list tasks --status backlog --priority high`.
3. Read the `waiting_on` and stale markers in the tasks output.
4. Summarize these items:
   - **In flight** (`in-progress`): 1 bullet per task, include any ⚠
     stale marker and any `[waiting: ...]` note.
   - **High-priority backlog**: 1 bullet per backlog task marked high.
   - **Waiting on someone**: pull out tasks with `waiting_on` set so the
     user can see the whole block at once.
   - **Stale** (anything with the ⚠ marker): call these out explicitly.
   - **Active playbooks**: any playbook with a run in the past 7 days.
     Pull from `flow list tasks --kind playbook_run --include-done --since 7d` for recent updates.
     For exact run dates, group `flow list runs --format json` by playbook and
     use each run’s `created_at` from `flow show task <slug> --json`. Skip if there are no
     runs in the window — don't show an empty header.
5. Let the user pick which task to work on.
   List each in-progress and high-priority backlog task as an option
   (label = slug, description = one-line summary). Include an "Add a
   new task" option if appropriate.

Do not auto-run `flow do` after listing. Wait for the user to pick.

### 4.2 Start a driver

Use this when the person states work they want done, in any words.
A question asks for an answer. Look up the cause and offer a fix when
appropriate. Change files only when asked or given a yes, even for one line.

Do a small change, including an addition, directly when the request is
clear, needs no user decision, touches one or two files, and can be made
and checked in a couple of minutes. Skip planning, delegation, task and
project setup, and saving a record. Say what changed, how you checked
it, and mention any files left uncommitted. If it turns out larger, stop
and use this intake, or New goals in an existing chat for a bound driver.
Get permission for push, deploy, delete and other gated actions. Use the same intake for explicit task tracking.
For backlog capture, skip routing and binding.

**Intake (one task unless asked for a batch):**
1. Look up the user's earlier work, workspace and existing projects.
   Use plain work names and outcomes in replies. Keep task slugs, flow
   terms, commands and internal paths out of replies unless requested or
   required for the person to act.
2. Use the project the user named or the one established by earlier work.
   Otherwise ask one project question with plausible existing projects and
   a new-project option. Ask for missing scope or permission in the same
   interaction. Ask each question once. With a parent, route the ask through
   `flow message`. If the user picks a new project, run
   `flow add project "<name>" --work-dir <repo or this session's start folder>`.
   Never invent a folder. A folder match alone does not establish the project.
3. **Route.** `flow list tasks --project <p>`: route there only when a live
   driver's goal really matches (say so, offer to open it via Start or resume work on a task); never override
   an explicit "new" from the user.
4. **Create.** `flow add task "<short name>" --project <p> --work-dir
   <this session's start dir>` when unbound (no confirm step). Read the stub, then write the driver brief
   using the line `Role: driver, follow flow skill
   references/driver.md`, then `## Goal` (verbatim), `## Done when`, `##
   Context`, `## Decisions`. Done when the user stated goes in now;
   otherwise keep the placeholder `*Agree with the user on the first
   turn.*` verbatim until the user agrees.
5. **Bind.** In an unbound chat, run `flow do --here <slug>`. If it fails,
   explain what matters and ask before opening another chat.
6. **The intake turn ENDS** after you restate the goal, propose Done when
   and close with a numbered "Needs from you:" list; build nothing (flow
   prints `INTAKE TURN` then). After that proposal, "go ahead" or "ok
   build it" accepts it. "Yes, and also X" accepts it with X added. Ask
   again only if X changes the goal or is unclear. Questions and silence
   leave it open. Write the agreed Done when before building.

#### New goals in an existing chat

An existing driver chat takes the next goal, even if the work changes.
For larger work, ask once for agreement on the new goal and finish criteria. Apply the same acceptance rule as
intake. Save the agreed criteria in a dated
brief entry before building, then add the result when finished. Preserve earlier
entries. Reopen a closed driver with `flow update task <slug> --status
in-progress`; its chat stays linked. If another goal is unfinished,
keep the changes separate and say what goes first. Ask about order
only when the person's choice matters.

If the new goal clearly belongs to a different project, name it in the
entry and record the result in that project. Ask only if the project
cannot be resolved. Open a separate chat or driver when requested.

For a related goal in a new unbound chat, use the earlier task and project.
Check whether the old session is live. If live, explain where the work is
open. If confirmed stopped, reopen first, then use `flow do --here <slug>
--force` to attach this chat without asking the project or tab again.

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
execution to the launched session. A driver stays responsible for
reviewing child results, integration and verification.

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

Handle small changes yourself. Hand larger changes to a `flow auto`
helper, while you handle lookup, design, decisions and verification.
Use only flow helpers and never let a helper spawn another one.

Stay available to the person. Start the helper, say in one line what is
being done, and end the turn. Never wait, poll or sleep for a helper.
A new request is the next goal. Send changes to running work to its
helper. Verify, save and report the result when it arrives.

Read references/driver.md for running the conversation and
**references/delegation.md** for launching, writing a child brief or recovering a failed launch.
Auto and playbook runs do their own work.

### 4.5 Save a progress note

Offer to save a note at natural checkpoints in interactive work.

**Triggers:** "save a note", "log progress", "write an update", "note
that…", "record that I…", "document that I just…".

**Recipe:**

1. Compose a filename: `YYYY-MM-DD-<kebab-short-title>.md`. The kebab
   title is 3–5 words summarizing the note. Use today's date.
2. Compose the note content. **Under 10 lines.** Exactly two paragraphs
   plus an optional blockers line:
   - Paragraph 1: what got done. Specific. No hedging.
   - Paragraph 2: what's next or what the user is thinking about next.
   - Optional blockers: "Blocked on: <X>" if applicable.
3. **When a person is present, show them the filename and content.** Confirm (header: "Save note?", options: "Save it" /
   "Revise"). Auto runs write their own results directly.
4. Determine the entity:
   - For a **regular task**, notes go under
     `~/.flow/tasks/<slug>/updates/`. Slug from `flow show task` (no
     arg, reverse-lookup) or asked.
   - For a **playbook run**, notes ALSO go under
     `~/.flow/tasks/<run-slug>/updates/` (runs are tasks).
   - For a **playbook definition**, notes go under
     `~/.flow/playbooks/<slug>/updates/` for cross-invocation observations
     ("noticed flaky output when X", "next iteration should consolidate
     steps 2 and 3"). Use this when capturing things that should inform
     the playbook itself, not a single run.
   - For an **owner**, notes go under `~/.flow/owners/<slug>/updates/` —
     this is the owner's cross-tick **journal** (Owners). Each headless
     tick reads the recent notes here to recover what it dispatched and
     what to check, and appends a new note before exiting. Same `updates/`
     convention as tasks and playbooks.
5. Create
   `~/.flow/tasks/<slug>/updates/<filename>.md` with the confirmed
   content. If the user is noting project-level progress, use
   `~/.flow/projects/<slug>/updates/` instead.
6. Confirm to the user: "saved: <absolute path>".

Do NOT run any `flow` command for this — updates are just files.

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

When every goal is finished, offer to close the interactive task. Signals include
"shipped", "PR merged", "deployed", "that's working", and a switch to
another task after verification. Wait if work is still underway. If the
user declines, leave the task open and wait for a new close-out signal.
If they answer an open close-out question by saying the work is finished,
take that as agreement and close it. Do not ask again. Praise alone
without an open close-out question does not authorize closure.

Write the result first. For interactive work, get explicit confirmation before marking done.
The confirmation covers saving the result note. An auto
worker verifies the brief, writes its result note and reports where it is
before closing. A blocked auto worker writes a blocker, reports it and
leaves the task open.

Run `flow done <slug>` to mark the task done. The close-out sweep uses the
transcript to capture durable knowledge and a project update on a
best-effort basis. It can run later, skip, fail, or have nothing to write.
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

A **passive** workflow — runs alongside every other, continuously, without
the user asking. The KB is five markdown files under `~/.flow/kb/` (seeded
by `flow init`), surfaced under the `kb:` section of `flow show`:

| Bucket file | Holds — record when the user says… |
|---|---|
| `user.md` | user role/prefs/working style/constraints — "I'm the / I prefer / I always / I never" |
| `org.md` | company/team/people — "our team / my manager is / <name> is / reports to" |
| `products.md` | what the org ships — "our product / we ship / feature X / next release" |
| `processes.md` | how the org works — "we use X for / our process / every Friday / review rule" |
| `business.md` | customers/model/revenue — "our customers / <customer> asked / contract / margin" |

**The scoop rule: append without asking.** On hearing a durable fact,
Read the matching file, check it's not already there, and append an
entry — never pause to ask "should I record this?". Then announce quietly:
`> noted in kb/org.md: "<short paraphrase>"`.

**Entry format (exact):** `- YYYY-MM-DD — <short quote or paraphrase>` —
one terse line, quote the user's words; a list ("products are A, B, C")
becomes one entry per item.

**Guardrails (non-negotiable):**
1. **Only durable facts.** "I'm tired today" no; "I prefer async" yes. When in doubt, don't.
2. **Deduplicate** — Read first; don't append a fact (even paraphrased) that's already there.
3. **Never invent** — only what the user literally said or clearly implied.
4. **Never edit existing entries** — append-only log; a changed fact is a new dated entry.
5. **One bucket per fact** — if it fits two, pick the more specific; don't cross-post.
6. **Privacy** — if the user inits a git repo in `~/.flow/`, remind them to `.gitignore` `kb/`.

**Reading is lazy; writing stays eager.** KB files are NOT loaded at
session start (the hook and Execution-session bootstrap skip them). Read at most the one file you
need, on demand, when the question actually needs it — a person/product/
customer name you don't know (`org`/`products`/`business`), reflecting the
user's style in a brief/note (`user`), "how do we usually do X?"
(`processes`), or unfamiliar terminology in a brief/CLAUDE.md. Do NOT read
when just relaying a one-shot mutation, on a purely mechanical task, or if
you already read it this session with nothing new written. Writing needs
no prior load.

**Auxiliary files in entity directories** (any `.md` in `tasks/<slug>/`,
`projects/<slug>/`, `playbooks/<slug>/` other than `brief.md`/`updates/`)
surface under `flow show`'s `other:` section — same lazy-load discipline,
load on demand.

**Past work is referenceable:** `flow list` defaults to active rows; use
`--status done` / `--include-archived` for the rest. `flow show task` and
`flow transcript` work on done/archived tasks too.

### 4.11 Scope-creep detection

Check tasks and playbook runs on each turn when work changes direction. One-off questions,
read-only lookups, and debugging that supports the brief can stay here.

- **Bound driver.** Add new work as the next goal of this driver.
- **Unbound dispatch.** Use Start a driver for small changes and sustained work.
  An existing task bound elsewhere needs its own session.
- **Playbook run or auto worker.** Stay within the brief. Auto workers
  record new work for the parent
  to route and report a blocker if it is required for completion.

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
| No hurry | Plain `flow message` |
| Come back at a time | `flow remind in 30m --with "Resume the review"` or `flow remind at 09:30 --with "Resume the review"` |
| Come back when a condition is true | `flow remind when` |
| Waiting on a person | `flow update task <slug> --waiting "<who>"` and set a nudge reminder |
| Waiting on a child | End the turn. Directed mail can wake a live session. Otherwise it waits in the inbox. |

Timers need an instruction via `--with` or `--with-file` and target the current task by default.
Read **references/remind.md** for conditions, reminder management or delivery trouble. End the turn after
arming a reminder. Avoid harness timers, monitors, and sleep loops.
Auto runs exit with the task open so it can resume.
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
   to DO>"` queues mail for that task's session. Add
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

**Throughout the session**, watch for new KB-worthy facts per Knowledge-base facts and
append them to the matching `kb/*.md` file on the fly — no permission
needed, no interview required. Just write and quietly note what you
recorded. And lazy-read any kb file when you hit a question that
actually needs that context — not before.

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
