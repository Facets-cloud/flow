# Driver delegation: spawning auto children

There is always a task the user drives interactively (`flow do <slug>`).
That bound session is the **driver**. Use the first decision in SKILL.md.

```
user -> flow do <task>              (interactive, unchanged)
        driver session (bound)
        |- talk, design, decisions, answers          -> inline with the user
        |- self-contained work                       -> flow auto helper
        |     child: headless -> flow message user/<driver> at milestones
        |            -> writes findings as an update note -> flow done
        |- inbox event wakes the driver -> check the evidence -> report
        `- live/prod change: child plans + gates, driver applies with the user
```

The SessionStart hook points every bound, human-driven session at
references/driver.md (the driver rules). Unbound sessions, auto children
and playbook runs never get it.

## Driver tasks

Every interactive task is a driver (the `driver` tag is optional and
changes nothing). It owns its outcome end to end and is the single place
the user talks to. Use the delegation criteria in SKILL.md.
Never use the harness's built-in Agent/subagent tool for it: a flow child
has its own task, brief, transcript and close-out sweep.

```
 user ◀──▶ DRIVER (every interactive task)
           ├─ talk, design, decisions
           ├─ check each child’s evidence
           ├─ live/prod applies
           └─ self-contained work → flow auto children
                  child dead → driver inbox gets a crash notice
```

### Driver habits

- **Lead with what changed.** When child mail arrives or the user comes
  back ("status", "what happened"), open with done / blocked / dead
  children before anything else. A dead child arrives as a crash notice
  from flow: check its log and re-run or take it over.
- **Needs from you.** End any turn that needs the user with a numbered
  list they can answer in one line:
  ```
  Needs from you:
  1. Keep the 9 unread keys in app_secrets? (yes/no)
  2. PVC copy or fresh volume?
  ```
  Check the child’s state. Use `flow message user/<child> "<answer>"` while
  it runs, or `flow do --auto <child> --with "<answer>"` if it is done.

## What qualifies (delegate without asking)

A subtask qualifies when its outcome is checkable and it needs no
judgment calls from the user mid-way:

- **Scans / inventories**: "scan services deployed in Elastic Beanstalk",
  "list every module still on the old provider".
- **Audits**: "audit blueprint variables for hardcoded secrets",
  "check which envs override X".
- **Fact-finding**: "find which repo owns this queue and who deploys it".
- **Repro debugging**: "reproduce the failing release locally and find
  the first bad commit".
- **Bulk / mechanical passes**: "demote these 40 literals to variables",
  "rename the field across all instances".
- **Fix + PR + verify**: "raptor fix, raise a PR, then test with the PR
  binary".

## What stays inline

- Design, architecture, ASCII diagrams, trade-off discussion.
- Decisions only the user can make; anything ambiguous.
- **Live / prod changes**: the child may plan, dry-run and prepare, then
  stop at the gate. The driver applies with the user watching.

## How

1. Write the child's brief to a file (or pipe it on stdin).
2. Run `flow auto "<name>" --slug <s> --brief <file>` (or `--brief -`).
   It adds the task (parent = this task, project inherited, this
   session auto-watches it), writes brief.md, and launches
   `flow do --auto`. Optional: `--priority`, `--work-dir`, `--mkdir`,
   `--harness`. It refuses with no brief, or a blank one.
3. Mention running work by plain name only when it matters. End the turn once the helper starts so the user can continue the conversation.
4. The child reports with `flow message user/<driver>`; harness wake
   brings each report to you (Message bus): pop in the foreground when a
   flow-bus notice asks for it. Act on inline mail directly. No listener to arm.
5. When the child says it is done, open the update note it names
   (`flow show task <slug>` lists it) and check its evidence against Done when, then report.
   If the evidence is missing or weak, send the helper back or hand off a check.

Prefer this over the harness's built-in Agent/subagent tool for multi-step
work: a flow child has its own task, transcript, brief and close-out
sweep, and survives this session.

If the helper failed to start and you take over its work, archive its task
with `flow archive <slug>` after confirming no helper is active. This removes
the stale item from active work and preserves its history.

## Choosing the child's harness

When more than one harness is installed, the driver block adds a
`harnesses available for children: claude, codex` line. Pick each
child's harness by the **user's stated preference**. No automatic
switching, and never read usage numbers.

```
 preference in kb/user.md / said this session? ── yes ─▶ use it
        │ no
 can ask the user? ── yes ─▶ ask ONCE "Run children on Claude or Codex?"
        │ no (headless)          └─▶ save to kb/user.md, use it
        ▼
 caller's harness (flow auto with no --harness, as today)
```

- **Ask once.** Use the harness's question tool if it has one. Save the
  answer to `kb/user.md` as a KB entry using the format in "Knowledge-base facts", e.g.
  "prefers Codex for auto children". Reuse it after that without asking
  again.
- The user can override per child ("run this one on Claude"): pass
  `--harness <name>` for that child only; don't rewrite the KB unless
  they say the preference changed.
- No preference and no one to ask: omit `--harness`, so the child runs
  on the caller's harness.

### Limit hit → offer the other harness

A child that ends `dead` may have hit a usage limit. Check its auto-run
log (`flow show task <slug>` → `auto_run_log:`) and `flow transcript
<slug>`:

- **Claude**: `You've hit your … limit` in the log; in the transcript
  `quotaLimits.status:"rejected"` or `error:"rate_limit"`.
- **Codex**: `rate_limit_reached_type` set, or a usage-limit error in
  the log.

Then tell the user which limit was hit and when it resets (quote the
reset time from the message), and offer to re-run on the other harness.
On yes, spawn a NEW child with the same brief and `--harness <other>`
under a new slug (e.g. `<slug>-codex`): the old task is pinned to its
harness. No DB edits, no re-pinning. The same applies to the driver
itself: if its own harness hits its limit, the user can open
the work in the other harness (references/harness-transfer.md).

## Choosing the child's model

`flow auto` takes `--model <m>` and `--effort <e>` and passes them to the
child's harness as given (claude `--model`/`--effort`, codex `-m` and
`model_reasoning_effort`, prx `-model`/`-thinking`, Antigravity `--model`/`--effort`). The task keeps them,
so a resumed or woken child stays on the same model. Leave both off and
the child gets the harness default.

Routine or CLI-heavy children (run these commands, check this output,
apply this known fix) can run on a cheaper model. A cheaper model can't
look things up as well, so prepare the brief first and put in it
everything the child would otherwise have to discover:

- real ids: project, environment, resource names, paths
- the exact `--help` text of each subcommand it will run, not just the
  top-level help
- 2-3 example commands in the right shape
- the steps, in order

Keep the brief small. Pasting a whole skill doesn't help.

## Complete launch example

Run this from the repository in the driver chat after agreeing the goal
and finish criteria. Adapt the work name, unique slug and brief to match.

```sh
brief_file=$(mktemp) && cat > "$brief_file" <<'BRIEF' &&
# Add CSV export

## Goal
Add CSV export for the current filtered task list.

## Where
Use the repository and branch where this ran. Find the task list command and its tests.

## Done when
CSV preserves the active filters, includes a header, and escapes commas,
quotes and newlines. Cover those cases with tests and run the app suite.

## Gates
Keep changes local. Ask the parent before any push, PR or deployment.

## Report
Follow the auto-run prompt for parent messages and the result note.
Write the result before marking your task done.
BRIEF
flow auto "Add CSV export" --slug add-csv-export --work-dir "$PWD" --brief "$brief_file"
```

## Child brief template

```markdown
# <one-line goal>

## Goal
<what to produce and why it matters to the driver task>

## Where
<repo / work_dir, branch or worktree rules, files that matter>

## Done when
<checkable criteria: file written, tests green, PR open with URL>

## Gates
<what it may do on its own vs. stop at: e.g. "plan only, do NOT apply
to prod", "may push a branch and open a PR, do NOT merge">

## Report
- flow progress <percentage> "<short note>" at meaningful milestones:
  report an initial value when work begins, advance at substantial
  milestones (keep notes short and factual; avoid reporting every tiny
  operation), report 100 only after implementation and verification are
  complete (never merely because code was written), and update progress
  before reporting blocked when useful. Complements, never replaces,
  parent messages and update notes.
- flow message user/<driver-slug> "<=200 chars" at each milestone, when
  done, and when blocked. Body is positional.
- Write findings as an update note on your own task; name it in the
  final message.
- never block waiting for a reply: keep working. Arm no inbox listener;
  a message (for example from the user via the hub) surfaces as a
  flow-bus notice. Act on inline mail directly. Only when the notice asks, pop it in the foreground.
  If a decision truly needs the user, set waiting_on, message the driver, and exit.
- For a slow external wait (CI or review), set `flow remind when ...` and exit instead of polling.
- When Done when is met: flow done <slug>, then exit.
```

## Reporting rule (one rule)

- Parent live: the child messages `user/<parent>` at milestones, done,
  and blocked. No Stop broadcast nudge in auto runs, so it arrives once.
- Progress: every auto child reports milestone progress with
  `flow progress <percentage> "<short note>"` (initial value at start,
  substantial milestones only, short factual notes, `100` only after
  implementation + verification, and updated before reporting blocked
  when useful). This complements — never replaces — parent messages and
  update notes.
- Parent done/archived: the child still writes its update note and sends
  its done/blocked report to the human as `flow message user "FYI: …" --fyi`.
  flow's own dead-child notice falls back to the human the same way.
- No parent: update note; the human hears only at done/blocked. If the run
  ends dead, flow itself pings the human (normal, not FYI) with the slug,
  brief first line and log path. Owner-tagged tasks are left to the owner.

## Result contract

Every child with a parent is told, in its auto prompt, to:

- write its findings or result as an update note on its own task
  (`tasks/<slug>/updates/YYYY-MM-DD-<kebab>.md`) before `flow done`;
- make its final `flow message user/<parent>` name the slug and the
  update file (body <=200 chars);
- never spawn its own children.

## PR trailer (every bound session)

A pull request description opened from a flow-bound session (tab or
headless child) ends with this exact line, last in the body, after any
harness footer:

```
Shipped from a [flow](https://github.com/Facets-cloud/flow) task.
```

Add nothing to it (no task slug, no session id). It is an instruction the
SessionStart hook injects, not an enforcement; the user drops it with
`FLOW_PR_TRAILER=off` (also `0`/`false`).

## No grandchildren

Delegation is one level deep. An auto child may not spawn a grandchild:
`flow auto` refuses inside an auto run (the `FLOW_AUTO_RUN` env marker or
the bound task's live auto run), and the child's prompt says so. If the
work needs splitting, the child says so in its result and the driver
decides.
