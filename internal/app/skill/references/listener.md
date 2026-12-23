# Legacy listener

## Fallback: listener discipline (wake off: `FLOW_NO_WAKE=1`)

Only in a BOUND session in interactive Claude Code, with global wake
off and without `bus:no-auto-wake`, arm exactly ONE listener at session start so mail WAKES you instead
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

Codex and unattended runs never arm listeners. A blocking inbox pop in
an unattended session can consume mail without delivering it to the agent.

**Safety net (Claude and Codex):** a PreToolUse hook also surfaces any
just-arrived unread item — directed message OR broadcast — right before a
tool runs, so a mid-turn "stop, don't do X" reaches you before the action
it would cancel. The hook acknowledges the messages it delivers inline.
This is the busy-session half of harness wake and the auto-run delivery
path.
