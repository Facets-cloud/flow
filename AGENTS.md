# flow — repo conventions

## What this is

A Go CLI (`flow`) that manages personal tasks and bootstraps per-task Claude Code sessions. SQLite via `modernc.org/sqlite` (pure Go, no CGO).

## Build and test

```bash
# Build (produces ./flow in the repo dir, which is on PATH)
make build
# or: go build -o flow .

# Full install (build + PATH + init + skill + hook)
make install

# Run all tests (fast — no network, no real iTerm/Claude)
make test
# or: go test ./...

# Run a single test
go test -run TestE2EFullRoundtrip -v ./internal/app/
```

Tests use `$FLOW_ROOT` pointed at a temp directory and override `$HOME` so nothing touches real `~/.flow/` or `~/.claude/`. External dependencies (osascript, claude CLI) are mocked via package-level function vars.

## Project structure

```
flow/
├── main.go                          # thin entry point — calls app.Run()
├── internal/
│   ├── app/                         # CLI commands and dispatch
│   │   ├── app.go                   # Run(), printUsage()
│   │   ├── helpers.go               # flagSet()
│   │   ├── add.go                   # flow add project|task
│   │   ├── archive.go               # flow archive|unarchive
│   │   ├── do.go                    # flow do — session spawner
│   │   ├── done.go                  # flow done
│   │   ├── due.go                   # flow due
│   │   ├── edit.go                  # flow edit
│   │   ├── hook.go                  # flow hook session-start
│   │   ├── init.go                  # flow init, flowRoot(), kbSeeds()
│   │   ├── list.go                  # flow list tasks|projects
│   │   ├── priority.go              # flow priority
│   │   ├── show.go                  # flow show task|project
│   │   ├── skill.go                 # flow skill install|uninstall|update
│   │   ├── transcript.go            # flow transcript — session jsonl reader
│   │   ├── waiting.go               # flow waiting
│   │   ├── workdir.go               # flow workdir
│   │   ├── bootstrap.go             # UUID gen, session file scanning
│   │   ├── resolve.go               # task/project slug resolution
│   │   ├── slug.go                  # name-to-slug conversion
│   │   ├── skill/SKILL.md           # embedded lean skill core (//go:embed skill)
│   │   ├── skill/references/*.md     # on-demand workflow references (embedded)
│   │   └── *_test.go
│   ├── flowdb/                      # SQLite data layer
│   │   ├── db.go                    # models, CRUD queries
│   │   ├── migrate.go               # versioned migrator (user_version), OpenDB
│   │   ├── baseline.go              # migration v1: every pre-versioning schema step
│   │   ├── testdata/schemas/*.sql   # historical flow.db fixtures (scripts/gen-schema-fixtures.sh)
│   │   └── db_test.go
│   ├── iterm/                       # iTerm2 tab spawning
│   │   └── iterm.go
│   ├── terminal/                    # macOS Terminal.app tab spawning
│   │   └── terminal.go
│   ├── warp/                        # Warp tab spawning (warp:// URI + osascript keystroke)
│   │   └── warp.go
│   ├── zellij/                      # zellij tab spawning
│   │   └── zellij.go
│   └── spawner/                     # backend selection + dispatch
│       └── spawner.go
├── Makefile
├── README.md
├── CLAUDE.md
├── .gitignore
├── go.mod
└── go.sum
```

## Package responsibilities

- **`internal/app`** — all CLI command handlers, dispatch, shared helpers. One file per subcommand. Imports `flowdb` and `spawner`.
- **`internal/flowdb`** — model structs (`Project`, `Task`, `Workdir`), scan helpers, CRUD queries, and the versioned schema migrator (`migrate.go` + `baseline.go`). All DB access via `database/sql` + `modernc.org/sqlite`.
- **`internal/spawner`** — picks a terminal backend at runtime (`$ZELLIJ` > `$FLOW_TERM` > `$TERM_PROGRAM` > historical iTerm default) and forwards `SpawnTab` to it. Exposes `Override` for test pinning.
- **`internal/iterm`** — osascript-based iTerm2 tab spawning. Exposes `iterm.Runner` for test mocking.
- **`internal/terminal`** — osascript-based macOS Terminal.app tab spawning. Requires Accessibility for the cmd-T keystroke via System Events.
- **`internal/warp`** — Warp tab spawning via `warp://action/new_tab` URI + osascript keystroke of a self-deleting per-spawn shell script. Exposes `warp.Runner`, `warp.OpenURL`, `warp.WriteScript` for test mocking. Requires Accessibility (same gate as Terminal.app).
- **`internal/zellij`** — zellij CLI–based tab spawning. Active when `$ZELLIJ` is set in the environment.

## Conventions

- **No CGO.** Pure Go SQLite driver (`modernc.org/sqlite`).
- **Flag parsing:** `flag.FlagSet` with `ContinueOnError`, not `flag.Parse()`. Created via `flagSet()` helper in `internal/app/helpers.go`.
- **Exit codes:** 0 = success, 1 = runtime error, 2 = usage error.
- **Timestamps:** RFC3339 strings everywhere (never Unix timestamps).
- **Tests:** Table-driven where possible. Command tests live alongside source in `internal/app/`. `e2e_test.go` exercises the full command surface in sequence.
- **No mocks for DB.** Tests use real SQLite in a temp directory. Only osascript is mocked (via `iterm.Runner` function var).
- **Skill file is the source of truth** for how Claude sessions interact with flow. If the skill says something, the code must support it.
- **Skill embed path:** the entire `internal/app/skill/` directory — the lean resident `SKILL.md` plus `references/*.md` — is embedded at compile time via `//go:embed skill` (an `embed.FS`) in `internal/app/skill.go`. `Harness.InstallSkill(fs.FS)` walks the tree and writes it under `~/.claude/skills/flow/`, so `SKILL.md` lands next to `references/`. After editing any of them, rebuild for `flow skill update` to pick up changes.
- **Progressive disclosure / lean core:** `SKILL.md` is loaded resident by the Skill tool and re-billed as cache on every turn, so it's the dominant token cost — keep it lean. Rarely-needed workflows live in `references/*.md` (loaded on demand via Read), each reachable from a one-line trigger in `SKILL.md`. `TestSkillCoreIsLean` caps `SKILL.md` size; `TestSkillReferencesAreReachable` forbids orphan references; content assertions run against the full corpus (`skillCorpus`) so relocating a section never loses it. Move new low-frequency workflows into `references/`, not the core.
- **Upgrade notes:** a PR that changes agent-facing behaviour (hook context, skill workflows, bus etiquette, harness rules) adds a bullet under `## Unreleased` in `internal/app/skill/references/upgrade-notes.md`; rename the heading to the tag at release. Running sessions are pointed there by the one-time `[flow-upgrade]` hook notice (`internal/app/upgradenotice.go`).

## Data directory layout

```
~/.flow/
  flow.db
  kb/{user,org,products,processes,business}.md
  projects/<slug>/brief.md
  projects/<slug>/updates/*.md
  tasks/<slug>/brief.md
  tasks/<slug>/updates/*.md
```

## Things to watch out for

- **Claude hooks ship as a skills-dir plugin, never in `~/.claude/settings.json`.** `flow skill install|update`, `flow init` and the implicit refresh write `~/.claude/skills/flow/.claude-plugin/plugin.json` (NO `skills` key — it would rename the skill `flow:flow`) and `hooks/hooks.json`, generated from `flowHooks()` + the rewake waiter by `pluginHooks()` in `internal/app/skill.go`, each command prefixed `FLOW_HOOK_SRC=plugin` (`pluginCommand`) — an env prefix, not a flag, so a rolled-back older binary ignores it instead of exiting 2, which Claude treats as "block"). Codex and prx still get config-file merges. `TestSkillInstallDoesNotTouchSettingsJSON` and the e2e step pin "no settings.json write".
- The bare hook strings (`hookCommand`, `userPromptSubmitHookCommand`, `stopHookCommand`, `preToolUseHookCommand`, `postToolUseHookCommand`, `rewakeHookCommand`) are the exact-match keys for Codex/prx hook files and for stripping the legacy `~/.claude/settings.json` entries older flow versions wrote. Changing one orphans existing installations.
- **Harness event log (`internal/app/harnessevents.go`):** every flow hook appends one normalized line (`session-start`, `turn-start`, `tool-start`, `tool-end`, `step`, `turn-end`) to `$FLOW_ROOT/harness/events/<session_id>.jsonl`; `flow status` (`harnessstatus.go`) replays it into the task STATE. That is why PostToolUse is installed again (in `flowHooks()`, recording tool-end only — no bus delivery) and why the Claude Pre/PostToolUse matcher is `*`: a tool the matcher skips looks like a stalled model step and reads as Stuck. agy has no PostToolUse; its `PreInvocation` after the first in a turn records `step`. Recording must never fail a hook (errors swallowed; `FLOW_NO_HARNESS_EVENTS=1` disables it). Never persist raw tool input: tool-start carries only `toolInputSummary` (program + subcommand, a path or a host, secrets scrubbed). Logs are 0600 in a 0700 dir; storage (`harnesseventlog.go`) serializes appends and compaction (snapshot + tail past 256 KB) on `events/.lock`. Stop records turn-end only when it does not block. Claude's `StopFailure` (a turn an API error ended — usage/rate limit, overload) goes to `flow hook stop-failure`, a plugin-only hook appended in `pluginHooks()` (not `flowHooks()`: no other harness has the event), which records turn-end with `error`; the turn then reads Stuck "turn failed" until the next turn-start. Liveness treats a recorded pid as alive only while the process holding it started before the event that recorded it (pid reuse → Down), and the argv fallback only accepts harness executables (`isHarnessCommand`).
- **Antigravity hooks speak agy's protocol, not Claude's.** `internal/harness/antigravity` writes flow's hooks into a flow-owned plugin (`~/.gemini/config/plugins/flow/{plugin.json,hooks.json}`; agy's schema: hook name → events). UserPromptSubmit and PreToolUse both install on `PreInvocation` (agy has no prompt event, and its PreToolUse can only gate). `internal/app/hook_antigravity.go` translates: a payload with `conversationId` and no `session_id` is agy's (`hookIsAntigravity`); output becomes `injectSteps` system messages, a Stop block becomes `{"decision":"continue"}`, and a silent handler still answers `{}`. The prompt handler acts once per turn (`agyNewTurn`: `invocationNum == 0`; `initialNumSteps` grows within a turn, so it is no turn key) and re-injects the session-start context on the first turn in a new agy process (`agyRelaunched`), since agy fires SessionStart for new conversations only. agy's terminal sandbox (default unless `--dangerously-skip-permissions`) denies reads, writes and exec under `$HOME` outside the workspace, so the agy session-start context (`agySandboxHint`) tells the agent to run `flow` with BypassSandbox; hooks run outside the sandbox.
- **Duplicate-copy claim guard (`internal/app/hookguard.go`):** while a pre-plugin install still has its settings.json entries, Claude runs both copies of every handler in parallel. Each handler calls `hookLoses(handler, src, payload)` right after reading its payload: an O_EXCL claim file under `$FLOW_ROOT/hooks/claims/` (flock-serialized), keyed on a native id where the input has one (`tool_use_id` for PreToolUse, `prompt_id` for UserPromptSubmit; no window) or else on sha256(handler, session, raw stdin) valid for 5s. First copy runs, the other exits 0 silently. Claims are taken only while `mayHaveTwoCopies` holds: a Claude hook (env or `hook_event_name` in the payload) AND legacy entries in settings.json (re-read every call, so a downgrade that re-adds them re-arms the guard) or within a minute of a strip. Every new `flow hook *` handler must register `--src` (`hookSrcFlag`), call `hookLoses`, and get a `hookHandle` case if its input has a unique id. A plugin copy records the session as on plugin (`$FLOW_ROOT/hooks/plugin/<sid>`).
- **Legacy strip (`internal/app/legacystrip.go`):** runs automatically ONLY from the plugin copy of `flow hook session-start` (`FLOW_HOOK_SRC=plugin` — proof the plugin loads), and only when no other Claude session flow can see (ps + `claude agents`) is live; skipped with `FLOW_NO_AUTO_UPGRADE`. Ordinary commands and `flow skill install|update` never strip; `flow skill update --strip-legacy` forces it. A strip is flock-serialized, re-checks settings.json after removing, and announces itself once (`announceLegacyStrip`: a human FYI on the bus, plus a stderr line only for the forced CLI path); `$FLOW_ROOT/hooks/legacy-stripped` stamps the last strip (the guard's grace window only — never a "done" switch). settings.json edits keep key order and are atomic (`internal/harness/claude/settingsio.go`).
- `do.go` uses `openConcurrentDB` (`flowdb.OpenDBImmediate`: `_txlock=immediate`) for safe concurrent access. Every open gets `busy_timeout(30000)` and `foreign_keys(1)` via the DSN.

## Schema migrations

flow.db's schema version is `PRAGMA user_version`. `OpenDB` reads it; at the latest version the open is one read with no write lock. Otherwise the migrator takes `BEGIN IMMEDIATE` (foreign keys off), re-reads the version, and only if migrations are still pending takes a `VACUUM INTO` backup to `$FLOW_ROOT/backups/` under that lock (newest 3 kept; a failed backup warns and the migration proceeds), so concurrent first opens back up once, before migrating. The pending migrations in `internal/flowdb/migrate.go` then run in that one transaction, followed by a `foreign_key_check` that fails on any violation not present before migrating. Violations are compared by child table + FK columns + the row's primary key and FK values, never rowid or FK ordinal, which a table rebuild changes. Hooks discard stderr, so in a hook (`flowdb.DeferNotices`) a failed backup or a baseline data fix that demotes tasks is saved to `$FLOW_ROOT/migration-notice.txt`; the next SessionStart context (outside auto runs) or interactive command shows it once. v1 (`baseline.go`) is every schema check the pre-versioning OpenDB ran on each open, and it accepts every historical shape.

Rules for a schema change:

- **Append a `Migration` to `migrations`.** Never edit, reorder or remove a shipped one, including the baseline.
- **Additive is non-breaking.** New tables, nullable or defaulted columns, and indexes keep older binaries working, because queries name their columns explicitly. Set `Breaking: true` only when an older binary would misread or corrupt the new shape. That raises `schema_meta.min_binary_schema`, and older versioned binaries (the release that introduced the migrator and later) then refuse the DB with "run `flow upgrade`". Hooks treat that as unbound. Pre-versioning binaries never read the floor and will still open the DB, so a breaking change can't rely on the floor alone to keep them out.
- **Rebuild tables dynamically.** A rebuild (CREATE new, copy, DROP, RENAME) takes its copy list from `pragma_table_info`, never a hard-coded list, so unknown or legacy columns (`tasks.deleted_at`) survive.
- **Data fixes go in the same migration as their schema change.**
- **No DDL anywhere else.** `ALTER/CREATE/DROP TABLE|INDEX`, `PRAGMA user_version`/`foreign_keys` and `columnExists(` outside `migrate.go`/`baseline.go` fail `TestNoSchemaWritesOutsideMigrations`.
- **Fixtures:** `TestUpgradeFromEveryFixture` migrates every `internal/flowdb/testdata/schemas/*.sql` (one per distinct released schema, plus `drift-*` hand-made shapes) and requires the fresh-DB schema with all rows kept. After a release that changes the schema, run `scripts/gen-schema-fixtures.sh` (it builds every tag in Docker, which is slow) and commit the new fixture. Add drift shapes under `scripts/schema-drift/`.
- Tests override `$HOME` — any code that calls `os.UserHomeDir()` will see the test's temp dir, not the real home.
