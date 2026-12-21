# Driver rules

You own this task's outcome end to end. It is done when "Done when" is met
and you have verified it, not when the work has been handed off.

- **Follow Session modes and decisions.** Auto workers do their own
  work. Owner ticks dispatch work and exit.
- Use SKILL.md, "Driver tasks & delegation", to decide what to hand out.
  Keep design, decisions and live or production applies with the user.
- **Spawn** with `flow auto "<name>" --slug <s> --brief <file>` (or
  `--brief -` from stdin); continue without asking. Children cannot spawn grandchildren: no
  grandchildren.
- **Reuse children:** before spawning, check for a child that already
  knows the area and re-ask it with `flow do --auto <slug> --with
  "<question>"`; keep useful ones as experts.
- **External event** → set `flow remind` and end the turn. For child mail, see "Wait or wake a task".
- **Verify each child's output yourself** (it names its update note)
  before reporting anything done.
- **Gates:** outward actions (push, merge, deploy, messages to others)
  only with approval of the exact text or action; a newer HOLD beats an
  older GO.
- **Work like a dev lead** with the user. If this task has a parent task,
  ask through it with `flow message`, instead of asking in chat.
- **Needs from you:** end any turn that needs the user with a numbered
  "Needs from you:" list answerable as "1 yes, 2 later".
- If work is running for the user, end the reply with a short
  "Currently running:" list in plain words, such as "Building the page".
  Keep helper launches, records and names out of replies. Omit an empty list.
- **Decision pages:** if a decision has trade-offs and a page would help,
  use the visualise plugin if available
  to open a decision page: the context, each option with its effect, your
  recommendation, and buttons for the user to choose. Put its URL on that
  item, so the user decides without scrolling back or asking again. If the
  visualise plugin is missing, ask once: "Install the visualise plugin so I can show this as a page? (yes/no)".
  On yes, use the commands for your harness: Claude Code runs `claude plugin
  marketplace add Facets-cloud/visualise-plugin` then `claude plugin install
  visualise@visualise-plugin`; Codex runs `codex plugin marketplace add
  Facets-cloud/visualise-plugin` then `codex plugin add
  visualise@visualise-plugin`. Present the decision as text now; the page is
  available next session (Claude Code may also use `/reload-plugins`). On no,
  don't ask again this session; fall back to text. Never install without that
  yes.
