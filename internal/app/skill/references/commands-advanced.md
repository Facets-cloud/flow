# Cross-task transcripts & field edits

> Loaded on demand from the flow skill's resident core (SKILL.md). This file holds the full workflow; the core keeps a one-line trigger pointing here.

### Cross-task context via transcripts

If you need to understand what happened in a sibling task's session
(e.g. a prior task under the same project made decisions that affect
yours), use:

```
flow transcript <sibling-task-slug>
```

This outputs a readable conversation transcript from that task's harness
session — user messages, assistant messages, tool calls, and results.
Use `--compact` to omit tool results and thinking blocks for a shorter
overview. Pipe through `grep` or `head` if the full transcript is too
long to read at once.

**When to use:** When the brief and updates for a sibling task don't
give you enough context, or when you need to understand specific
implementation decisions made during that task's session.

### Machine-readable views (`--json`)

For tools and scripts (not for reading yourself), two commands emit one
stable, harness-neutral JSON document (`"schema": 1`; fields are only
ever added, never removed or retyped without a schema bump):

- `flow show task <slug> --json` — identity (`slug`, `name`, `kind`,
  `project`, `parent`, `status`, `priority`, `work_dir`, `archived`,
  `driver`, `tags`), the session (`harness` — null until the first
  `flow do`; `session_id`; `live` — true when the harness's own process
  probe sees the session OR its background-registry entry's pid is alive
  (a live registry pid wins even when the probe failed), false when
  neither does or there is no session, null only when the probe failed
  and no live registry pid settles it;
  `session_started`, `session_last_resumed`, `model`, `effort`), run
  state (`bg`: `{short_id,pid,status,state}` from the harness's
  background registry, or null; `status`/`state` are null when the
  harness reports none; `auto_run`:
  `{status,pid,started,finished,log,last_message}`, or null),
  `previous_sessions` (sessions replaced by `--fresh` / a re-pin:
  `{harness,session_id,session_started,ended_at,reason}`, with
  `session_started` null when unknown), and the files
  (`brief`, `updates`, `other`). Every key is always present; unknown
  values are `null`.
- `flow transcript <slug> --json [--compact]` — `{schema, task, harness,
  session_id, entries}`; each entry is `{ts, role, kind, text, tool?,
  is_error?}` with `role` user|assistant|tool and `kind`
  text|thinking|tool_call|tool_result. A tool call's `text` summarises
  its input: Claude Code calls get the text view's summary (e.g.
  `$ <command>`, a file path); Codex, prx and Antigravity calls carry the raw
  arguments truncated to 500 bytes. Either may span lines. Tool results
  are truncated like the text view.

### Parent links: tasks spun off from a session

`flow add task` run from a session bound to a task records that task
as the new task's parent (`tasks.parent_slug`) and prints `(parent:
"<slug>")`. Every task a bound session creates is linked; tasks created
from an unbound (dispatch) session have no parent. `flow show task`
prints `parent:` on the child and `spun_off:` (comma-separated child
slugs) on the parent. Use it to trace where a task came from, or to
find the follow-ups a task fanned out.

### `flow auto`: one-shot auto child

`flow auto "<name>" --brief <file|-> [--slug <s>] [--priority h|m|l]
[--work-dir <p>] [--mkdir] [--harness <name>]` is `flow add task`
(same parent link, project inheritance and auto-watch from a bound
session) + writing the given text as the child's `brief.md` + `flow do
--auto`. `--brief -` reads stdin. It refuses with exit 2 when the brief is
missing or blank, refuses an existing `--slug`, and refuses inside an auto
run (no grandchildren). It prints `spawning auto child: <slug>`. When to
use it from a driver session: references/delegation.md.

### Where a new task's work_dir comes from

`flow add task` picks the work_dir in this order and prints it with its
source:

- `--work-dir X` uses X (`--mkdir` creates X if missing).
- `--mkdir` alone gives the task a fresh `~/.flow/tasks/<slug>/workspace`,
  ignoring the project's dir. Use it for scratch or delegated work that
  must not run inside the parent's repo.
- Neither: the project's work_dir (the project is inherited from the
  parent task in a bound session), else a fresh workspace.

### Field edits — `flow update task` / `flow update project`

`flow update task` is the canonical lane for in-place field edits on
a task. `flow update project` is the same for project rows (priority,
working directory and terminal group). All field setters live here — there are no per-field
mini-commands like `flow priority` / `flow due` / `flow waiting` /
`flow assignee` (those used to exist; they were folded into update).

```
flow update task <ref>
    [--work-dir <path>] [--mkdir] [--fresh]
    [--status backlog|in-progress|done]
    [--priority high|medium|low]
    [--assignee <name>] [--clear-assignee]
    [--due-date <date>]   [--clear-due]
    [--waiting "<who or what>"] [--clear-waiting]
    [--tag <t> ...] [--remove-tag <t> ...] [--clear-tags]
    [--project <slug>] [--clear-project]   (moves the task; work_dir unchanged)

flow update project <ref>
    [--priority high|medium|low]
    [--work-dir <path>] [--mkdir]   (default for NEW tasks; existing tasks keep theirs)
    [--terminal-group <name>] [--clear-terminal-group]
```

When to use which flag:

- **`--work-dir <path>`** — the repo moved on disk (renamed parent,
  moved between drives, cloned to a new path). Pass `--mkdir` if the
  new path doesn't exist yet. A task with a session is keyed to the
  folder that session started in, so a move elsewhere is refused unless
  you add `--fresh`: it detaches the session (kept in the task's
  session history, `flow show task --json`), drops the task to backlog,
  and the next `flow do` / `flow do --here` starts a new session in the
  new folder. `flow done` never releases a session. A session already
  started in the new folder can instead take the task over with `flow
  do --here <slug> --force` (old session kept in history, work_dir
  follows). Refused for a done task (reopen first) or a running auto run.
- **`--status <s>`** — primary use case is rolling a `done` task back
  to `in-progress` so `flow do` will reopen it (the do-from-done path
  is gated). Also handy for in-progress → backlog to "demote" a task
  you're not actively working on. Setting backlog → in-progress on a
  task with NULL session_id errors with a pointer at `flow do` /
  `flow do --here`. Starting work with `flow auto` or
  `flow run playbook` also attaches a session. Any non-backlog status
  requires a session ID. Setting the existing status preserves the time of the status change,
  but updates the task timestamp used by date filters.
- **`--priority <p>`** — change a task or project priority. Same enum
  as creation: high|medium|low.
- **`--terminal-group <name>` / `--clear-terminal-group`** (project) —
  where `flow do` opens the project's task tabs in terminals that
  group tabs. Today that's Rex: the name is a Rex session label,
  created if missing (e.g. all `tekion-*` projects → `tekion`). Unset
  = the tab opens wherever `flow do` ran. Other terminals ignore it.
- **`--assignee <name>` / `--clear-assignee`** — set or clear the task
  assignee. Convention: NULL = "self" (default); any other value =
  "assigned to that name". The list/show output surfaces the assignee
  only when it's non-null.
- **`--due-date <date>` / `--clear-due`** — set or clear the due date.
  Date formats: `YYYY-MM-DD`, `today`, `tomorrow`, weekday names, `Nd`.
- **`--waiting "<X>"` / `--clear-waiting`** — set or clear the
  `waiting_on` freeform note (see Waiting on someone). Status stays in-progress;
  the note is just there to remind the user.

There is **no** `--session-id` flag. The session_id is owned by
`flow do` / `flow do --here`; manual rewriting was a foot-gun
(silent overwrite of an existing binding) and the lane is gone. Use
`flow do --here <slug>` from inside the session you want to bind.

At least one field-changing flag must be given. `--work-dir` is an
escape hatch — do not run it as a workaround for a bug in `flow do`;
surface the bug instead.
