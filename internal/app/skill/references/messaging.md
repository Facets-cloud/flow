# Diagnose mail and wake delivery

Handle bodies delivered inline. Pop task mail only when the notice asks,
in the foreground. If human mail is waiting, tell the person and leave it
unread. Never arm a listener in normal delivery, auto runs or Codex.

Check the sender's outcome. “Woke” reports delivery to a session,
“stored” means queued, and neither means the recipient acknowledged it.
Only the recipient may acknowledge. Ask or FYI flags for the human are
explained in the core. Urgent asks can offer choices and use a configured
notification connector. A routine ask follows the connector's settings.
An interactive notice can show items to the human. A later prompt they
type records those items as seen. Agent-injected prompts do not count.

Attachments use repeatable `--attach <file>` and copy regular files into
`$FLOW_ROOT/attachments/<id>/` (25 MiB per file, 100 MiB per message, 20 files).
The recipient sees paths in the inbox and `--json` includes
`"attachments"` entries with name, size, SHA-256 and path.

## Address grammar

`<assignee>[/<task-slug>]`

- `user` — the local human (tasks with no assignee belong to them).
- `<name>` — a recorded local assignee or a registered peer. For an
  unknown name, check `flow list tasks` for the address and retry.
- `<assignee>/<task-slug>` — the session bound to that task. A bare open
  task slug also works unless it matches a known assignee or peer.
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

Child tasks automatically subscribe their parent to updates. Watched
broadcasts and FYIs wait for the next activity, while directed mail uses
normal wake rules.

## Consuming: unread vs. everything

```
flow inbox                    # list UNREAD mail (identity-aware)
flow inbox --all              # list everything retained (read + unread), each labelled
flow inbox read <id>          # show ONE message by id (any status) and mark it read
flow inbox pop                # consume the oldest unread, exit 1 if empty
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

Normal delivery needs no listener. Directed task mail can wake the session.
A watched broadcast or FYI waits for the next session activity.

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

A `[flow-bus wake]` notice can include up to five messages. A notice can
ask you to drain overflow or a count-only delivery. Set
`FLOW_WAKE_INLINE=off` to use count-only delivery.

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

## For the user: notification UX is yours

An installed connector can notify the human. Without a connector an ask
waits in the inbox. See references/connectors.md for settings. To inspect the queue:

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
