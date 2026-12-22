# Message bus — full reference (§4.18)

flow's bus is mail between sessions and the human. One SQLite-backed
store in flow.db. A message is **unread** until consumed by inline delivery,
`flow inbox pop`, or an explicit read. flow ships no notification UI; the user
polls their own queue however they like.

## The two purposes — pick the verb by intent

Everything on the bus serves one of two goals. Decide which you're in
before choosing a verb.

### 1. Reach out to the user / get instructions

When the user is AFK and you need something only they can give — a
decision, a permission, or a long task they're waiting on is finished —
message the human:

```
flow message user "coinswitch-gcp-migration: prod release plan ready, needs your approval"
flow message user "blocked on your GCP login — state bucket perms broken" --urgent
```

- `user` (the reserved local human) stays **unread** until a human has
  seen it, whatever any reader did with it — it never expires while
  unread. Hook notices to the human split it as "N ask(s) await you · M
  FYI" (FYI = broadcasts) and show the top items by id; items a hook showed
  in an interactive session are marked seen on the human's next typed
  prompt there.
- Use ONLY for the three cases above. NOT for routine progress, and not
  when the user is clearly active in this session (they'll see it live).
- ONE message per wait — NEVER re-send.
- Body ≤500 chars, lead with the ask, name the task slug for context.
- Files: `--attach <file>` (repeatable; any address) copies each into
  `$FLOW_ROOT/attachments/<id>/` — the recipient sees absolute paths in
  `flow inbox`/`pop`, and `--json` carries `"attachments"`
  `[{name,size,sha256,path}]`. 25 MiB/file, 100 MiB/message, 20 files,
  regular files only. Prefer a path over pasting long content.
- Ack is automatic when the user replies in THIS session — a prompt they
  actually type; `--with` injections, auto runs, owner ticks, /loop and
  wakeup firings never count (a hook injects
  "answered after <duration>" — factor the elapsed time in; re-verify
  stale state after a long wait). The human can also mark it read from
  their own terminal with `flow inbox read <id>`. Agents never consume
  the human's mail: `pop` skips it in every mode, and an agent's
  `inbox read <id>` on it is display-only.
- `--urgent` marks a truly blocking ask: it always pings an installed
  connector (see below), even when an earlier ask from this task is
  still unseen.
- Command form: the body is positional (`flow message user "..."`) or
  `--body "<text>"`, and flags (`--urgent`, `--body`, `--reply-to`,
  `--options`, `--fyi`) may come in any order — `flow message --urgent user "..."` works too. Any
  OTHER `--flag` is rejected with an error, never silently stored as the
  body.

**Headless auto mode — one reporting rule.** A `flow do --auto` agent runs
with no human watching. Its prompt carries the rule:

- **Parent live** → `flow message user/<parent>` at milestones, when done,
  and when blocked (the parent auto-watches it; no Stop broadcast nudge
  fires in auto runs, so progress never arrives twice).
- **Parent done/archived** (flow rejects the message) → still write the
  update note, then send the done/blocked report to the human as an FYI:
  `flow message user "FYI: <slug> done — see <update file>" --fyi`. A child
  that dies is reported the same way by flow itself.
- **No parent** → result in an update note; message the human ONLY when
  done or blocked, naming the note. Never routine progress.
- **No inbox listener, ever.** An auto run must not arm a Monitor, a
  background `flow inbox pop --wait` loop, or `flow watch`: nobody reads a
  headless listener's output, so `pop` would ack mail into a void and the
  listener dies with the run (flow refuses `pop --wait` under
  `FLOW_AUTO_RUN`, exit 3, so a stray loop stops). A parent's instruction
  is delivered inline before the child's next tool call. Act on it
  directly and pop in the foreground only when a notice asks.

**Need a decision while the user may be away → ask with choices.**

```
flow message user "<q>" --options "A|B"
flow message user "deploy-v2: ship to prod now?" --options "Yes|No|After 6pm"
```

- The reply arrives in YOUR inbox as a message with `reply_to=<id>` (your
  inbox Monitor wakes you; it reads `<choice> — <note>`). It comes later — never block
  waiting for it: carry on with other work or end the turn.
- If the user installed a connector (for example the macOS dialog in
  `examples/connectors/macos`), flow pings them. If no connector is
  installed, it just waits in the user's inbox like any other ask.
- One ping per task until the human has seen it, so don't re-ask. A second
  ask is stored but not re-pinged.
- **Progress / FYI → `--fyi`:** `flow message user "imports 3/5 done" --fyi`
  is stored and listed but never pings. Use it for anything the human
  doesn't need to act on.
- When `flow done` prints a `note for the user:` block (once per install, at
  25 closed tasks), pass it on to the human in the same reply you report the
  close in — once; never repeat it in later turns.
- `--options` and `--fyi` are only for mail to the human (exit 2 on a
  task address), and they don't combine with each other or with `--urgent`.
- How connectors work, and how to write one → read **references/connectors.md**.

### 2. Collaborate with peers

Coordinate or hand off between task sessions, and keep subscribers in
the loop:

```
flow message user/tekion-hub-network "state file moved — re-read before release"
flow message user/tekion-hub-network "answered: use us-east-1" --reply-to 80a7ae52
flow broadcast "imports done, 3 drifts left"     # FYI to watchers
```

- Address the task as `<assignee>/<task-slug>` and say what the peer should
  do. For urgent task work, use `--wake` to request a resume if it is Down.
  For routine handoffs, send a plain message.
- `--reply-to <id>` stamps the parent message id so a routed reply carries
  lineage — the receiver sees which message it answers (the bus doesn't
  thread, so without this a routed reply arrives contextless).
- `flow broadcast "<one-liner>"` fans out to every CURRENT watcher of the
  task's slug, its project, or its assignee — you never pick recipients,
  and new watchers don't get older broadcasts. Broadcasts never escalate;
  if someone specific must act, message them too. A Stop hook nudges you
  to broadcast when the task has watchers and your last one is >30m old;
  skip freely if nothing notable happened.

## Address grammar

`<assignee>[/<task-slug>]`

- `user` — the local human (tasks with no assignee belong to them).
- `<name>` (e.g. `shashwat`) — another assignee. No cross-machine
  transport yet: it queues locally with a warning; delivery lands with
  flow-workspace.
- `<assignee>/<task-slug>` — the SESSION bound to that task. Sessions are
  addressed ONLY this way: a bare token is always an assignee (a person),
  never a task slug.
- `self` is a legacy alias for `user`. `user` and `self` are reserved and
  can never be task slugs.
- You can NEVER message your own address — a session cannot mail its own
  inbox, and the human cannot mail their own queue (flow rejects both).
  Done/archived tasks are also rejected (undeliverable).

## Watching

```
flow watch <task|project|assignee>   # subscribe to a topic's broadcasts
flow watch <target> --as user        # subscribe the USER, not this session
flow watch --list / --rm <target>    # inspect / unsubscribe
```

Subscribe to whatever you depend on or coordinate with. Tasks you spawn
are wired automatically:

```
parent P (bound session, no listener)
  flow add task C     -> C.parent_slug = P, user/P now watches C
  flow do --auto C    -> prints whether user/P watches C
child C (headless)
  prompt: flow message user/P at milestones and when done/blocked
  -> lands in P's inbox -> harness wake notifies P (idle: a pushed
     notice; busy: next tool call / turn end)
```

With wake off (`FLOW_NO_WAKE=1`) a Claude parent hears them only through
the Monitor fallback above.

## Consuming: unread vs. everything

```
flow inbox                    # list UNREAD mail (identity-aware)
flow inbox --all              # list everything retained (read + unread), each labelled
flow inbox read <id>          # show ONE message by id (any status) and mark it read
flow inbox pop                # consume the oldest unread, exit 1 if empty
flow inbox pop --wait --timeout 300
flow inbox pop --wait --keep-unread   # wake on mail WITHOUT acking it (reader/relay)
flow inbox --as user          # list the HUMAN's unread mail (never pop it)
```

Identity is implicit: a bound session consumes its own task's mail; an
unbound/human invocation consumes the user's. `--as <assignee>` targets a
human queue directly (pop on `user` returns nothing: human mail — messages
and broadcasts to `user` — is never popped, in any mode). Pops are atomic claims, so concurrent consumers of
one queue never double-pop. `--json` on inbox/pop/read emits
machine-readable rows.

- `pop` on an unread message to another assignee's queue (a transport
  worker draining `--as <name>`) ACKS it → **read**. The local human's
  own queue is never popped.
- `pop --keep-unread` returns the message but leaves it un-acked — it's
  been handed to a reader, still awaiting the human's answer, so it stays
  immortal until actually read. This is the primitive a forwarder/relay
  needs: be woken by mail it must pass along WITHOUT consuming the answer.
- `read <id>` targets a specific message out of arrival order (pop is
  oldest-first only). Only the message's RECIPIENT changes its state (the
  bound session of its task, or `--as <assignee>` for a person's queue);
  anyone else gets a read-only display.

## Harness wake — mail reaches you, no listener

A bound session arms NO listener: flow delivers mail itself (`flow
message`, a watched `flow broadcast`, child reports, dead-child pings).

Use `flow message user/<task> "<body>" --wake` when the task must act now.
Flow attempts delivery according to the task's state.

- **Working.** A plain message queues for the next tool call or turn-end
  hook. `--wake` uses that same delivery path and leaves the session running.
- **Idle.** A plain message can start a turn if the harness has a live push
  channel. Claude uses a socket or its fallback waiter. Codex uses its
  thread queue. Mail can stay queued if a push is unavailable or fails.
  `--wake` uses the same live delivery path.
- **Down (stopped).** A plain message queues for the next session activity
  or inbox read. `--wake` also attempts to resume an in-progress task.
  Tasks with auto-run history resume as auto runs. Other sessions resume
  in the background on their pinned harness. Claude and prx use their
  own background launchers. Codex and Antigravity use tmux. Both former
  terminal and background sessions are eligible when Flow reports Down.
- **Done or archived.** Both forms reject the send. Message the human if
  they need the information. A scheduled reminder can reopen a Done task
  when it rings.

If the push or resume fails, the message stays queued for later delivery
or an inbox read. Read the wake line even when the message command succeeds. Run `flow wake log <task>` to see
recorded attempts for that task, or omit the task for all entries. Each
entry shows the time, sender, recipient, outcome and reason. Use `--json`
for structured output. A push or resume records the wake result. The
inbox tracks whether the message was read.

Idle Antigravity sessions can leave mail queued (issue #253). A resumed
background Codex session may wait for approval to run `flow done` (issue #254).

A `[flow-bus wake]` notice shows up to five messages. Act on those
messages directly. Pop in the foreground until empty when the notice
says `+N more` or is count-only and asks you to pop. Set
`FLOW_WAKE_INLINE=off` to restore count-only delivery.

The `bus:no-auto-wake` task tag disables automatic mail wakes only:
pushes, the Claude rewake waiter and retries, Stop blocks, PreToolUse
notices, SessionStart and UserPromptSubmit inbox counts, and the
unread-mail-while-idle Stuck nudge. Mail stays pending for
`flow inbox pop`. Anyone can still wake the task explicitly with
`flow wake <slug> --notice-file <file>`, which pushes the file's text
through the task's live harness Waker.

A push can be swallowed. The receiving prompt hook acknowledges only
the message IDs in the prompt, and PreToolUse and Stop can still deliver
unread mail. An idle Claude session whose push went unread gets one
waiter re-nudge after roughly 30 seconds. Codex has no waiter, so a
swallowed queue push waits for the next prompt or send. A wake notice
never counts as the human typing.
`flow message` prints what happened: `woke <slug>` or `stored: <reason>`.
Ordinary pushes skip closed tasks, running auto tasks, and the human. `flow inbox wait` is the non-acking wait (returns when unannounced
mail lands; leaves it unread).

## Fallback: listener discipline (wake off: `FLOW_NO_WAKE=1`)

Only with global wake off, and only in a BOUND session (one bound to a
flow task without `bus:no-auto-wake`), arm exactly ONE listener at session start so mail WAKES you instead
of waiting for your next tool call. An unbound (dispatch) session never
arms one: it runs as the human's identity, so a loop there would sit on
the human's own queue. Which recipe depends on what you do with each
message.

Claude Code's Monitor tool may be a deferred tool: load its schema first
with ToolSearch `select:Monitor`. It has NO `persistent` parameter, and
`timeout_ms` is REQUIRED (default 300000, max 1800000); the monitor is
killed at expiry and you get a notice. Always pass the max.

**Consumer** — you fully handle each message yourself (act on it, answer
it). This is the default for a normal task session. `pop` acks as it goes:

    Monitor(
      description: "flow inbox",
      timeout_ms: 1800000,
      command: "while true; do flow inbox pop --wait --timeout 300 --json; rc=$?; [ $rc -eq 3 ] && break; [ $rc -ne 0 ] && sleep 5; done")

**Reader / relay** — you forward or merely observe, and must NOT ack (the
message is answered elsewhere — e.g. you relay it to the user and they
answer over that channel). Use `--keep-unread` so watching never silently
consumes someone else's mail:

    Monitor(
      description: "flow inbox relay (read without acking)",
      timeout_ms: 1800000,
      command: "while true; do flow inbox pop --wait --timeout 300 --keep-unread --json; rc=$?; [ $rc -eq 3 ] && break; [ $rc -ne 0 ] && sleep 5; done")

Each popped message is one JSON event that wakes you; `--json` is silent
on timeouts (zero noise). The loop sleeps 5s after any failed pop (no hot
respawn loop if flow is mid-upgrade or the DB is locked) and exits when
pop returns 3: this session's task is done or archived, so its inbox is
closed for good. When the Monitor expires (timeout_ms reached)
you get a notice: re-arm it immediately with the same call. After a
compaction the SessionStart hook re-fires and repeats this recipe.
Keep one listener per identity. After a relay forwards a message and the
human answers, ack the specific one with `flow inbox read <id>`.

**Codex: no listener at all.** Codex has no Monitor tool, and its shell
tool kills a backgrounded child as soon as the command returns (measured
on codex-cli 0.166: under 0.5s). A background `flow inbox pop --wait`
therefore never listens, and mail already pending when it is armed is
acked at once into output the model never reads — lost. So a Codex
session (interactive or auto) arms no listener; flow refuses `pop --wait`
there (exit 3) and the SessionStart hook says so. Mail reaches it through
the flow-bus notices (PreToolUse before each tool call, the Stop check at
turn end, UserPromptSubmit when the user types, and a queued prompt when
idle — harness wake). Act on inline mail directly. `flow watch` still
works: watched reports arrive the same way.

**Codex sandbox: run flow BARE.** A regular Codex session runs in
`workspace-write`, where flow.db is read-only. `$CODEX_HOME/rules/flow.rules`
(written by `flow skill install`) lets `flow message|inbox|broadcast|watch|
show|list|transcript` out with no prompt — but only as a bare top-level
command. `VAR=… flow`, `cd … && flow` or a wrapper script stays sandboxed
and fails with "readonly database". Other flow commands need Codex approval.

**Safety net (Claude and Codex):** a PreToolUse hook also surfaces any
just-arrived unread item — directed message OR broadcast — right before a
tool runs, so a mid-turn "stop, don't do X" reaches you before the action
it would cancel. The hook acknowledges the messages it delivers inline.
This is the busy-session half of harness wake and the auto-run delivery
path.

## For the user: notification UX is yours

flow never notifies. Poll your queue from cron, a launchd job, a shell
loop, or a dedicated monitor task, and pipe into any notifier:

    flow inbox --as user --json            # non-destructive peek (unread)
    flow inbox read <id>                   # mark one read (from your terminal)

`flow inbox stats` reports answered/pending counts and wait times.
Reminder cadence and dedup are your script's business — flow keeps only
the queue.

Retention is automatic and row-count based: the newest 1000 rollable rows
are kept (read rows, delivered peer mail, and broadcasts of any status).
Unanswered questions to the human never expire — whether still unread or
handed to a relay and awaiting the answer. Task close-out (`flow done` /
`flow archive`) removes the task's undeliverable rows, its watches, and
its nudge stamp.

Unread directed mail bounces when a task closes.
