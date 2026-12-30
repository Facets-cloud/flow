# Actions after flow upgrades in a running session

After a `[flow-upgrade]` notice, reload the installed skill first. Stop
any old inbox Monitor with TaskStop unless the current skill permits the
legacy fallback for this session. Handle inline mail directly and pop
only when a notice asks. In a sandboxed Codex session use bare flow
commands when covered by its command approval rules.

## Unreleased

- New chats with a person present bind to a Flow task before implementation, debugging, research or testing. Quick questions can stay unbound.
- Bound driver chats get the same driver guidance at session start and on each prompt. Auto runs, playbook runs, and headless Claude runs are told to stay within their brief.
- Driver replies end with a "Reminders set by flow" block when the chat has active reminders beyond those shown under "Waiting on". Use a conditional reminder with an expiry for checkable waits.
- Drivers hand off all self-contained work, including small fixes, and answer questions directly.
- If a helper exits with its task open, check `flow remind list --task <slug>` for a pending reminder before restarting it.
- `flow message` accepts a bare open task slug unless the name belongs to
  a known assignee or peer. Unknown and closed recipients return an error.
- Quote names containing spaces in `flow add task` and `flow add project`.
  Both commands reject extra words after the name with exit code 2.
- `flow auto` exits with code 1 in an unbound Claude, Codex, or Antigravity
  chat. Bind the chat to a Flow task before retrying. Bind first to set a
  reminder for a target that has never had a Flow session. If Flow cannot
  resume a task when a reminder fires, it sends the reason to the human inbox.
- Autonomous tasks report milestone progress with `flow progress <percentage> "<short note>"`.
  Report an initial value when work begins, advance at substantial milestones,
  and report `100` only after implementation and verification are complete.
  Update progress before reporting blocked when useful. This complements,
  never replaces, parent messages and update notes.
- Background prx and Claude sessions no longer inherit the launching session's
  task marker or session id. A Claude background daemon started before the
  upgrade keeps its old environment and passes it to new sessions until it
  restarts. `claude daemon stop --any` ends its background sessions, so ask
  the user before running it.

## v0.1.12

- `flow broadcast` prints nothing when nobody watches the task.
- `flow message` to a done or archived task now errors. Use `flow message <assignee>/<task> "<body>" --wake` to request a resume for an in-progress task that is Down.
- For timed or external waits, prefer `flow remind` and end the turn after arming it.
- Use `flow remind in 30m --with "<instruction>"` for a one-shot task wake. Done tasks reopen when the reminder rings.
- Use `flow remind when '<cmd>' --matches '<regex>' --with '<instruction>'` to wake when a successful shell check matches.

## v0.1.0

Apply these actions only if your running session predates the Claude hook
plugin migration, you are rolling back, or the described notice appears.
Release history is in the [project changelog](https://github.com/Facets-cloud/flow/blob/main/CHANGELOG.md).

- **Claude Code: flow's hooks now come from the flow plugin** inside the
  skill folder (`~/.claude/skills/flow/`, `flow@skills-dir`), not from
  `~/.claude/settings.json`; flow no longer writes that file. A session
  started before the upgrade keeps its old hooks until it restarts
  (`/reload-plugins` or a restart switches it over); nothing fires twice
  meanwhile. flow removes its old `settings.json` entries by itself only
  when the plugin's own SessionStart runs (proof the plugin loads) and no
  other Claude session flow can see is live; that session needs no
  restart. The strip leaves an FYI in the user's inbox. `flow skill update
  --strip-legacy` forces it (and prints a stderr line). If the plugin never
  loads (older Claude Code, a policy that blocks plugins, the plugin
  disabled), the old entries stay and keep working. A plain `claude`
  started outside flow before the strip is invisible to the live check and
  may lose flow hooks until restarted. The skill is still named `flow`. If
  the user disabled the plugin, the plugin's hooks stay off — leave that
  choice to them; any old `settings.json` entries still run until the user
  runs `flow skill update --strip-legacy` (or uninstalls the skill).
- **Rolling flow back** to a version without the plugin re-adds the
  `settings.json` entries while the plugin stays in the skill folder. The
  newer binary's hooks re-read `settings.json` on every invocation and
  claim again, so nothing doubles while a plugin-aware flow runs the hooks.
  An older binary has no claim guard: until the user upgrades again, every
  flow hook can fire twice per event (doubled SessionStart context or
  nudges; harmless but noisy). To roll back cleanly, run `flow skill
  uninstall --harness claude` with the newer binary first, then install
  the older one.
- **Database upgrade notices.** If a hook upgraded flow.db and the backup
  failed or tasks were demoted to backlog, the next SessionStart context
  carries that notice: tell the user at the start of your reply, as it says.
