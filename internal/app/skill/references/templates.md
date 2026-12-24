# Brief templates

> Loaded on demand from the flow skill's resident core (SKILL.md). This file holds the full workflow; the core keeps a one-line trigger pointing here.

**Driver brief (Start a driver in SKILL.md):** the brief for work the
user states (every interactive task is a driver). The goal is a section
here, never a separate entity. Write it over the stub `flow add task`
created (Read first). The rules live in references/driver.md; the brief
carries one line pointing there, not a rules section.

```markdown
# <name>

Role: driver, follow flow skill references/driver.md

## Goal
<the user's words, verbatim>

## Done when
*Agree with the user on the first turn.*

## Context
project: <slug>; work_dir: <path>; <what the user said that matters>

## Decisions
- YYYY-MM-DD: <one line per user decision>
```

Write the user's own Done when instead of the placeholder only when they
stated it; otherwise keep the placeholder until the user agrees. While it
stands, flow prints an `INTAKE TURN` line. It is not a deferred section.

A section is "deferred" if its body is the literal string
`*Deferred — fill in at task start.*` or `*Deferred*`. The bootstrap
session detects this and offers the user a deferred-section prompt
(Execution-session bootstrap).

If a section has no content, leave the heading with an italic "none"
underneath. Don't omit headings — the parallel structure makes the
briefs scannable.

Projects use a shorter template: `What / Why / Where / Scope`. No
"Done when", no "Open questions" (projects are ongoing).

## 7. The task brief format

Use this as a literal template when writing `brief.md` files. Section
headings are fixed; content is whatever came out of the interview.

```markdown
# <task name, verbatim>

## What
<one sentence from the interview, no editorializing>

## Why
<short paragraph capturing the user's reason>

## Where
work_dir: <absolute path>

## Done when
- <bullet 1 from acceptance criteria>
- <bullet 2>
- <bullet 3>

## Out of scope
- <non-goal 1>

## Open questions
- <question 1>
- <question 2>

---
*Before you start on this task, read CLAUDE.md in the work_dir and any
nested CLAUDE.md files in the subtree you plan to modify. Then read
every file under `updates/` (if any exist) to catch up on prior
progress.*
```

**Thin task brief (intake-minimal):**

```markdown
# <name>

## What
<one sentence from intake>

## Why
*Deferred — fill in at task start.*

## Where
work_dir: <path>

## Done when
*Deferred — fill in at task start.*

## Out of scope
*Deferred*

## Open questions
*Deferred*

---
*This brief is thin. Before you start substantive work, the bootstrap
session will prompt you to fill in the deferred sections.*
```

**Playbook brief template:**

```markdown
# <name>

## What
<one sentence describing what each run does>

## Why
<short paragraph>

## Where
work_dir: <absolute path>

## Each run does
- <step 1>
- <step 2>
- <step 3>

## Out of scope
- <non-goal 1>

## Signals to watch for
- <signal 1>

---
*Run with `flow run playbook <slug>`. Each run gets its own session
and a snapshot of this brief at run time. Editing this file does not
retroactively change past runs.*
```

Notes:
- No "Done when" — playbooks are never done.
- "Each run does" replaces "Done when" as the action-oriented section.
- "Signals to watch for" replaces "Open questions" — playbooks are
  long-running, so the relevant prospective concern is signals to
  notice and respond to, not open questions to resolve.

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

Use `flow show` to locate the destination. Save the update as a file.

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
