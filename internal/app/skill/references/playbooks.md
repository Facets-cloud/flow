# Playbooks — add, run, first-run capture

> Loaded on demand from the flow skill's resident core (SKILL.md). This file holds the full workflow; the core keeps a one-line trigger pointing here.

### 4.12 Add a playbook

**Triggers:** "add a playbook", "create a playbook for X",
"track this as a playbook", "this is something I'll re-run".

Look up the intended folder and project. Ask once for missing details
about the goal, steps, scope and signals to watch for. Ask before making
a missing directory. Use the named project if supplied, or leave it
unattached when the request calls for a standalone routine.

Draft the brief with What, Why, Where, Each run does, Out of scope and
Signals to watch for headings.
Show the draft and get agreement, then run `flow add playbook <name>` with
the agreed work directory and optional project. Read the stub before
writing. Offer a first run after saving. Wait for an explicit run request.

### 4.13 Run a playbook

Treat "fire the X agent" as a request to run that playbook.
Use the run modes in the core. `--here` requires an unbound session.
`--auto` returns immediately; check the run task later if needed. Use
`flow run playbook --help` for launch-time instructions and model flags.
Every run uses the brief snapshot given by `flow show task <run-slug>`.
Load the skill if needed and follow the run snapshot.

#### Persisting in-run adjustments back to the playbook

A playbook run executes against a **frozen snapshot** of the playbook's
`brief.md`. Sometimes during a run the user adjusts the procedure —
"let's always do X here", "change the approach for step 3", "this step
should also check Y". When that happens, the run-time session has two
sources of truth diverging:

- The run's `brief.md` snapshot — what THIS run is executing against
- The playbook's live `brief.md` — what FUTURE runs will inherit

If the user's adjustment is meant to apply only to this run, do nothing
extra. But if it's a procedural improvement worth keeping, the live
playbook brief should be updated — otherwise next week's run forgets
the lesson.

**Trigger this prompt when:** the user makes a non-trivial procedural
change during a run — adds a step, changes the approach for a step,
adds a signal to watch for, narrows or expands scope. Tiny tactical
tweaks ("skip step 4 today, the system is offline") don't count;
durable changes do.

**When a person is present, ask what to keep.**

- **Persist to playbook** updates the live brief.
- **Just this run** applies the change to this run only.
- **Both** updates the live brief and adds a note in its `updates/` folder.

In an auto run, record proposed changes in the result for interactive review.

**Important rules:**

- **Never edit the run-task's own `brief.md`** to change future behavior.
  That's a frozen snapshot — editing it has no effect on future runs and
  obscures what the run actually executed against.
- **The live playbook brief lives at `~/.flow/playbooks/<slug>/brief.md`.**
  Edit that file directly when persisting.
- **The "Both" option** is the right answer when the change is worth
  capturing AND its rationale is non-obvious from the diff alone — the
  update note explains *why*, the brief edit captures *what*.
- **Do not auto-persist without asking.** Even a clear improvement may
  be deliberately scoped to this run by the user.

#### First-run capture (special case)

The **first run** of a playbook is where the actual procedure
crystallizes. The brief was written aspirationally; concrete commands,
scripts, decision rules, and edge cases get discovered for the first
time. Without active capture, all that learning evaporates when the run
closes.

**Detection:** the bootstrap prompt sets a banner — "⚡ THIS IS THE
FIRST RUN OF THIS PLAYBOOK ⚡" — when the run-task is the only
non-archived `kind=playbook_run` row for its `playbook_slug`. Treat
that as your signal.

**First-run capture with a person present.** Auto runs record these
candidates in their result for interactive review.

1. **Scripts and commands.** When you write a script, settle on a
   concrete command, or develop a snippet that wasn't in the brief,
   offer to capture it in the live brief, choose **Save as sidecar file**,
   or keep it for this run only.

2. **Edge cases / signals.** When the user hits a condition the brief
   didn't anticipate, ask the user whether to add it to the "Signals
   to watch for" section of the live brief.

3. **End-of-run capture sweep.** Before `flow done`, ask:

   > "Capture anything from this run back to the playbook before closing?"
   > - Yes — walk me through what to capture
   > - No, close out as-is

   On "walk me through": list the candidate captures (scripts produced,
   decisions made, edge cases hit, commands actually used). Offer each
   one individually so the user can opt in
   per-item.

**Sidecar files vs brief edits:**

- **Brief edits** are for *procedural* changes — additions to "Each run
  does", new "Signals to watch for", clarified scope. Inline content
  that every future run benefits from seeing during bootstrap.
- **Sidecar files** (`playbooks/<slug>/<topic>.md`) are for *artifacts*
  — scripts, decision trees, sample outputs, reference tables. Things
  that future runs may or may not need; they're surfaced under `other:`
  in `flow show playbook` and loaded on-demand by the run session.

**Capture-back is a primary deliverable of the first run.** Not an
afterthought. After the first run, the playbook should be
substantially more concrete than it started.
