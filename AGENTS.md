# AGENTS.md

A herdr plugin written in Go (`herdr-agentisan`) and its development tooling,
structured so autonomous coding agents can change it safely. Every rule below
is enforced by a gate — if you break one, CI blocks the merge.

## Bootstrap

```bash
go mod download && task build
uvx pre-commit install   # once per clone; wires the git pre-commit hook
```

That is the whole bootstrap. Tool dependencies (golangci-lint, gosec,
govulncheck, modernize) are pinned in `go.mod` under the `tool` directive and
resolve through `go tool` — there is nothing to install globally and no
version to keep in sync by hand. `task tools` lists what is pinned.

Requires Go 1.26.12+ (pinned by the `toolchain` directive in `go.mod`; earlier
1.26 patches carry reachable stdlib advisories that `govulncheck` fails on,
most recently GO-2026-7049 in `net/http`, fixed in 1.26.12)
and [Task](https://taskfile.dev). `task --list` shows
everything.

## Commands

| Task | Command |
|------|---------|
| Lint | `go tool golangci-lint run --allow-serial-runners ./...` |
| Format check | `go tool golangci-lint fmt --diff ./...` |
| Vet | `go vet ./...` |
| Run the dashboard race test shard | `go test -race -timeout 5m -cover -covermode=atomic -coverpkg=./internal/... ${AGENTISAN_SHARD_PACKAGES:?empty test package list} -args -test.gocoverdir="$PWD/bin/covdata/covdata-dashboard"` |
| Run the store race test shard | `go test -race -timeout 5m -cover -covermode=atomic -coverpkg=./internal/... ${AGENTISAN_SHARD_PACKAGES:?empty test package list} -args -test.gocoverdir="$PWD/bin/covdata/covdata-store"` |
| Run the daemon race test shard | `go test -race -timeout 5m -cover -covermode=atomic -coverpkg=./internal/... ${AGENTISAN_SHARD_PACKAGES:?empty test package list} -args -test.gocoverdir="$PWD/bin/covdata/covdata-daemon"` |
| Run the workforce race test shard | `go test -race -timeout 5m -cover -covermode=atomic -coverpkg=./internal/... ${AGENTISAN_SHARD_PACKAGES:?empty test package list} -args -test.gocoverdir="$PWD/bin/covdata/covdata-workforce"` |
| Run the rest race test shard | `go test -race -timeout 5m -cover -covermode=atomic -coverpkg=./internal/... ${AGENTISAN_SHARD_PACKAGES:?empty test package list} -args -test.gocoverdir="$PWD/bin/covdata/covdata-rest"` |
| Merge the test jobs' coverage data | `go tool covdata textfmt -i=bin/covdata/covdata-dashboard,bin/covdata/covdata-store,bin/covdata/covdata-daemon,bin/covdata/covdata-workforce,bin/covdata/covdata-rest -o coverage.out` |
| Enforce the coverage floor | `go run ./cmd/devctl coverage --profile coverage.out --min 75 --complete-unlinked` |
| Static security scan | `go tool gosec -quiet ./...` |
| Secret scan (git history) | `go run github.com/zricethezav/gitleaks/v8@v8.30.1 git . --config .gitleaks.toml --no-banner --redact` |
| Dependency vulnerability check | `go tool govulncheck ./...` |
| Report modernisable constructs | `go tool modernize ./...` |
| Check docs match CI | `go run ./cmd/devctl docs-parity` |
| Check for oversized tracked files | `go run ./cmd/devctl large-files` |
| Run all pre-commit hooks | `uvx pre-commit run --all-files` |
| Tidy dependencies | `go mod tidy` |
| Check go.mod is tidy | `git diff --exit-code go.mod go.sum` |
| Install the git pre-commit hook | `uvx pre-commit install` |
| Run the CLI | `task run:cli` |
| Link the plugin into the running herdr | `task plugin:link` |
| Unlink the plugin from herdr | `task plugin:unlink` |
| Run the events' collector into Elasticsearch | `task otelcol:up` |
| Stop the events' collector | `task otelcol:down` |
| Install the binaries | `task install` |
| Show pinned tool versions | `task tools` |
| Rebuild the tdaddy graph | `task tdaddy:index` |
| Which tests your change affects | `task tdaddy:impact` |

Every gate also has a task in `Taskfile.yml` running the **identical**
command. `task check` runs most of them as `deps`/`cmds`; `tidy` and
`modernize` are gates CI runs as their own jobs but are not part of `check`
(running `go mod tidy` or reporting modernizable constructs on every `task
check` would be surprising side effects for a read-mostly gate run). The
tasks are shortcuts, not a second source of truth — this table stays
byte-identical to `.github/workflows/ci.yml`, and the tasks invoke those same
strings. Change a gate and you change all three together.
Run `task test:unit` to select packages and collect fresh race coverage for
all five shards, then `task cover` to merge it and enforce the floor.
The merged profile includes Go's zero-count blocks for packages outside
every test binary, including packages only used through a subprocess.
A package linked by a test binary must contribute blocks from the shards.

`go run ./cmd/devctl docs-parity` enforces exactly that, in every direction: a
gate CI runs must appear here *and* in a task, and a command documented here
must be one CI runs unless it is declared local-only in
`internal/devctl/parity.go`. A command table that drifts from CI teaches the
next agent to "fix" a gate that was never broken.

The last rows are local-only: CI never installs the git hook, runs the
interactive CLI, links into a herdr (it has none), runs the events'
collector (it has no Elasticsearch), or installs into a developer's `GOBIN`
— and the tdaddy rows need a binary CI cannot install (see below).

Two maps in `internal/devctl/parity.go` are escape hatches from this check:
`localOnly` (documented commands CI need not run) and `nonGateTasks` (tasks not
compared against CI at all). **Adding an entry to either weakens the gate.**
Every entry carries a stated reason; if a parity failure tempts you to add a
name, the fix is almost always to make CI and the docs agree instead. The
same check also fails on an entry with nothing behind it — a task or table row
that was deleted while its exemption stayed — because a dead entry silently
exempts whatever is later added under that name.

## Reporting (in a herdr team)

When you work in a herdr-agentisan team, the dashboard and the sidebar show
your item and stage, read from your own words by the turn hooks
(`herdr-agentisan report turn`, ADR-001 A42). Nothing else reads them, and a
turn that states neither changes neither, so your stage ages. Claude and Codex
follow the same rule.

Workers, run `herdr-agentisan worker ctx` in your pane for measured context,
report age in seconds and rotation thresholds. If unavailable, report the
reading as unknown. Your boss can see your ctx in `team status`. Never estimate.

- **Stage:** end the final message of every turn with a line that opens with
  `BOSS:` (you report to a boss) or `STATUS:` (no boss above you), in
  capitals, followed by what you are doing or what you need. It must be the
  very last line of the message, with nothing after it. A status line
  anywhere else, inside a sentence or behind a list marker, is not read. If
  you open a message with a status headline, repeat it as the last line.
  Where your role names its own closing lines, as `roles/review.md` does,
  write those instead: they keep this form.
- **Item:** whenever your task changes, state it on a line that opens with
  `item:`, such as `item: NERD-5370` or `item: PR#100`, directly above the
  status line. One inside a sentence is not read.

```text
item: PR#100
BOSS: #100 fix pushed 273f69f; QA re-checks
```

## Layout

- `.github/workflows/release.yml` — the owner's new protected `vMAJOR.MINOR.PATCH` tag builds one attested Linux/amd64 archive after CI passes on that main commit. The last job saves a draft for the owner to publish.
- `herdr-plugin.toml` — the plugin manifest herdr reads: every action execs `bin/herdr-agentisan <subcommand>`, and its panes are the btop popup and the dashboard split.
- `claude-plugin/` — the Claude Code plugin that gives a worker whose command passes its own `--settings` the turn hooks, and a boss the wake hooks: the sample's (#239, A90).
- `cmd/herdr-agentisan/` — the plugin binary's entrypoint, wiring config, logging (stderr only; stdout is the command's output) and tracing, with no logic.
- `cmd/devctl/` — the development operations CLI's entrypoint, a thin shim.
- `internal/cli/` — the `herdr-agentisan` cobra tree, which parses, calls a domain package and renders, holding no rule of its own.
- `internal/plugin/` — the plugin's domain: the environment herdr injects, the manifest, the actions' logic and the state directory a command finds the daemon under.
- `internal/report/` — an agent pushing its own state (ctx, model, usage, item and stage) to its pane as herdr tokens, from Claude's statusline and Claude and Codex hooks.
- `internal/bossshift/` — the interim boss shift's model gate, its `boss shift` brief and wait commands and the bounded local material for `team digest --read-in`.
- `internal/codexhooks/` — `codex hooks`, which adds the `ctx` and turn hooks to `$CODEX_HOME/hooks.json` after the entries already there, never editing `config.toml` or trusting a hook; tests use temp Codex homes, never the real `~/.codex`.
- `internal/daemon/` — the daemon, one per herdr server: its lifecycle, the plugin socket's ops and the team poll that reconciles workers, pushes tokens, caches snapshots, sends events and notices and delivers queued messages, with the board-mode inbox route in `routelock/`; tests run daemons in process against herdrtest and a scratch state dir, never the real ones.
- `internal/team/` — the team domain model (project, group, logical worker, current pane) built from herdr's lists and `state.db`'s workers, with the `$team` format, the sidebar's tokens and the stage and idle clocks.
- `internal/notice/` — the boss's notices from the team poll, context levels and GitHub, paced, muted and sunk into the inbox or board; pure, so tests build models by hand.
- `internal/workforce/` — the boss's team commands, `team status`, `team up`, `worker spawn`, `worker retire`, `worker ctx`, `send`'s sender and recipient, `message status` and the handoffs, which the daemon runs, with one warning when nothing reaches an unnamed boss (`bossname.go`, #216); tests drive a fake herdr and a fresh state.db.
- `internal/settings/` — the versioned `herdr-agentisan.toml` contract behind `config resolve`: layered settings with provenance, secret references, each worker type's agent per provider and what a committed repo file may set.
- `internal/routing/` — the model and effort each spawned worker starts with, from the embedded routing rules, the `[routing]` facts, the boss's task packet and overrides.
- `internal/jev/` — the client of TypeSafe's System One, which `worker spawn` asks about a coder: one POST, never retried, with no error carrying the key; tests run an httptest TypeSafe, never the real one.
- `internal/store/` — `state.db`, SQLite through `modernc.org/sqlite` with numbered migrations, holding workers, the inbox and its sending projects, handoffs, GitHub notice state and boards; tests open a fresh database and never mock it.
- `internal/herdr/` — the herdr socket client, with `herdrtest`, the in-process fake server tests must dial, never `HERDR_SOCKET_PATH`, which in a herdr shell is the real socket and would toast a live session.
- `internal/github/` — the dashboard's GitHub reads (the header and the git view) through the gh CLI, with `ghtest`, the stand-in gh tests run, never the real gh or GitHub.
- `internal/testslots/` — the dashboard header's test slots: which of a project's lock files some process holds, read from `/proc/locks` without opening or locking a lock file; tests hold real locks on temp files.
- `internal/snapshot/` — the versioned, strictly decoded snapshot contract the daemon's `snapshot` op serves; post text never goes in a snapshot.
- `internal/dashboard/` — the bubbletea team dashboard and its pure renderer, with search, group views, the board panel, the git view, the tab bar's line and the boss's digest; after `go test ./internal/dashboard/ -update` read every golden in `testdata/`, and the user's preview before live activation is mandatory.
- `internal/devctl/` — the `devctl` cobra tree: test shard selection, the coverage floor and profile check, docs parity and the large-file ceiling.
- `internal/preflight/` — the spawn precondition: in a Go repo, `tdaddy` runs from the daemon's PATH and the Taskfile has `tdaddy:index` and `tdaddy:impact`; tests inject PATH, files and the runner.
- `internal/bundle/` — the client of the installed Agentisan bundle's MCP server, the plugin's only way to the bundle; tests run `bundletest`, its stand-in server, never a real bundle.
- `skills/` and `internal/skillinstall/` — the herdr-workforce skill the plugin ships, and `skill install`, which writes it into a project create-only.
- `internal/config/` — environment-backed config, where no secret has a default, and the build's version and commit.
- `internal/logging/` — zerolog construction and context plumbing.
- `internal/testtmp/` — `Use`, which puts test state on tmpfs from TestMain, and `CheckUsed`, which fails when a TestMain stops calling it.
- `internal/telemetry/` — OpenTelemetry tracing over OTLP/HTTP and the daemon's workflow events as OTLP log records, with `telemetrytest`, which records them in memory: tests assert on it, never on a real collector.
- `internal/trail/` — the debugger's read of the event trail: an ES|QL client over `logs-agentisan.otel-*` and its recipes; tests run an httptest Elasticsearch on a recorded answer, never the real one.
- `internal/debugger/` and `roles/debugger.md` — the debugger agent that ships with the plugin: its read-only launch as data, and its role.
- `roles/review.md` — the Codex review worker's role, vendoring agentisan-skills' review guidelines byte for byte; the boss sends it and no Go reads it.
- `.devcontainer/` — the reproducible dev environment: Go 1.26.12 plus Task and uv.
- `docs/architecture.md` — why the pieces are shaped this way, and the deliberate limits.
- `docs/adr/` — accepted architecture decisions; ADR-001 with its amendments in `docs/adr/0001/` (read them all) is the design source of truth, and a change that contradicts it needs a superseding ADR.

Tests live beside the code they cover, in `package <name>_test`, so they
exercise the exported surface an agent would actually call.

## Test impact (tdaddy)

`tdaddy` maps a change to the tests that actually exercise it, across package
boundaries a hand-picked `go test ./thatpackage/` would miss.

```bash
task tdaddy:index     # rebuild the graph (purges first, deliberately)
task tdaddy:impact    # what your working-tree changes affect
```

**Run it on demand, not on every edit — and do not add a PostToolUse hook.**
Measured in this repo: one impact query takes ~12s, while the entire test
suite (84 tests) runs in ~0.7s (~2.2s with `-race`). Asking which tests to
run costs about 15x more than running all of them, so an edit-loop hook is
pure tax here. The hooks tdaddy can install (`tdaddy hook claude|codex
install`) were tried and deliberately removed.

Selectivity is weak on widely imported files: `config.go` flags 41 of 84
tests (~49%), which does not narrow much. Leaf files narrow better
(`coverage.go` -> 23 of 84, ~27%; `parity.go` -> 25 of 84, ~30%). These
counts will keep moving as the suite grows; re-measure with `tdaddy impact
--files <path> --max-tests 0` rather than trusting the numbers here
indefinitely.

tdaddy earns its keep on repositories whose suites take minutes; its cost is
roughly constant (BadgerDB open dominates), so the ratio is what decides. Use
it here for the occasional "what does this actually touch?" question --
especially the cross-package answer -- and run `task check` for everything else.

**Its answer is advisory, never the gate.** `task check` is the gate,
whatever tdaddy says a change affects. Having tdaddy set up is not optional,
though: ADR-001 D12 and I8 require it for every worker in a Go repo, and
`internal/preflight` checks it (`tdaddy --version` runs from the daemon's
PATH, and the Taskfile has `tdaddy:index` and `tdaddy:impact`).

Three traps, all encoded as comments in `Taskfile.yml`:

1. **Purge before reindexing.** An incremental index on an existing store
   roughly doubles it, and a bloated store has been observed to *shift* risk
   scores — it answers wrong, not slowly. `tdaddy:index` passes `--force`.
2. **Never pipe `tdaddy impact` through `tail`.** The staleness warning is in
   the header and the risk score is in the footer; `| tail -N` drops the one
   line that says whether the number can be trusted.
3. **`--max-tests` defaults to 50 and truncates** with only a trailing note.
   `tdaddy:impact` passes `--max-tests 0`.

`.tdad/` is gitignored (~100MB BadgerDB). If tdaddy hangs on exit it can orphan
`.tdad/data/LOCK`; check `pgrep tdaddy` and remove the lock before retrying.

## Rules

1. **Never commit a secret.** Config comes from the environment. No secret has
   a default: when one is added, `config.Load()` must return an error rather
   than fall back. `.env` is gitignored; `.env.example` holds no secret values
   — the OTLP endpoint is left blank, everything else is a safe local default.
2. **New code needs tests.** The floor is 75% total statements over
   `./internal/...`, enforced by `devctl coverage`. The command also
   requires a profile block for each internal package with instrumentable
   statements. The `cmd/` packages are outside the denominator on purpose:
   they are process wiring with no logic (rule 3 keeps them that way), and
   counting them would let real gaps in the domain hide behind untestable
   `main` bodies. Do not lower it, and do not write assertion-free tests to
   clear it — a test that cannot fail is worse than no test.
3. **Business logic goes in a domain package under `internal/`, never in a
   command.** A rule implemented in a cobra command is a rule no other caller
   has — not a herdr event hook, not a test. Commands parse, delegate and
   render.
4. **Return wrapped errors; map them with `errors.Is`.** Domain code returns
   exported sentinel errors wrapped with `%w`. Callers branch on those
   sentinels with `errors.Is` — never by matching on error strings.
   `wrapcheck` enforces the wrapping.
5. **Never edit files on `main`.** Branch first.
6. **Keep changes scoped.** No drive-by refactors of files unrelated to your task.

## Do not touch

- `go.sum` — regenerate with `go mod tidy`, never hand-edit.
- `.github/workflows/` — CI definitions. Changing a gate is a human decision.
- `.golangci.yml` — the enabled linter set is deliberate. Silence a specific
  finding with a `//nolint:<linter>` comment *and a reason*, never by removing
  a linter.
- `.claude/` and `.mcp.json` — the agentisan bundle, installed out-of-band and
  gitignored. Never `git add .` here.
