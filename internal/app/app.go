// Package app implements the flow CLI — personal task and Claude session
// manager backed by SQLite.
package app

import (
	"fmt"
	"os"
)

// Version holds the binary version string, set by main.go from a
// `-ldflags -X main.version=<tag>` build. Defaults to "dev" if main
// never assigns it (e.g. tests linking the package directly).
var Version = "dev"

// Run is the entry point for the CLI. Returns an exit code.
func Run(args []string) int {
	if len(args) == 0 {
		printUsage()
		return 0
	}
	cmd, rest := args[0], args[1:]
	// Help can be requested without an initialized store. Skip the command
	// housekeeping so a help lookup cannot consume notices or run upgrades.
	if hasHelpFlag(args) {
		return runCommand(cmd, rest)
	}
	if cmd == deferredStopCommand && len(rest) == 0 {
		return cmdDeferredStop()
	}

	// Auto-upgrade the skill + SessionStart hook if the binary version
	// has changed since the last install. Skipped for `init`, `skill`,
	// and `--version` — those manage the skill themselves or need to
	// run before any install state exists. See maybeAutoUpgradeSkill.
	switch cmd {
	case "init", "skill", "--version", "-v", "version", "-h", "--help", "help", "__auto-exec", "__owner-tick", "__remind-tick", selfUpgradeArg:
		// no auto-upgrade
	default:
		maybeAutoUpgradeSkill()
	}

	// A hook-triggered DB upgrade saves notices nobody saw (a failed
	// backup, demoted tasks); show them on the next interactive command.
	switch cmd {
	case "hook", "__auto-exec", "__owner-tick", "__remind-tick", selfUpgradeArg:
	default:
		if n := takeMigrationNotice(); n != "" {
			fmt.Fprint(os.Stderr, n)
		}
	}

	rc := runCommand(cmd, rest)
	// Upgrade the binary after the command, so the command never waits.
	// See maybeSelfUpgrade.
	if selfUpgradeTrigger(cmd) {
		maybeSelfUpgrade()
	}
	return rc
}

// runCommand runs the subcommand cmd and returns its exit code.
func runCommand(cmd string, rest []string) int {
	switch cmd {
	case "--version", "-v", "version":
		fmt.Println(Version)
		return 0
	case "init":
		return cmdInit(rest)
	case "add":
		return cmdAdd(rest)
	case "do":
		return cmdDo(rest)
	case "auto":
		return cmdAuto(rest)
	case "__auto-exec":
		// Hidden: the detached supervisor entry point for `flow do --auto`.
		// Not listed in usage; invoked only by autoLauncher.
		return cmdAutoExec(rest)
	case "__owner-tick":
		// Hidden: the detached owner-tick supervisor. Invoked only by
		// ownerTickLauncher (via `flow owner tick-due`).
		return cmdOwnerTick(rest)
	case "__remind-tick":
		return cmdReminderTick(rest)
	case selfUpgradeArg:
		// Hidden: the detached automatic upgrade. Invoked only by
		// startDetachedSelfUpgrade.
		return cmdSelfUpgrade()
	case "upgrade":
		return cmdUpgrade(rest)
	case "run":
		return cmdRun(rest)
	case "stop":
		return cmdStop(rest)
	case "done":
		return cmdDone(rest)
	case "show":
		return cmdShow(rest)
	case "list":
		return cmdList(rest)
	case "edit":
		return cmdEdit(rest)
	case "update":
		return cmdUpdate(rest)
	case "progress":
		return cmdProgress(rest)
	case "owner":
		return cmdOwner(rest)
	case "archive":
		return cmdArchive(rest)
	case "unarchive":
		return cmdUnarchive(rest)
	case "workdir":
		return cmdWorkdir(rest)
	case "skill":
		return cmdSkill(rest)
	case "transcript":
		return cmdTranscript(rest)
	case "status", "harness-status":
		return cmdHarnessStatus(rest)
	case "stats":
		return cmdStats(rest)
	case "hook":
		return cmdHook(rest)
	case "message", "msg":
		return cmdMessage(rest)
	case "remind":
		return cmdRemind(rest)
	case "wake":
		return cmdWake(rest)
	case "connector":
		return cmdConnector(rest)
	case "human":
		return cmdHuman(rest)
	case "peer":
		return cmdPeer(rest)
	case "inbox":
		return cmdInbox(rest)
	case "broadcast", "post":
		return cmdBroadcast(rest)
	case "watch":
		return cmdWatch(rest)
	case "-h", "--help", "help":
		printUsage()
		return 0
	}
	fmt.Fprintf(os.Stderr, "error: unknown subcommand %q\n", cmd)
	printUsage()
	return 2
}

func printUsage() {
	fmt.Println(`flow — personal task and agent-session manager

Setup:
  flow init [--harness claude|codex|prx|antigravity]
  flow skill install [--force] [--harness claude|codex|prx|antigravity]
  flow skill uninstall [--harness claude|codex|prx|antigravity]
  flow skill update [--harness claude|codex|prx|antigravity] [--strip-legacy]   (--strip-legacy: drop old flow hooks from ~/.claude/settings.json now)
  (default: every present harness — binary on PATH or config home exists)
  flow upgrade [--check] [--force]             (install the latest release now; flow also upgrades
                                                itself after a command and refreshes an older skill —
                                                FLOW_NO_AUTO_UPGRADE=1 stops both)

Create:
  flow add project "<name>" --work-dir <path> [--slug <s>] [--priority h|m|l] [--mkdir]
  flow add task    "<name>" [--slug <s>] [--project <slug>] [--work-dir <path>] [--mkdir] [--priority h|m|l] [--due <date>] [--assignee <name>]
                   (from a task-bound session: records that task as parent, inherits its project)

Sessions:
  flow do                <ref> [--harness claude|codex|prx|antigravity] [--fresh] [--dangerously-skip-permissions] [--model <m>] [--effort <e>]
                         [--with <text>|--with-file <path>]
  flow do --auto         <ref> [--harness claude|codex|prx|antigravity] [--model <m>] [--effort <e>] (run headlessly in the background; self-completes via flow done)
  flow auto "<name>" --brief <file|-> [--slug <s>] [--priority h|m|l] [--work-dir <path>] [--mkdir] [--harness claude|codex|prx|antigravity] [--model <m>] [--effort <e>]
                         (one-shot: add task + write brief + do --auto; from a driver session the child
                          gets it as parent and is auto-watched; refused inside an auto run)
  flow done              [--stop] <ref>
  flow stop              <task>
  flow hook session-start                      (SessionStart hook handler — Claude: the flow plugin's hooks.json)

Read:
  flow show task       [<ref>] [--json]              (--json: stable machine-readable view — harness, session, live, bg/auto run)
  flow show project    [<ref>]
  flow transcript      [<ref>] [--compact] [--json]  (readable transcript; --json: harness-neutral entries)
  flow status          [<ref>...] [--json] [--record]  (one STATE per task: Done|Backlog|Down|Stuck|Working|Waiting|Idle; alias harness-status)
  flow stats           [--since all|<N>d] [--project <slug>] [--card|--png] [--out <path>]
  flow list tasks    [--status ...] [--project ...] [--priority ...] [--tag <t>] [--since ...] [--include-archived] [--harness]
                     [--include-done] [--kind regular|playbook_run|all]
  flow list projects [--status ...] [--include-archived]
  (flow list tasks|projects|playbooks|runs|tags also take [--format table|json|tsv] [--no-color] [--no-truncate])
  flow list tags                                            (every tag in use, with per-tag task counts)

Edit / mutate:
  flow edit        <ref>
  flow update task    <ref> [--work-dir <path>] [--mkdir] [--fresh]   (--fresh: detach the session, kept in history, so a bound task can move)
                            [--status <s>] [--priority h|m|l]
                            [--assignee <name>] [--clear-assignee]
                            [--due-date <date>] [--clear-due]
                            [--waiting "<who or what>"] [--clear-waiting]
                            [--tag <t> ...] [--remove-tag <t> ...] [--clear-tags]
                            [--project <slug>] [--clear-project]
  flow update project <ref> [--priority h|m|l] [--work-dir <path>] [--mkdir] [--terminal-group <name>] [--clear-terminal-group]
  flow progress <percentage> ["<note>"]                                      (report 0-100 milestone progress on the current session's task)
  flow do        <ref> [--harness claude|codex|prx|antigravity] [--fresh] [--dangerously-skip-permissions] [--force]   (--harness picks a new task's harness; with --fresh it re-pins a started task, old session kept in history; --force overrides the live-session guard)
  flow do --here <ref> [--force]                                              (bind THIS harness session to the task; --force replaces a prior binding, kept in history, and moves work_dir to this session's folder)
  flow do --bg   <ref> [--fresh] [--dangerously-skip-permissions] [--with ...]   (terminal-free background agent — claude --bg — instead of a tab; same as FLOW_TERM=bg. flow do takes no "-- <args>" passthrough: leftovers are a usage error)
  flow archive   <ref> [--delete]                                             (--delete: permanently remove a task or project row + its directory)
  flow unarchive <ref>

Message bus (directed + broadcast, CLI-only — see Message bus in the flow skill):
  flow message <assignee>[/<task-slug>] "<body>" [--urgent] [--options "A|B"] [--fyi] [--attach <file>]
                                     (message a human — "user" is the local human — or the
                                      session bound to a task; never your own address; alias: msg.
                                      Flags may come in any order; the body is positional or
                                      --body "<text>". --options = answer choices, --fyi = never
                                      ping; both only for mail to the human. --attach copies a
                                      file in, repeatable: 25 MiB/file, 100 MiB, 20 files.)
  flow remind (at <time> | in <duration>) (--with <instruction> | --with-file <path>) [--task <slug>]
  flow remind when <cmd> --matches <regex> (--with <instruction> | --with-file <path>) [--every <duration>] [--expires <when>] [--task <slug>]
  flow remind list [--task <slug>] [--json]
  flow remind rm <id>
  flow wake log [<task>] [--json]                 (audit explicit wake attempts)
  flow wake <slug> --notice-file <file>           (explicit push to the task's live harness)
  flow wake log --notice-file <file>             (explicit push to a task named "log")
  flow broadcast "<one-liner>"       (fan out to whoever watches this task/project/assignee; alias: post)
  flow inbox [--as <assignee>] [--json]           (what's pending; --as user = the human's queue)
  flow inbox pop [--wait] [--timeout <s>] [--as <assignee>] [--json]
                                     (THE consumption API: atomically consume the oldest — answers,
                                      delivers, clears; loop it freely; --wait blocks until mail)
  flow inbox stats                   (wait-time metrics)
  flow watch <task|project|assignee> [--as <assignee>] | --list | --rm <target>

Human connectors (opt-in pings for asks to the human — skill references/connectors.md):
  flow connector add <dir|sample>    (validate, install, store its secret, send a test notification;
                                      <sample> = a built-in name such as macos — no checkout needed)
  flow connector list
  flow connector list --available    (built-in sample connectors)
  flow connector remove <name>       (delete the connector and its secret)
  flow connector test [<name>]
  flow connector priority <name> <n>|--clear   (ping order: lower n first, next tier only on failure)
  flow connector escalate <dur>|off  (unseen after <dur> → ping the next tier; max 24h)
  flow human reply <id> "<text>"     (connectors only, FLOW_CONNECTOR_TOKEN: answer → asking task's inbox)
  flow human seen <id>               (connectors only: mark seen without answering)

Peer hubs (other flow homes, via a role-"peer" connector — skill references/peers.md):
  flow peer add <name> --via <connector> --at <endpoint>
  flow peer list | show <name> | rm <name> | block <name> | unblock <name>
  flow message <peer> "<body>" [--options "A|B"] [--urgent] [--fyi] [--reply-to <id>] [--attach <file>]
                                     (to another hub's human, ≤4000 chars; never <peer>/<task>)
  flow peer deliver --at <endpoint> --ref <their-id> [--reply-to-ref <our-id>] [--to <task>]
                    [--kind ask|fyi] [--options "A|B"] [--attach <file>] "<body>"   (connectors only;
                                      --to = the local task this mail lands in)

Workdirs:
  flow workdir list
  flow workdir add <path> [--name <nickname>]
  flow workdir remove <path>
  flow workdir scan [<root>] [--add]

Playbooks:
  flow add playbook   "<name>" --work-dir <path> [--slug <s>] [--project <slug>] [--mkdir]
  flow run playbook   <slug> [--dangerously-skip-permissions] [--model <m>] [--effort <e>]   (spawn a new tab; --model/--effort also work with --auto)
  flow run playbook   <slug> --here                              (bind THIS harness session to the new run; no new tab)
  flow run playbook   <slug> --auto                              (run the playbook headlessly in the background)
  flow show playbook  <ref>
  flow list playbooks [--project <slug>] [--include-archived]

Owners (autonomous, self-prompting controllers — see Owners in the flow skill):
  flow add owner     "<name>" --work-dir <path> [--every <dur>] [--slug <s>] [--project <slug>] [--mkdir] [--model <m>] [--effort <e>]
  flow owner list                              (alias: flow list owners)
  flow owner show    <slug>                     (alias: flow show owner <slug>)
  flow owner start|pause <slug>                 (start reactivates a paused OR retired owner)
  flow owner start   <slug> [--model <m>] [--effort <e>]   (also change the model/effort every tick runs on)
  flow owner tick    <slug> [--auto]            (wake now; interactive by default, --auto = headless)
  flow owner next    <slug> --in <dur> | --at <when>   (self-pace the next wake)
  flow owner retire  <slug> [--delete]`)
}
