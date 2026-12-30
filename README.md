# herdr-agentisan

An Agentisan plugin for [herdr](https://herdr.dev), written in Go, plus the
development tooling that keeps it safe for autonomous coding agents to change.
Two binaries:

| Binary | Purpose |
|--------|---------|
| `herdr-agentisan` | The plugin binary herdr invokes from its manifest |
| `devctl` | Development operations: coverage floor, docs parity, large files |

herdr runs the plugin from `herdr-plugin.toml`; see
[herdr's plugin docs](https://herdr.dev/docs/plugins/) for the model.

## Install or update on Linux amd64

Pause the teams on this server. In a local herdr pane, download the
`herdr-agentisan` file from the [release you chose](https://github.com/abanna/herdr-agentisan/releases)
into an empty directory. Check its GitHub build attestation **before** running it.
Stop if verification fails or the tag in the proof differs from the one you chose.

```sh
gh attestation verify ./herdr-agentisan --repo abanna/herdr-agentisan --signer-workflow abanna/herdr-agentisan/.github/workflows/release.yml
chmod +x ./herdr-agentisan
./herdr-agentisan install
herdr-agentisan daemon health --json
```

Use the same command for updates. The installer keeps a private copy of the
database beside it before switching. On first start the daemon creates the
database. On later starts it applies any migrations. The installer links the
command in `$GOBIN` (default `~/go/bin`) if that directory is on PATH. It
leaves an existing program alone. Follow any link instructions it prints.
Check that the commit in health and `herdr-agentisan version --json` matches
the verified build before resuming teams.

If startup exits before answering and the schema is unchanged, the installer
tries to start the previous running version. It never rolls back messages.
If the schema changed, the plugin stays disabled. Verify a compatible fixed
file and run `./herdr-agentisan install` again. Keep teams paused if health
doesn't answer. A hung daemon does not trigger automatic rollback.

If the install action fails to launch or its log disappears, check daemon
health and retry the verified file with `./herdr-agentisan install`. A busy
install lock means a switch or another installer is still running. Wait for
it to finish and retry. Leave `install.lock` in place. The operating system
releases the lock when the process exits.

### Keep a backup

From a pane on the same server, run `herdr-agentisan db backup` even while
teams are sending messages. It prints the path of a checked, owner-only
SQLite snapshot. To inspect a copy, use `sqlite3 -readonly "/path/to/copy"`.
Keep it private because it contains messages. `herdr-agentisan db list` shows
manual and install backups newest first. Each filename includes the UTC time.
Unreadable entries are marked. Copies stay on disk until you remove them.

## Start a new team

1. With the plugin running, run `herdr-agentisan team check --project P`.
   Replace P with the project name. The five JSON rows show what was checked,
   what breaks without it and what to run next. Exit 0 means the report ran.
   Check every `missing` and `unknown` row. A `fine` row has an empty `impact`.
   The command changes nothing and starts no workers.
2. In `herdr-agentisan.toml`, give `[projects.P]` an absolute `repo` path and a
   unique `short` code. Use `herdr workspace list` and `herdr tab list` to
   verify the team's workspace and boss tab. Before `team up`, opening the
   dashboard or the first boss shift, set the workspace name once by hand
   with `herdr workspace rename <workspace> P`, even if it already shows P.
   Replace `<workspace>` with the verified ID. Leave other teams' names alone.
   Label both the boss tab and the boss agent `<short>-boss`. Verify the
   pane before giving it the name.
3. Typed mail can answer an open form. For a Claude boss set
   `delivery = "board"` under `[projects.P.notices]`. Validate the file with
   `herdr-agentisan config resolve --config-dir DIR --project P`, run herdr's
   `daemon-restart` action and check again. Follow the [board loop](#the-team-board)
   when the running daemon reports board delivery. The delivery row then also
   says how to test the [wake-up hooks](#report-item-and-stage-from-every-turn)
   by hand. The command does not judge them.
4. For Go, check tdaddy and the two Taskfile tasks. The
   [workforce skill](#the-herdr-workforce-skill) check compares the project's
   Claude files with this plugin. If a personal copy may take precedence,
   check `/skills` in Claude. For Codex, check `.agents/skills` in the repo
   and `~/.agents/skills` yourself. The command reports Codex as unchecked.
   Read the project row's `next` even when it says `fine`. Check the tracker
   and exact test command with the installed coding skill. Verify the heavy
   job's own memory limit. A test lock only limits concurrency.
   Include the [turn endings](#report-item-and-stage-from-every-turn) in the
   first assignment so the dashboard can show the item and stage.
   Read
   `herdr-agentisan team status --project P` before filling empty slots with
   `herdr-agentisan team up --project P`.

### The Agentisan plugin in place of the bundle

A repo without `.claude/version.txt` qualifies when `claude plugin list --json`
there shows `agentisan-skills@nerds-run` installed, on and free of load errors.
`config resolve --project`, `worker spawn` and `team up` ask; nothing else does.
`team check` reports such a repo as `unknown` and names `config resolve`, and
`stage read`, run by hand, asks too, starts the plugin's MCP server from the
install directory the listing names, writing nothing into it, and prints the
stage. It prints `stage unknown` when the listing names no one absolute directory.

A Codex worker also needs `agentisan@personal`: its command must be `codex` with
`-c plugins.agentisan@personal.enabled=true`, and may add only `--no-daemon` and
`--sandbox` with its value. A coder, qa or precheck worker takes
`danger-full-access`, review takes `read-only`, and any other type takes either.
The debugger loads only the project's settings, so switch the plugin on there.

## Quick start

```bash
go mod download && task build

task plugin:link                                   # build, then link into the running herdr
herdr plugin action invoke nerdsrun.agentisan.ping # a toast appears
herdr plugin log list --plugin nerdsrun.agentisan  # exit 0, "notification shown"
task plugin:unlink
```

`herdr plugin link` never builds, which is why `task plugin:link` does. The
binary also runs by hand: `task run:cli -- version --json`.

herdr's startup hook runs `daemon start`, and the `daemon-restart` action
`daemon restart`. Each waits for the daemon to answer health, for up to 13 s,
and then says one of three things (ADR-001 A48):

- `daemon running (pid N)`;
- `daemon starting (pid N) but not answering health yet`, exit 0, since it
  may still come up;
- an error, exit non-zero, when the daemon exited before it answered.

`herdr plugin log list --plugin nerdsrun.agentisan` shows which, and the
`daemon.log` the message names says why.

herdr gives a shell in one of its panes no `HERDR_PLUGIN_STATE_DIR`. From
there the commands that ask a running daemon (`send`, `team check`, `team status`,
`team up`, `team digest`, `worker ctx`, `worker retire`, `back`, `dashboard`, `status line`, `daemon health` and
`daemon stop`) find it under herdr's own state directory for the plugin,
from `XDG_STATE_HOME` or `HOME` as herdr works it out (ADR-001 A51).
`daemon start`, `run` and `restart` never guess: run them from herdr, or
pass `--state-dir`.

Requires Go 1.26.12+ and [Task](https://taskfile.dev). Linters and scanners are
pinned in `go.mod` under the `tool` directive — nothing to install globally.

## Report `$ctx` from Claude's statusline

Claude and Codex reports pair `ctx_window` (capacity in tokens) with
`ctx_window_at` (the exact `ctx_at` timestamp). Both expire with `ctx`.
A model-only or size-less push clears both. A missing or mismatched
timestamp leaves the pane on its configured percentages.

Each Claude agent pushes its own context use to its pane as the `ctx` token:
a bare integer from 0 to 100, source `agentisan`, with a 180 s TTL, and when
it reported it as `ctx_at`, so an agent restarted in the pane never shows the
last one's (ADR-001 A61). In the
same report it pushes the model it runs, the statusline's `model.id`, as the
`model` token, with `model_at` (ADR-001 A56), so the dashboard's model column
follows a `/model` switch. After
`task install` puts `herdr-agentisan` on your `PATH`, add one line to the
statusline script (`~/.claude/statusline.sh`), after it has read stdin into
`$input`:

```bash
herdr-agentisan report statusline <<<"$input" >/dev/null 2>&1 &
```

It prints nothing and always exits 0. Outside a herdr pane, or when the
statusline has neither a context percentage nor a model yet, it reports
nothing. Set
`HERDR_AGENTISAN_LOG_LEVEL=debug` and drop the redirect to see why.

## Report `$ctx` from Codex

### Onboarding a Codex worker

A Codex worker needs Codex 0.161 or later, on Linux or macOS. Once per
machine:

1. Install the Agentisan plugin for Codex, which gives a Codex session the
   Agentisan skills and the `agentisan` MCP server. From an agentisan-skills
   checkout:

   ```bash
   CODEX_REMOTE_REF=ghcr.io/nerds-run/agentisan-codex:<version> CODEX_PROJECT_ROOT=<a scratch dir> CODEX_INSTALL_CONFIRM=1 mise run install-codex-remote
   codex plugin add agentisan@personal
   ```

   agentisan-skills' `docs/codex-plugin.md` is the source of truth for both.
   The install moves older Agentisan agent copies out of
   `<CODEX_PROJECT_ROOT>/.codex/agents` (the current directory by default),
   so a scratch directory keeps it out of your repos. A new Codex thread picks
   the plugin up.
2. Install the three `ctx` hooks and trust them, as below.
3. Paste the turn hooks for `$item` and `$stage` ("Report `$item` and
   `$stage` from every turn").
4. Start every Codex worker with `codex --no-daemon`; `worker spawn` and
   `team up` do.
5. `herdr-agentisan codex hooks --check` says whether the `ctx` hooks are all
   installed.

### The `ctx` hooks

Each Codex agent pushes the same `ctx` token through three Codex hooks, with
the number Codex itself shows as "Context N% used", and the hook's `model` as
the `model` token, as the statusline does. Install them once:

```bash
herdr-agentisan codex hooks
```

It adds them to Codex's hooks file, `~/.codex/hooks.json`
(`$CODEX_HOME/hooks.json`), after any hooks already there, and writes nothing
else. Then trust them once: start `codex --no-daemon` and choose "Trust all
and continue", or trust them in `/hooks`. Codex runs a hook only once you
trust it, and asks again when one changes. Codex also trusts each folder by
its exact path, so it asks once in every repo a Codex worker runs in. A
Codex with startup update checks enabled can ask at startup whether to
update. If it shows that prompt, `worker spawn` fails with a hint naming it;
choose "Skip until next version" or update Codex before spawning again.
`herdr-agentisan codex hooks --check` says where each hook is, and exits 1
unless all three are installed. To keep them in `config.toml` instead, paste
them at its end ([sample](docs/config/codex-hooks.example.toml)); the command
then refuses to add a second copy:

```toml
[[hooks.PostToolUse]]
matcher = "*"

[[hooks.PostToolUse.hooks]]
type = "command"
command = "herdr-agentisan report codex"
timeout = 10
async = true

[[hooks.Stop]]

[[hooks.Stop.hooks]]
type = "command"
command = "herdr-agentisan report codex"
timeout = 10
async = true

[[hooks.PostCompact]]

[[hooks.PostCompact.hooks]]
type = "command"
command = "herdr-agentisan report codex"
timeout = 10
async = true
```

Start Codex with `codex --no-daemon`. By default Codex runs its sessions in a
shared background server whose hooks carry the environment of whichever pane
started it, so the report cannot tell which pane it belongs to and reports
nothing. Like `report statusline`, it prints nothing and always exits 0.
`HERDR_AGENTISAN_LOG_LEVEL=debug` logs why nothing was reported. Codex runs
its hooks outside its sandbox, so `ctx` works whatever the sandbox.

Codex's `ctx` needs Linux or macOS. To tell the pane's own Codex from a
shared server, `report codex` checks the process running the hook against
the process table, which it reads only on Linux (`/proc`) and macOS
(`sysctl`) (ADR-001 A26). Anywhere else the hooks run and report nothing,
and only the debug log says why. The turn hooks for `$item` and `$stage` do
report there, but they trust `HERDR_PANE_ID` as given (A42), so start Codex
with `codex --no-daemon`: a hook the shared app-server ran could otherwise
land on another pane. Claude's statusline and turn hooks are not checked this
way.

Codex's context changes only in a turn or a compaction, and those are when
its hooks run, so the token lasts 24 h, set again by every report: an idle
Codex agent keeps its `ctx`. A fresh Codex has had neither, so it shows
`ctx` as `--` until its first tool call or turn end (A27). PostCompact
reports after a compaction, but may still read the count from before it; the
next turn corrects it. Nothing clears `ctx` when Codex exits, cleanly or
not: the last value stays until the TTL runs out or the next Codex in the
pane reports. The daemon ignores it meanwhile: the sidebar, the dashboard
and `team status` read `ctx` only from a pane where herdr detects an agent.
ADR-001 A22 and A27 have the details.

Run `herdr-agentisan worker ctx` from the worker pane. An unknown `ctx` gives
null for both `ctx` and `age_s`. A measured zero is valid. The age counts whole
seconds since the report and is null for a missing, invalid or future timestamp.
The daemon loads `soft`, `hard` and `ceiling` at startup. Restart it to pick up
threshold changes. A sandbox that blocks the sockets can prevent this read.

## Report `$item` and `$stage` from agentisan

Agentisan runs `report stage` on every pipeline step transition once
`herdr-agentisan` is on your `PATH`; there is nothing to wire up:

```bash
herdr-agentisan report stage --item=NERD-5253 --stage=build_test
```

It sets the pane's `item` and `stage` tokens and their report times,
`item_at` and `stage_at`, in whole Unix seconds. The source is `agentisan`.
The tokens expire after 24 h or when the pane closes. A value is at most
80 printable characters. The command refuses longer values. Like
`report statusline`, it prints nothing and exits 0 whether or not it reported.
Only a malformed command line (an unknown flag, an extra argument) fails.

Run by Codex (it carries `CODEX_THREAD_ID`), `report stage` reports only from
the pane's own Codex started as `codex --no-daemon --sandbox danger-full-access`.
Under the shared app-server daemon, with Codex's default sandbox (even for an
approved escalation), or on an OS other than Linux and macOS, it reports
nothing (ADR-001 A25, A26).

Codex workers start in their type's sandbox (ADR-001 A59), unless their
agent command chooses one itself: `-s` or `--sandbox`, `--approve-for-me`,
`--dangerously-bypass-approvals-and-sandbox` (or their aliases
`--not-so-yolo` and `--yolo`), `-c sandbox_mode=…` or
`-c default_permissions=…`. A choice in the command stands. Spawn's flag
outranks a `sandbox_mode` or `default_permissions` in Codex's `config.toml`
or a `-p` profile, so to run a type in another sandbox, put the sandbox in its
group's command.

- **review** runs `--sandbox read-only` (A55). It writes nothing, and the
  boss reads its report from its final message.
- **coder, qa and precheck** run `--sandbox danger-full-access`. The repo's
  tests and `task check` run, as do git (worktrees, signed commits, pushes),
  `gh`, the `herdr` and `herdr-agentisan` CLIs and the team's files under
  `.git/`, and `report stage` reports each pipeline step, as for a Claude
  worker. The cost: no OS sandbox, and no reviewer, since Codex's automatic
  review sees only escalations, which that mode never makes. That is a
  weaker guard than Claude's auto mode (ADR-001 A43).
- **Every other type** keeps your Codex configuration.

What a coder or qa loses in another sandbox: `workspace-write`, Codex's
default for a trusted folder, denies sockets and keeps `.git` read-only. So
`go test ./...`, `task check`, the herdr CLIs, the 1Password SSH agent (so
signing and pushing), `gh` and `git fetch` fail. `git worktree add`, commits
and a handoff file under `.git/agentisan/` fail too. `read-only` also stops
every other write. Under either, `report stage` reports nothing: the worker
shows `ctx`, and an item or a stage only from the
[turn hooks](#report-item-and-stage-from-every-turn), which run outside the
sandbox.

A command a Codex worker runs inside its network sandbox reaches neither
herdr's socket nor the daemon's. Then `send`, `handoff ready` and the
`team`, `worker` and `notices` commands report `daemon_unavailable`. For `worker ctx`,
this or `caller_unverified` means ctx is unknown here. The boss sees it in `team status`.
For other commands, ask the boss to run them for you,
as it marks `handoff ready <id>` (ADR-001 A25). An escalation Codex approved
reaches both, and runs as any other; only if herdr or the daemon is really down
does it get the same hint, where the boss's own run gets `herdr_failed` or the
daemon-restart advice.

## Report `$item` and `$stage` from every turn

Any agent, a boss, QA or research pane included, pushes its own `item` and
`stage` at the edges of its turns, with no command typed by hand.
`report turn` and `report stage` take turns writing to the same pane, in the
order they take their place. They need a writable folder beside herdr’s
socket. They keep one small file per pane there, which grows by one byte with
each report. A report that has not had its turn within five seconds is
discarded. One already sent to herdr can still land, even if the reply comes
too late. A stopped report process blocks its pane until it continues or is
killed. If reading the hook input takes more than one second, the hook gives
up its place and discards the report, but still reads its input to the end. If
a new item is lost, a later stage can appear beside the previous item. State
both together to correct it.

Each inherited pane ID has its own file. A backup that hard-links this file
stops reports for that ID while the link exists.

`report turn` runs as an async `UserPromptSubmit` and `Stop` hook, reads
what the turn's text states, and sets the same tokens as `report stage`:

- **The stage** is the final message's closing `BOSS: <status>` or
  `STATUS: <status>` line, less its prefix: `BOSS: blocked: 1Password agent`
  sets `blocked: 1Password agent`. `BOSS:` is the line a worker ends each
  turn with; `STATUS:` is for a pane with no boss above it.
- **The item** is an `item: <id>` line: the first one in a prompt, as a
  dispatch carries it (behind the header a `send` message is typed with,
  too), or the last one in the final message's closing paragraph, beside
  the status line. A new item stated with no stage clears the old stage.
  Repeating an item alone updates `item_at` and leaves `stage_at` alone.
  A stage alone leaves `item_at` alone.

On a team pane, the dashboard, sidebar, `team status` and notices hide each
value whose report predates the current agent's start. A report in the same
second counts as current. If either time is unknown, the value stays visible
and the usual [stage ageing rules](#an-old-stage-ages) still apply.

Markdown bold and code ticks around a line are fine; a value over 80
characters is cut to 79 and `…`. A turn that states neither changes neither,
so a pipeline step's stage stays. A subagent's turns report nothing. A Claude
turn you interrupt runs no `Stop` hook, so its end reports nothing; its prompt
hook has already sent any item. Agents
write these lines only when told to, so say it in their instructions
(`CLAUDE.md`, `AGENTS.md`), for example: "End every turn with a last line
`BOSS: <what you are doing>`." This repository's own rule, the text to copy
into another repository's instructions, is the "Reporting" section of
[`AGENTS.md`](AGENTS.md).

For Claude, add the hooks to `.claude/settings.json` or
`~/.claude/settings.json`
([sample](docs/config/claude-hooks.example.json)):

```json
{
  "hooks": {
    "UserPromptSubmit": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "herdr-agentisan report turn",
            "timeout": 10,
            "async": true
          }
        ]
      }
    ],
    "SessionStart": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "herdr-agentisan board wait --wake",
            "timeout": 604800,
            "asyncRewake": true
          }
        ]
      }
    ],
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "herdr-agentisan report turn",
            "timeout": 10,
            "async": true
          },
          {
            "type": "command",
            "command": "herdr-agentisan board wait --wake",
            "timeout": 604800,
            "asyncRewake": true
          }
        ]
      }
    ]
  }
}
```

The two `report turn` hooks report. The two `board wait --wake` hooks are for
a Claude boss whose mail goes to [its board](#the-team-board): they wake it
when posts wait. Install them once per machine, in `~/.claude/settings.json`,
or start the boss with `claude --plugin-dir <this checkout>/claude-plugin`.
Update and restart the daemon first, then restart the boss's Claude. In a
worker's pane, for a team whose mail is typed and outside herdr they end
without a word.

`worker spawn` and `team up` pass the two `report turn` hooks to each Claude worker they
start, as `--settings`, so you need them installed only for the panes you
start yourself, such as the boss's; Claude Code runs a handler installed
twice only once. Claude Code applies only one `--settings`, so a group whose
agent command passes its own keeps it, and gets the two hooks from the
[Claude plugin](claude-plugin) in this checkout, as `--plugin-dir`. Without
those files the worker starts with neither hook, and spawn warns of it. If you
also installed the hooks yourself, such a worker runs both copies each turn;
they report the same values.

They also open each Claude worker's tab, the debugger's included, with
`CLAUDE_CODE_DISABLE_AGENT_VIEW=1` and `CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION=0`
in its environment, so a left arrow cannot move the worker's conversation
into the background-sessions list, where a message typed into the pane would
start a new session, and no suggestion greys its composer. A Codex worker gets
neither, and your own boss keeps both. Earlier workers keep them until they rotate.

For Codex, run `herdr-agentisan codex hooks --turn`. It installs the
[Codex turn hooks](docs/config/codex-turn-hooks.example.toml) with the `ctx`
hooks above, in `~/.codex/hooks.json`, each in a group of its own, and
`--check --turn` says where all five are; then trust them once. Or paste
them at the end of `~/.codex/config.toml`: `--turn` then refuses to add a
second copy, and plain `codex hooks` installs only the `ctx` hooks. A
trusted project's `.codex/config.toml` works too, for that repo only, but
neither `--turn` nor spawn's check reads it: with them there, skip `--turn`,
or each report runs twice, which is harmless. A Codex worker spawned without
them in `~/.codex` is warned of. They need `codex --no-daemon`, as `report codex`
does: a hook the shared app-server ran reports nothing. Codex runs hooks
outside its sandbox, so they work under the default one, unlike `report stage`
from a tool command. Both print nothing and always exit 0;
`HERDR_AGENTISAN_LOG_LEVEL=debug` logs why nothing was reported. ADR-001 A42
has the details.

## An old stage ages

A stage stays on its pane for up to a day, so the daemon marks one that no
longer says what the agent is doing: once a turn of the agent's has ended
with no report of it, or herdr no longer detects the agent (ADR-001 A42).
The sidebar then shows it dimmed with its age (`build_test · 3h`), the
dashboard draws it faint with "3h05m ago" in its time column, and
`team status` gives `stage_stale`. A stage reported at the end of each turn
stays current while the pane rests, so a `Stop` hook or a closing
`report stage` keeps it so. It needs no hooks: it works on any agent pane a
team places, from herdr's statuses and the `stage_at` every report writes.
The daemon judges only a turn it saw begin and end, so after a restart a
stage stays current until the agent's next turn. It calls a turn ended at
the second poll that sees the pane at rest, about 3 s on, so a `Stop` hook's
report that lands just after the turn ends is still in time.

## Search on prefix+/ and in the dashboard

prefix+/ opens herdr's own Go To, which lists every workspace and pane: press
`/` there and type, and it matches agents by name and spaces by label; Enter
jumps. Bind it beside herdr's default prefix+g by adding the `goto` line to
the `[keys]` table of `~/.config/herdr/config.toml`:

```toml
[keys]
goto = ["prefix+g", "prefix+/"]
```

Inside the dashboard, `/` narrows the agents as you type. Each word of the
query matches letters in order, gaps allowed, across an agent's name, group,
item and stage, so `cod 5255` finds the coder on NERD-5255. The arrows move
among the matches and their groups' titles, Enter jumps and zooms (on a
title, opens that group's view), and Esc clears the query.

## Back on prefix+b

The `back` action returns to the pane you were on before, un-zooming the one
you leave. Pressed again it keeps walking back, like a browser's: after jumps
to A, B, C and D, Back goes to C, B, then A; any other focus change ends the
walk. The daemon picks the pane from its focus history; when Back cannot go
anywhere (no daemon, nothing older), a toast says why. Plugins cannot ship
key bindings, so bind it in `~/.config/herdr/config.toml`, in place of the
`pkill` workaround, and reload herdr's config:

```toml
[[keys.command]]
key = "prefix+b"
type = "plugin_action"
command = "nerdsrun.agentisan.back"
description = "Agentisan: back to the previous pane"
```

This takes prefix+b from herdr's default `toggle_sidebar`; see
[`docs/config/herdr-keys.example.toml`](docs/config/herdr-keys.example.toml).

## `$team`, the ctx display and the focused team in the sidebar

The daemon aims to push each team's `$team` token every 3 s. A slow poll
can leave the display stale even while the daemon is running.
A count like `4 agents · 0 working · 1 ready` reports one agent waiting for
a handoff. If two agents are blocked, the token adds ` · 2 blocked`.
The daemon pushes every agent pane its context use as well, seven
characters wide (`ctx  9%`, `ctx 56%`; `ctx  --` when the agent reports
none), in one of three tokens by band: `$ctx_ok` up to 55%, `$ctx_warn` above
55% and `$ctx_hot` above 65%. It also pushes the item in `$item_now` and
the stage in `$stage_now` while it is current and in `$stage_old`, with its
age, once it is [old](#an-old-stage-ages). All use source `agentisan` and a 9 s TTL,
so they clear themselves within 9 s of the daemon stopping. See ADR-001 A28.

If you installed an earlier sidebar sample, replace `$item` with `$item_now`
and reload herdr's config. The raw `$item` can still show a previous agent's
work until its 24 h TTL expires.

The agents panel shows the team you are in: the daemon sets herdr's agent
view to its workspace and any blocked agent, labelled with the project and
sorted in the team's order. It clears the view outside every team and on a
clean stop (A28 addendum).

herdr plugins cannot ship config: to show them, put the rows in
[`docs/config/herdr-sidebar.example.toml`](docs/config/herdr-sidebar.example.toml)
in herdr's `config.toml`. They replace rules that matched `$team`'s old ⚠ and
⟳ glyphs.

## Workflow events

With `[telemetry] endpoint = "127.0.0.1:4328"` in `herdr-agentisan.toml`, the
daemon sends every agent status change it sees between two polls to that
OTLP/HTTP collector as a log record, `agentisan.worker.status_changed`, for
Elastic. Without it nothing is exported. Run the `daemon-restart` action after
setting it. `task otelcol:up` runs that collector in Docker, writing to the
`logs-agentisan.otel-default` data stream with an API key you give it. The
schema and the setup are [`docs/telemetry.md`](docs/telemetry.md); see
ADR-001 A21.

## Boss notices

The daemon tells each team's boss what its team poll sees (ADR-001 A44):
- a worker finished a turn: herdr's `completion_seq` for its terminal changed;
- it turned blocked, and when it is no longer blocked;
- an active worker has an unnamed agent and its name is free (`name_missing`).
  Inspect the pane first. A different session would receive the worker's mail.
  If the recorded and running agents differ, the notice omits the rename command.
  A failed list preserves the previous observation. A successful poll that no
  longer finds the condition lets the next occurrence through, as does a restart.
- it turned unknown and still is at the next poll;
- it left the team: its pane closed or moved away, or its agent exited and
  left a shell.

For an active worker outside a handoff, if a timely lookup finds the
name on another terminal or says it is ambiguous while mail waits, the
daemon queues one alert for the boss configured under the worker's
recorded project. A mute or skip does not hide it. After a claim the
first slow check is normally quiet. A quiet requeue for a missing name
or a new handoff uses up that retry, so one later slow check can warn
even if delivery succeeds on the next pass.

If herdr never answers the prompt that types the alert, the daemon
does not repeat that write or send a second alert for the same hold.
The original message stays queued. After a minute, a successful
`team status` for the project it was sent under lists it in
`data.waiting_mail`, even during delivery or after a restart.
Renaming the project can hide earlier mail. Do not resend it.
A board avoids this typed write. See [delivery limits and recovery](docs/messaging.md#limits).

This is an interim improvement of typed delivery. It does not supersede ADR-002 (proposed, #398).

From the GitHub collector (A45), it tells each project's boss when one of
its repo's PRs merged, its CI failed or passed at a head, it has a merge
conflict at a head, it got its first 👍, or it got a review, with the
review's P-badge counts from its body and inline comments, as the Codex
connector marks its findings:

```
herdr-agentisan #50 merged as 1e0fb1b
#50 CI failed at 1e0fb1b (2 of 7 checks)
#1006 review by chatgpt-codex-connector at afa239d: commented, P1 ×2
```

Each is told once, across restarts, from `state.db`. A repo's first
collection only records what is true then, and so does the first that
looks for reviews. The PR author's own reviews are not told. GitHub's lines
never carry a title, branch, body or comment.

It also tells each boss, once, that the daemon started. Turns that end while
the daemon is down are not reported. The boss's own panes and plain shells are
never reported. Each line carries the worker's reported ctx, item and stage:

```
ha-coder-2 finished a turn · ctx 44% · NERD-5322 · verify
```

The daemon only informs; it never acts on a notice. Each team's notices are
coalesced, and its boss gets at most one message every `gap` seconds. For
each pane, the team remembers the last `blocked`, `unblocked`, `unknown` or
`gone` notice it accepted. Within `repeat` seconds it drops only a match
for both that worker and that kind. If a worker unblocks and blocks
again, the boss hears about both changes unless a notice is skipped or
muted. Skipped or muted notices leave that memory unchanged, so skipping
`unblocked` can suppress the next block too. `[notices]` in
`herdr-agentisan.toml`, or `[projects.<p>.notices]`, sets these and `skip`,
the kinds not told; see the sample. The daemon reads them when it starts.
A `[notices.attention]` table left from an older sample does nothing: it is
accepted with a warning, and can be removed. An out-of-range value in it is
ignored too, with the same warning.

Each message reaches the boss through the inbox (`docs/messaging.md`):

```
[agentisan] notices:
ha-coder-2 finished a turn · ctx 44% · NERD-5322 · verify
ha-coder-3 is blocked · ctx 61%
```

A boss that is away gets one: while it is still queued, each message is
added to it, and past 8 KiB the oldest lines go, counted in the first line,
`[agentisan] notices (3 earlier dropped):`. Each message is also one line in
`daemon.log`, which you can follow:

```bash
tail -F "$STATE_DIR/daemon.log" | grep --line-buffered '"message":"notice"'
```

`$STATE_DIR` is the plugin's state directory, which herdr passes the daemon
as `HERDR_PLUGIN_STATE_DIR`.

The boss can mute a worker it does not need to hear from:

```bash
herdr-agentisan notices mute ha-coder-2 --for 30m   # an hour by default, at most 24h
herdr-agentisan notices list
herdr-agentisan notices unmute ha-coder-2
```

A mute drops every notice about the worker, named as its notices name it,
except its context ceiling. The daemon holds mutes in memory, so a restart
ends them. Each command prints one JSON object and exits 1 when refused,
such as `unknown_worker` for a name no team's worker has.

### Rotation notices

The boss is also told when a pane's context crosses one of its rotation
thresholds (ADR-001 D7, A33). A level counts as crossed at its threshold or
above:

```
ha-coder-1 is at 66% context (hard: 65%) · NERD-5261 · verify: rotate it now
```

- **What is covered:** every agent pane in a team, the boss's included. The
  boss is told about its own: `you are at 80% context (ceiling: 75%): hand
  off now; the user has been alerted`.
- **Once per level:** each level is told once. It is told again only after the
  context has fallen to its threshold less 5, or below.
- **Unknown context:** a `ctx` that is absent or expired is unknown, and tells
  nothing.
- **The ceiling:** at the ceiling the daemon also shows the user a toast,
  once, and the boss's line says whether it was shown.

The thresholds are `rotation.thresholds`, by default `[55, 65, 75]`, for the
project and the boss. A role can set its own with
`groups.<type>.rotation.thresholds`. The daemon reads both when it starts,
from the shared file, the project's table and the repo file. `skip` can name
`ctx_soft` and `ctx_hard`, but never `ctx_ceiling`.

Set `rotation.token_ceiling` to a positive whole number of tokens. It is optional.
Use `groups.<type>.rotation.token_ceiling` to override it for one group.
Set either token limit in the shared file or its project tables. A committed repo file may set only the percentage triples for rotation.
Restart the daemon after changes. Without a current window, percentages stand.
With a window, the lower of the configured and converted ceilings wins.
Codex subtracts 12,000 from both values. Round down with a minimum of 1%.
Soft and hard at or above that ceiling are skipped. `worker ctx` shows ties.
Small limits can alert late on either provider. Below 5% the same ceiling
cannot re-arm. Alerts depend on samples and do not enforce a token budget.

## The team board

**Your plain shell beside a named boss is now refused.** Use the dashboard
to read as yourself. Only the pane with the boss's name can read or wait
as the boss, get a wake-up, send as the boss or check its sent messages.
A refusal tells you which pane holds the name. This also applies to the
team feed and to a second session herdr has yet to detect.

Each team's board in `state.db` holds workers' posts and daemon notices.
Workers only post. The daemon checks the connecting process to decide
who reads. A single unbound pane in the boss's place keeps its rights
even without the name. With several such panes and no holder among them,
all can read and wait, but none can send as the boss or check its messages.
This includes a name held elsewhere or by a bound worker. If the holder
might be a worker, nobody reads as the boss until the poll resolves it.

The daemon polls every 3 seconds. Until it sees a new pane, the old pane
can still read and the new one can be refused, even after a rename. Once
it sees both panes, the next read checks the name directly. A refused hook
ends silently. If you rename an idle session by hand, its next hook starts
after its next turn. The old session's plain wait is refused once the daemon
sees that the name has moved. Until the poll has seen both panes, or if the
name lookup fails, that wait can still answer with a count and leave the new
hook silent for that post.

If the name lookup fails, the board checks a fresh agent list. If both
fail, a new read, a new wait or a page check during `--skip` can fail when
the poll saw another unbound agent. Otherwise the caller can still read.
This keeps the board open for a boss with a shell beside it, but can also
let a second session read if the poll missed the boss's agent.

A worker's pane or one labelled as a dashboard never counts as the boss's,
even under the boss's name (#264). The foreground dashboard reads as the
user if the poll lists a boss pane in that tab. Refusals can be `not_allowed`,
`herdr_failed` or `not_ready`. Workers run as your user, so this policy
provides no security boundary (ADR-001 A60).

```bash
herdr-agentisan board read            # your unread posts, oldest first; marks them read once printed
herdr-agentisan board peek            # the posts after your read mark, oldest first, marking nothing
herdr-agentisan board peek --after 0  # first page of retained posts, oldest first, marking nothing
herdr-agentisan board wait            # run in the background: ends at the next post (exit 3 at its timeout, 30 min)
herdr-agentisan board wait --skip ci_passed,approved  # boss only, still wakes on every turn and soft context notice
```

A boss that runs Claude need not remember the wait once the
[wake hooks](#report-item-and-stage-from-every-turn) are installed. They run
`board wait --wake` when a session starts and after each turn. When posts
wait, the hook writes one line to stderr with the unread count and the
command `herdr-agentisan board read`, then exits 2. Claude Code can wake
an idle boss with that feedback. The terminal may show only `Stop hook
feedback`. If a turn is already in progress, Claude Code passes the reminder
to that turn, which can end without the boss reading the posts. The hook
types nothing and leaves open question forms and half-typed text alone.

These wake-up rules apply only to sessions that can read as the boss.
Two Claude sessions in one pane can both qualify. In separate panes with
a known name holder, only the named session qualifies.

- **One hook per running Claude** waits while the boss is idle, even through
  daemon restarts. The hook uses `CLAUDE_PID` and the process start time to
  identify Claude. If either is unavailable, it uses the session ID. The
  boss's own `board wait` goes first. The hook takes over when it ends.
- **Normally twice at most.** If the boss leaves a post unread, the hook
  reminds it once at the next turn's end, then waits for a newer post.
  After `/clear`, compaction or resume, the new hook reports all unread
  posts again and can give one more reminder. Overlapping hooks can each
  report the same post, especially when the daemon comes back.
- **What the count means.** It counts posts unread when the hook checked.
  A wake leaves those posts unread. Two Claude processes in the boss's tab,
  `claude -p` included, can each get a wake for the same post.
- **When nothing wakes an idle boss.** Without a hook or a running
  `board wait`, no post wakes an idle boss. The hook can be missing when the
  hook's process is killed, when the turn it woke was interrupted (Esc) or
  failed with an API error such as a usage limit, when the team was switched to
  the board while the boss was idle, and when an update changes the daemon's
  protocol. A rare fault of the hook's note can do it too. Send the boss any
  message then: a hook is back when that turn ends, once the daemon is there.
  It does not repeat a post it was told of twice, so when in doubt ask the
  boss to run `herdr-agentisan board read`.
- **Its limits.** Claude Code stops waking after 8 wakes in a row in which the
  boss used no tool. It also ends a hook at its `timeout`, here 7 days
  without a turn. Keep that line: without it the limit is 10 minutes.
- **Its notes.** Each Claude process leaves one file under 100 bytes in
  `wake/` in the daemon's directory. Hooks that use the session ID leave
  one file per session instead. The files stay on disk. If the hook cannot
  write or read its file, it still waits but can repeat the reminder after
  every turn until the boss reads. A failed write puts the reason at the
  end of the line. A failed read gives no reason. While the daemon is away
  too, each turn adds a waiting hook.
- **Without the hooks**, run `board wait` in the background yourself to
  wake the boss when a post arrives.

Use `board peek [--after N] [--limit L]` to page through posts without
moving either read mark or replacing a running wait. Without `--after` it
starts at your read mark; `--after` takes any nonnegative seq, below your
mark too, and zero starts at the oldest post kept. Pass the last returned
post's `seq` to get the next page. The default is 50 posts and the maximum
is 200 a page; paging reaches back to the oldest post kept (30 days, at
most 2,000 a team). Each answer carries your `mark` and the `newest` seq.
An empty page means you have caught up. The same reader rules apply.
To look back, use `board peek --after <seq>`.
Since ADR-001 A81 `board read` prints before it
moves your mark, so after a failure the next one can show a post again: skip a
`seq` you have seen. An older command can mark posts it never printed.

The boss and the user each have a read mark, so the boss reading never
moves the user's. Posts are kept 30 days, at most 2,000 a team. Delivery depends on
the team’s notices settings and the boss agent (ADR-001 A74). Press `b` in the dashboard for
the user's board panel. `t` and `d` toggle its team and daemon filters; arrows
move between posts. Enter expands a post; within it arrows scroll by line,
PageUp/PageDown by page, and Home/End reach its beginning/end. Escape closes
help, then the expansion, then the panel. Closing returns to the overview or group view you opened it from.
The `board N` badge in the header and tab bar counts the user's unread posts.
The panel reads at most 200 newest posts every 3 seconds while open, and
marks through the newest post it draws under its filter: nothing while no post
row fits or the help is open. With team-only on, that passes older hidden daemon
posts too; newer hidden daemon posts stay unread.

## The debugger

A read-only Claude agent that answers "what happened to worker X in the last
hour" from the workflow events (ADR-001 item 12, A32). Its role ships here,
in `roles/debugger.md`. `herdr-agentisan events worker <id>` and `events
query '<ES|QL>'` read the events in Elasticsearch. They take its URL and read
key from the env file `[debugger] env_file` names, at each query, so the key
never enters an agent's environment. `herdr-agentisan debugger args` prints
the claude command that starts it read-only, its reads fenced to the repo
and the daemon's directory; `worker spawn --group debugger` starts it as one
of the team's workers, in a group of its own. See
[`docs/debugger.md`](docs/debugger.md).

## The Codex reviewer

A `review` worker reviews one pull request at a time, read-only, by
agentisan-skills' review guidelines, which `roles/review.md` vendors byte
for byte (ADR-001 A55). The review type starts `codex --no-daemon --sandbox
read-only` unless its group names a codex command; for now a review
worker runs codex only (ADR-001 A62). For each review, prepare a
worktree at the PR's head, then send the role whole and the inputs alone,
from the plugin's checkout. `report turn` reads the inputs' `item:` line
on any line: on the first, it reads behind the `[msg <id> from <sender>]`
header the daemon types there:

```bash
herdr-agentisan send ha-review-1 - < roles/review.md
herdr-agentisan send ha-review-1 - <<'BODY'
Review inputs:
item: PR-104
pr: 104
head: <the head commit's full SHA>
base: origin/main
worktree: <the worktree's path>
BODY
```

Send nothing else with a review: no scope, focus, evidence or severity hint,
which the guidelines forbid in a reviewer's brief. The reviewer answers in
its final message, which ends `BOSS: review #104 at <sha7>: no findings`,
`BOSS: review #104 at <sha7>: <k> findings (P0 <a>, P1 <b>)` or
`BOSS: blocked: review #104: <reason>`. It never edits a file or touches
GitHub.

## Teams: one workspace, one tab per worker

Each configured project has one herdr workspace labelled with the project's
name. The boss's tab is `<short>-boss`, and each worker gets a tab like
`ha-coder-2` using `<short>-<type>-<n>`. Give each project a `short` code in
`herdr-agentisan.toml`. The workspace's `$team` counts workers. The daemon
reads the teams at startup, so run the `daemon-restart` action after adding
one. See ADR-001 A19.

An automatic name can follow the dashboard's folder when the original
boss pane closes. If the team disappears, check `herdr workspace list`
and `herdr tab list` for the team's `<short>-boss` tab. If no workspace
has the project name, restore it on the verified workspace with
`herdr workspace rename <workspace> P`, replacing P with the project name.
Wait one poll (normally three seconds) and retry `board read`. If several
workspaces show P, only the first in sidebar order counts. Check which
belongs to the team before changing anything.

The old `◆ <group>` workspaces are ordinary workspaces outside every team
(NERD-5670). They get no `$team` token, team snapshot, or focused team
view. Agentisan leaves them in place without a warning.

## The workforce commands

The boss reads its team, fills it, spawns workers and retires them with
commands the daemon runs (ADR-001 D11, A23); the `herdr-workforce` skill
drives them.

| Command | What it does |
| --- | --- |
| `team check --project P` | [Check setup](#start-a-new-team) for an explicit project. An unknown name gets setup instructions. No first-start gate. |
| `worker ctx` | Your confirmed worker pane's measured context percentage, age in seconds and the soft, hard and ceiling percentages used for rotation notices |
| `team status [--project p]` | Every group's counts and open slots, and each worker's status, ctx, item, stage (and whether it is old), idle time and the provider its row records. `waiting_mail` lists workers with mail over a minute old still queued or being tried under this project name, including during handoffs. If the agent on an active worker's current pane is unnamed or uses a name other than the worker's ID, `warnings` explains why [mail waits](docs/messaging.md) unless a handoff is pending (#356). It also reports an unnamed boss or a held board boss with no detected agent (#216). If only a worker's pane in the boss tab bears the boss's name, you get a warning even for posted mail (#264). In the worker's own tab only the general rename advice applies to waiting mail. [Free the name first](docs/messaging.md#which-pane-is-the-boss) |
| `team up [--project p]` | Fills each group up to its `workers` count, empty slots only, so a full team gets none; opens the team's dashboard above the boss when none is open |
| `team digest [--project p] [--json]` | The team's open PRs with each one's head commit and draft mark, each seat's agent, ctx, status, idle time, item and stage, and the test slots as one block of text, at most 120 characters a line, from the daemon's cached snapshot: it calls neither herdr nor GitHub and reads no board. Without `--project`, the team of the pane's `HERDR_WORKSPACE_ID`; `--json` prints the snapshot |
| `team digest --board` | Uses herdr to place the caller, then previews the reader's mark, newest seq, unread count and up to ten unread posts (oldest first) with the count left, followed by that team's cached digest. No mark moves. Use `board read` to consume posts. Workers are refused. Incompatible with `--project`, `--read-in` and `--json` |
| `team digest --project P --read-in ID` | Adds the team's rules and the handoff for shift ID, with each seat's pane and model when the full digest fits. Text only, up to 25,000 UTF-8 bytes including the size line |
| `worker spawn --group g [--count n] [--model m] [--provider claude\|codex]` | Adds workers, refused whole past the group's `slots` or when the repo fails the tdaddy preflight |
| `worker retire <id> [--after-handoff]` | Closes a worker's pane, by logical id or pane id; with the flag, once its handoff is written. Refused (`handoff_pending`) while the worker is being replaced, and (`pane_changed`) while a herdr live handoff the team poll has not re-keyed yet leaves the worker running on a renewed terminal: retry after the poll's next pass, and with the flag the worker must run `handoff ready` again first; `herdr_failed` when herdr cannot be reached to tell. Retiring the replacement's pane abandons that rotation and answers `handoff_failed` with the worker's id (ADR-001 A33) |
| `handoff ready [<id>] [--clear]` | Marks a worker ready to be replaced, once it has written its handoff: the daemon sets the `handoff` token on its agent pane, by logical id, tab label or pane id, or this pane with none; `--clear` takes it off (ADR-001 A33) |
| `handoff ack [<pane>]` | Completes a rotation from its replacement, by pane id or this pane with none: once the replacement reports the old pane's item and stage, the worker's herdr name and inbox move to it. Refused with `stage_mismatch`, naming both pairs, until they match, and with `no_handoff` on a pane that is no replacement (ADR-001 A33) |

Each prints one JSON object (`team digest`, its block, when it answers) and
exits 1 when refused. Without `--project` status, up and spawn use the
caller's team or the only configured team.
When there is no unambiguous team, pass `--project`. A worker's logical id,
`<short>-<type>-<n>`, is also its tab label. Idle times start when
the daemon does, and a team added to the configuration since gets them
after a `daemon-restart`. A worker whose row no pane is bound to, such as one
lost after a herdr live handoff, is listed under `unbound` (ADR-001 A35).
A recorded worker takes a slot of its own group wherever its tab is. A pane
no row binds is listed by its tab's label only when `worker retire` takes it
by that label, else by its pane id. `worker retire` takes a worker's id first,
live or ended; it refuses a tab label that is no worker's id
(`unknown_worker`) when that tab holds a recorded worker (ADR-001 A83).
A project renamed in the config while its workers run no longer counts them, so
`team up` can open more: retire them before the rename.
`team status` includes `generation` even at zero for recorded members and
every `unbound` row. Boss panes and unrecorded members omit it.
Just after the daemon starts, the command waits for its first poll.
After a herdr restart, a lost worker's tab can come back with only a shell.
`worker retire <id>` by its logical id ends the row and closes no tab: its
message says so and names the tab by its label, in the row's workspace, for
you to close by hand once you see it holds nothing. Retiring by a pane id
still closes that pane. Then spawn or `team up` refills the group.
`worker spawn` and `team up` give a new worker the lowest available number
never bound in this `state.db`, still skipping the team's tab labels, agent
names anywhere on the server and every other project's ids, so no recorded id
is given out twice. A spawn that fails before it records its worker can show
the same id again, with only one agent started. An ended id alone takes no slot.

For a shift read-in, set `rules` and `progress` to absolute paths under
`[projects.P.read_in]` in the plugin's `herdr-agentisan.toml`. Only this
project table can supply them. The read-in uses `HERDR_PLUGIN_CONFIG_DIR`
when nonempty. In a pane it otherwise looks for herdr 0.9.5's
`herdr/plugins/config/nerdsrun.agentisan` under `XDG_CONFIG_HOME`, or under
`$HOME/.config` when that variable is unset. Empty or relative roots yield
a relative directory and are refused. With neither root, both inputs are
unconfigured. Use regular files with a single link. Parent directories
may be symlinks, but the two files themselves may not.
Write UTF-8 with LF and start both files with `project: P` on its own line.
In the rules file, put the rules and pointers to detailed rulings below it.
In the progress file, put `attempt: ID` on line two, then the current handoff.
The first line containing only `<!-- end read-in -->` ends the handoff.
Older history after that line stays out. The marker may appear inline in
the rules file, but a standalone marker there invalidates the read-in.
After the required headers, neither the rules nor the current handoff may
contain a line starting with `project:` or `attempt:` followed by a space.
Missing settings are marked inline. A missing configured file is named
on the first line, counted with the state. The byte limit places no time
limit on a stalled filesystem. When the full block exceeds
25,000 bytes, counts replace the PR and seat details, including panes and
models. Even on an empty team the complete sections must leave room for
the largest such summary, so a change of seats or PRs cannot break a
checked handoff. Invalid inputs or insufficient room return a JSON error
without a partial block. The digest's 120-character cut leaves the added
lines intact. A seat's model may come from its launch
when a current report is unavailable. See [Boss shift](roles/boss-shift.md).

Each command resolves the project's profile with its repo's committed
`.herdr-agentisan.toml`. So that file sets only `color`, `github`, a
group's `workers` and `slots`, models (each provider's too) and the rotation
thresholds, the project's and a group's (ADR-001 A46, A33, A62). Agent commands, `[spawn]`,
`verify`, `[integrations]` and every other key belong in
`herdr-agentisan.toml` or `--set`. A repo file that sets one
is refused, and names the key. A model, from any layer, is a letter or
digit, then letters, digits and `. _ - : / @ [ ]`, such as `opus[1m]`.

### Claude or Codex per type

Every worker runs claude or codex, its provider (ADR-001 A62). A type runs
its default provider: its group's `agent.provider`, else its group's own
command's, else codex for `review`, else `[agent]`'s command's. Each
provider has a command and a model of its own, for every type that runs it
(`[agent.claude]`, `[agent.codex]`; the exceptions are `review`, whose
built-in command outranks `[agent.codex]`, and the debugger, which ignores
`[agent.claude]`'s command) and per type (`[groups.<g>.agent.codex]`), so a
group can move to Codex with one line:

```toml
[agent.codex]
command = ["codex", "--no-daemon"]
model = "gpt-6.2-sol"

[groups.research]
workers = 1
slots = 2
agent = { provider = "codex" }
```

A provider's command names it bare, then flags only: herdr starts the
agent by kind from the shell's PATH with arguments alone, so a worker gets
no path, no other program and no environment of its own, such as
`CODEX_HOME`; Codex's `-c key=value` is the only per-worker Codex setting.
`review`'s built-in read-only codex outranks `[agent.codex]`, and a type
with a command of its own never takes a top-level model. A model belongs to
its provider: `config resolve --project` refuses a Claude model in a Codex
table and the other way round, by the names it knows (`claude-…`, the
Claude Code aliases, `gpt-…`, `codex-…`, the o-series), and spawn refuses
any launch whose model the other provider runs. For now `review` runs
codex only and the debugger claude only: each is a gap, which routing v2
with a read-only Claude review launch (NERD-5529), and Codex's read fence
(NERD-5530), close.

A spawn may choose the other provider (ADR-001 A66): `worker spawn
--provider codex` runs codex in a group whose default is claude, and the
task packet's `provider_preference` chooses when no `--provider` does.
`--provider` and a packet that disagree are refused (`provider_mismatch`),
routing on or off, as is a preference that is neither claude nor codex
(`bad_request`). A type that cannot run the provider asked for yet answers
`provider_refused`, naming what lifts the gap. `--model` checks the provider
and never chooses it: a model or binding of the other provider is
`provider_mismatch`, which says to pass `--provider` too. `--count n`
spawns n of one provider. A group's slots count its workers of both
providers, and `team up` fills a group with its default provider, counting
the others already there. Each worker's row records the provider it was
launched as, which `team status` shows beside the agent herdr detects.

### Model routing

The user's routing rules, built in byte for byte
(`internal/routing/rules/jev-routing-v1.json`), choose the model and
reasoning effort each worker starts with, by its type's role (ADR-001 A50).
`[routing]` in the shared `herdr-agentisan.toml` holds what they leave to
the deployment: `enabled` (off by default, and while it is on no
model key, `agent.model`, `agent.<provider>.model` or a group's, nor a codex
`--profile`, `--oss`, `--local-provider` or `-c model_provider` may be set),
each binding's real `model_id`, efforts its client takes and `enabled`, and
`[routing.overrides]`, the user's standing choice for a role and the only
way to a premium binding (ADR-001 A63). An override is a binding's name,
which binds only workers of that binding's provider, so `coder =
"claude_strong"` leaves a Codex coder on its own default, or a list of them,
one per provider, such as `coder = ["claude_strong", "codex_strong"]`.
`config resolve` finds the shared file by itself unless `--config-dir` or
`HERDR_PLUGIN_CONFIG_DIR` names a folder, and says which file it read. With
no file in a folder you name, it shows the defaults and `found: false`, or
with `--project` knows no such project. With none in the folder it found by
itself, it fails and names the path. It shows each key with its layer, then
`routing policy:`, the version a decision records; with `--project` it also
refuses an override
a worker type's spawns under either provider it may run would be refused
for at the role's effort, such as a binding switched off in `[routing.bindings]`, and
a model in another provider's table. Routing routes within the provider the
worker runs, never across. The rules list Astra 6.3 as premium. The owner's
shared `[routing.overrides]` choice for `alex_debugger` is its only route.
The debugger currently launches under Claude only.

`[routing.jev]` is for Jev's complexity answer about a coder's assignment
(ADR-001 A57): `enabled` (off by default, and Jev is asked only while
routing is enabled too), `env_file`, the env file holding `TYPESAFE_API_KEY`
(an absolute path or one under `~/`, required while Jev is enabled; a file
1Password mounts works), and `confidence_pct` and `sufficiency_pct`, whole
percents in place of the rules' 75 and 80. Like the rest of `[routing]` it
belongs to the shared file and `--set`. `config resolve --check-secrets`
reads the key from the file, and prints only whether it is there. While
both are enabled, `worker spawn` asks Jev once about a coder's task packet,
if the first plan passes, the packet has an assignment and Jev can change the
route. A model override skips Jev. `team up` uses defaults. A Codex coder
defaults to Sol 6.2 at medium.
A demanding answer that meets the thresholds raises it to high. With no
qualifying answer, including when Jev is off, unreachable, or missing its
key, the coder keeps its default. Claude coders default to Sonnet 5.6 at high
and can move to Opus 5.6 at high. For spawns that opened workers, the
routed event's `fallback_reason` and `jev_error` record any fallback.

Research defaults to Sonnet 5.6 at high or Sol 6.2 at medium. Librarians
default to Haiku 5.5 or Luna 6 at low. For small jobs, bosses can choose an
allowed model per spawn, such as `--model claude_small` for a Claude coder
or `--provider codex --model codex_terra` for a Codex coder. Those bindings
use low effort by default. Order matters in the binding's `efforts` list
because the first listed effort is the default for roles whose rules
specify none, including coder, researcher, and librarian.

`worker spawn` asks routing once per spawn, and `team up` once per group it
fills, before it opens anything: while routing is on, a group it refuses
stops the whole `team up`. While it is on, the decision is
the launch: `--model` must then name a binding the role allows, by its name
or model id, of the provider the spawn runs, and `--effort` one it takes.
While it is off, spawn launches as before and only records what routing
would have chosen. `--task-file
<path|->` hands routing the boss's task packet, the rules' `task_packet` as
JSON, at most 64 KiB. Each worker's row keeps the decision it was launched
with, and each is an `agentisan.worker.routed` event.

## The herdr-workforce skill

The boss's skill for the commands above ships in this repo
(`skills/herdr-workforce`: `SKILL.md` and two references) and in the binary:

```bash
herdr-agentisan skill install --project-dir <project>
```

It writes `<project>/.claude/skills/herdr-workforce` and prints that path. It
never replaces a folder: when one is there, whoever wrote it, it refuses and
names it, and the folder's owner must remove it. In a project where the
Agentisan bundle installed its copy, remove that copy or let the bundle's
update retire it, then run the install. If `team check` reports a different
copy, it cannot tell which version is newer. To use the plugin's copy, move
the whole project skill folder to a backup outside `.claude/skills`, run the
install command above and reapply any local edits you want to keep.

## Messaging

`herdr-agentisan send <to> <body|->` queues a message in the daemon, which
types it into the recipient's agent once, holds it through a worker's
handoff, and tells the sender when a prompt may not have arrived (ADR-001
A30). `boss` is your own team's boss. See [`docs/messaging.md`](docs/messaging.md).

## The dashboard

`herdr-agentisan dashboard` draws a team from the daemon (ADR-001 D5,
A18, A24): the team whose workspace the dashboard's own pane is in, so a
dashboard opened in any team's workspace shows that team, with nothing
configured per team. Once a second it asks the daemon socket for that team's
snapshot, which the daemon answers from the team model its 3 s poll already
builds, so drawing never calls herdr; every 10 seconds the dashboard asks
herdr which pane runs it, two calls once it has found its pane. Outside every
team it draws no board and the footer says so; `--project <name>` shows that
project's team instead. Enter or a click jumps to an agent, or to a shell by
its pane. The arrows walk each group's title and then its agents: ↑ from a
group's first agent rests on its title, where Enter opens the group's view.
With no daemon, the footer says `daemon not running` and the dashboard keeps
asking.

herdr runs it as the plugin's `dashboard` pane, a split beside the focused
pane. Plugins cannot ship key bindings, so replace the `dashboard-tab.sh`
binding on prefix+d in herdr's config (`~/.config/herdr/config.toml`) with
this, then reload herdr's config:

```toml
[[keys.command]]
key = "prefix+d"
type = "shell"
command = "herdr plugin pane open --plugin nerdsrun.agentisan --entrypoint dashboard --focus"
description = "Agentisan: open the team dashboard"
```

prefix+d is not one of herdr's default keys. Each press opens a new split,
where `dashboard-tab.sh` jumped to the one it had made, so close a dashboard
with `q`. Add `--direction down` to split below the focused pane instead.
`team up` opens one for you, above the boss, labelled `<short>-dashboard`,
when the team's workspace has none, and leaves one prefix+d opened there as
it is. Either is no member of the team: `team status` does not list it as the
boss's (ADR-001 A19's addendum).
See [`docs/config/herdr-keys.example.toml`](docs/config/herdr-keys.example.toml).

The wheel navigates like the up and down arrows. In the dashboard, press
`m` or click `[ btop ]` to open btop. To open it from any herdr pane, add
this binding to herdr's config:

```toml
[[keys.command]]
key = "prefix+m"
type = "popup"
command = "btop"
width = "92%"
height = "92%"
description = "Open btop"
```

`herdr-agentisan dashboard --fixture docs/dashboard/sample-snapshot.json`
draws a snapshot file instead, outside herdr too. A fixture's time is fixed,
so its footer shows its age (for example, `data 43d09h old`). Preview the board, then press `b`:

```bash
herdr-agentisan dashboard --fixture docs/dashboard/sample-snapshot.json --board-fixture docs/dashboard/sample-board.json
```

The board fixture keeps its read mark in memory; the preview badge clears
without changing either file. Without `--board-fixture`, `b` says there is no
board with this fixture. The user must check this preview before live board
activation. This change performs no install or live activation. A newer
snapshot adds `board_unread`: reopen older dashboards after installing the
new daemon and dashboard together.

The dashboard keeps v12's cues (ADR-001 A38). A stage that says READY is
bold green, RED or blocked bold red, and waiting or queued yellow, matched
by whole word in any case. Once the drawn snapshot is more than 15 whole
seconds old, the footer shows its age in seconds below a minute and in the
stage-age format from a minute onward (ADR-001 A75). A plain shell is drawn as `▸ shell`. An [old stage](#an-old-stage-ages)
takes none of those colours: it is dim, faint and italic, and its time
column says how long ago it was reported ("3h05m ago"), so it reads as old
on a terminal that draws neither.

### Group descriptions

A group's box can carry a one-line purpose under its title, as v12's
`dashboard-desc.json` gave it (ADR-001 A36). Set it in `herdr-agentisan.toml`
under the worker type shown in the dashboard. A group whose resolved
settings contain only a description starts no workers.

```toml
[groups.coder]                      # every project's coder group
workers = 3
slots = 5
description = "writes fixes and new code"

[projects.agentisan.groups.coder]  # override for the agentisan team
description = "write fixes + new code · run their own review loop"
```

A description is one line of at most 80 printable characters, and a repo's
`.herdr-agentisan.toml` cannot set one. The daemon reads descriptions again
whenever the file changes, so an edit needs no `daemon-restart`; a file that
does not resolve keeps the last ones, and `daemon.log` says why.

### The model column

Each row shows the model its agent reports it runs (ADR-001 A56): Claude's
statusline `model.id`, or the model a Codex hook names. A `/model` switch
therefore shows at the agent's next report. For Claude that is within a
minute when the statusline sets `refreshInterval: 60`, else at its next
message. For Codex it is after the next tool use, turn end or compaction.

Until an agent has reported, or when its report is older than the agent's
process, as a model left by an earlier agent in the pane is, the row shows
the model the agent was started with. That is Claude's `--model`, or Codex's
`-m` or `--model`, read from the pane's processes through herdr (A39).

The daemon asks herdr again only when a pane's agent restarted or changed,
and once a minute for a pane where it finds no agent process. An agent
started without the flag that has not reported yet shows none. For Codex
that is one started without `-m` or `--model`: by hand, by the boss, or by a
spawn with routing off and no model set for it. It shows no model until its
first hook, since a model set with `-c model=`, a profile or `config.toml` is
not read (A39).

A row with no model shows the agent herdr detects in its pane instead, dim:
`codex` for a Codex still starting, `claude` for a Claude (ADR-001 A68). So
every row says which provider runs in it.

### A group's view

Press 1-9, click a group's title, or press Enter with the cursor on it, to
open that group's view (ADR-001
A37): a box per agent, two to a row from 110 columns, with its agent and
model (`codex · sol6.1`, A68) and ctx, item, the whole stage (two lines, then `…`), how long it has been in
that stage and at rest, and the pane and tab it runs in. Everything in it is
what the agents report and the daemon times; nothing is read from a screen,
so a worker's stage line is what says what it is doing. Enter or a click
jumps to the agent, as on the overview; Esc, ← or `◀ back` returns, and `/`
returns and starts a search.

### PRs and issues in the header

For every project with a `github` repo in `herdr-agentisan.toml`, the daemon
asks GitHub for its open PRs and open-issue count every 60 s, through the gh
CLI and its own login (`gh auth status`), and the header shows them (ADR-001
A29). Each PR gets herdr-status.sh's one mark: `✗` a check failed, `⏳`
checks pending, `✓` every check passed with a 👍 and a clean merge, `…`
waiting for the 👍 or a clean merge, `💬` Codex's findings, `?` a state it
cannot read. With no Codex reviewer on a repo, the 👍 is yours.
release-please's PRs are skipped. gh must be on the PATH herdr starts the
daemon with; without it, `daemon.log` says so and the header shows no PRs.
The daemon reads the repos when it starts, so run the `daemon-restart`
action after changing them. A `github` value is at most 245 bytes and a
project's name at most 256, the most a GitHub notice to the boss can carry;
`config resolve` refuses a longer one and says the limit. Every real GitHub
repo fits.

### The git view

Press `g` to see open PRs and the 100 most recently updated open issues.
Rows show matching agents. Wide screens also show issue labels.
Each PR shows its title, CI mark, merge state or `draft`, and the first
local issue it closes. A draft keeps its CI mark unless it would show
`✓`, which becomes `…`.

Use ↑↓ to move. On short screens the view scrolls through headings and
borders between rows. The footer keeps the selected row's GitHub link
even when the row scrolls out of view. Enter jumps to the first live
agent whose first item word is the row's `#n`, the PR's `PR#n`, or
the `#n` of a local issue the PR closes. Press `g`, Esc, ← or `◀ back` to return.

The daemon uses the header's two gh calls. The issue query also reads
up to ten issue references for each of the newest 100 open PRs. These
links expire with the issue list. Restart the daemon and reopen all
dashboards together after upgrading.

### Test slots and the boss's runtime in the header

The header shows `slots used/total` for the lock files `[tests] locks`
names in the shared `herdr-agentisan.toml` (ADR-001 A31): a slot is in use
while some process holds a lock on its file, as `/proc/locks` lists them,
counted every poll. A project's own `[projects.<p>.tests] locks` replaces
the shared list for its team (A40). Give absolute paths on tmpfs or ext4;
agentisan's gate keeps one per slot in
`$XDG_RUNTIME_DIR/agentisan/gate.<n>.lock`. A slot a boss holds with
`flock <lock> sleep …` shows as held, not used: `slots 1/2 (1 held)`.
Without a list, or off Linux, no slots are shown. The boss's `up 2h14m` counts
from when the boss's agent process started (A47), so it survives a daemon
restart and a `/clear`, while a new session or a handoff to another pane
starts it again. Where that start cannot be read, as off Linux and darwin, no
runtime is shown. After its status the boss line names the boss's model: a
Claude id `claude-<family>-<major>-<minor>` as `<family> <major>.<minor>`
(`opus 5.5` for `claude-opus-5-5`, a mark such as `[1m]` kept), any other
id as reported, each cut to 16 cells; before one is reported, the agent herdr
detects, dim (#280). On a narrow line it gives way after the stage, before the
item.

From 13 rows, even without a boss, two lines under the boss line show the
weekly balances (#342, #347). For example, `Claude  88% left this week ·
resets Dec 30, 10:00 am` and `Codex   41% left this week · resets Dec 28,
4:30 am · reported 2h ago`. Resets are local. Colour reflects the percentage
used, yellow from 80% and red from 95%. Shorter terminals and snapshots
without weekly balances from older daemons show no limit. Read effort,
permission mode and fast mode in the boss's own pane.

After upgrading, restart the daemon and reopen all dashboards. A new
dashboard refuses older snapshots that still have `usage` or `mode` on the
boss. Claude's `report statusline` now sends two words in the `usage` pane
token, the 5 hour and 7 day limits. The daemon ignores old four-word
tokens until they are replaced or expire after 180 seconds.

All teams on one server share the newest report from any team seat for each
provider. This assumes one login per provider. A second login can replace the
first one's reading. The age appears after 180 seconds and dates the Claude
statusline report or Codex token count. Claude can repeat an older API result.
The daemon keeps each balance through idle and closed panes until reset, then
shows a dash. After restart it relies on surviving tokens or new reports.

The daemon requests a pop-up on the first eligible poll that sees a rounded
95% or more on a 5h or 7d limit whose reset is still ahead (#223). The poll
must read both agents and workers. The pane named `<short>-boss` in the
boss tab must read as a Claude, with a terminal and with no worker binding
or unresolved claim that the poll can detect. A report from before a known
agent start is ignored. When the start is unknown, an older number can
still count. In two rare handover cases the pop-up can show another pane's
old number, and that uses up the one warning of that limit.

All bosses on a server share one attempt per duration and reset second,
even across shifts and logins. The daemon remembers attempts until it sees
the reset pass or restarts. A changed reset can warn again. If the record
of attempts is full, new warnings wait for space. A failed or hidden pop-up
gets no retry. A stop between reports can come without warning.

## The team's line in herdr's tab bar

`herdr-agentisan status line` prints herdr-status.sh's line for a team,
`PRs #878⏳ #886✓ · slots 2/2 · issues 14`, from the daemon's snapshot, so it
never calls gh (ADR-001 A41). A held slot reads as in the dashboard's header,
`slots 1/2 (1 held)` (A40). Run as herdr's `tab_bar_right` command, it
follows the focused workspace: the line is that workspace's team's, and
outside every team the entry hides. `--project <name>` shows one team
everywhere. What the daemon does not report is left out, and the line fits
the 80 characters herdr shows, the PRs giving way to a count first. A daemon
that is down, starting or slower than 1 s is one short line, such as
`agentisan: daemon down`, never a blank entry.

Put the `[ui]` keys of
[`docs/config/herdr-tab-bar.example.toml`](docs/config/herdr-tab-bar.example.toml)
in herdr's config, in place of herdr-status.sh's entry, and reload herdr's
config. herdr gives a tab-bar command no `HERDR_PLUGIN_STATE_DIR`, so the
command names the plugin's state directory with `--state-dir`, which the
shell works out from `XDG_STATE_HOME` or `HOME`, as herdr does. Retire
herdr-status.sh by hand after a live check; for the agentisan-skills team,
only once each project counts its own test slots.

## Gates

`task check` runs most of what CI runs: lint, format, vet, gosec, gitleaks,
govulncheck, race-enabled unit tests, the coverage floor, the large-file
ceiling, the docs parity check, and the pre-commit hooks. `go mod tidy` and
`go tool modernize` are separate CI jobs (`task tidy`, `task modernize`) not included in `check` — see
the command table in [AGENTS.md](AGENTS.md#commands) for the full, CI-verified
list.

Two of those have no Go builtin and are implemented in `internal/devctl`:

- **Coverage floor** — `go test` has no `--cov-fail-under`, so `devctl
  coverage` parses `go tool cover -func` and fails under 75%.
- **Docs parity** — `devctl docs-parity` proves the AGENTS.md command table,
  `Taskfile.yml` and `.github/workflows/ci.yml` describe the same gates, in
  every direction. A command table that drifts from CI teaches the next agent
  to "fix" a gate that was never broken.

## Agent instructions

`AGENTS.md` is canonical. `CLAUDE.md` is a single `@AGENTS.md` import so
Claude Code picks it up without creating a second source of truth.

## Layout

See the Layout section of [AGENTS.md](AGENTS.md).

## Dev container

`.devcontainer/` builds the local workflow into one image: Go 1.26.12, Task, uv
(which is how `uvx pre-commit` runs).
Everything `go tool` already resolves — golangci-lint, gosec, govulncheck,
modernize, gitleaks — is deliberately absent; go.mod is where those are pinned.

Each version is pinned in `.devcontainer/Dockerfile`, checked against the
publisher's sha256, and then run with `--version` in the same layer. A dead
pin, a renamed asset or a truncated download fails `docker build` rather than
surfacing an hour later as a confusing error.

`devcontainer.json` is strict, comment-free JSON on purpose. The devcontainer
spec permits JSONC, but the `check-json` hook runs over every `.json` file with
no exclusions, so a comment there fails the repo's own gate. The reasoning
lives in the Dockerfile comments and in this section instead.

The editor settings are part of that reasoning. `go.lintOnSave` is `"off"`
because golangci-lint is a `go tool` pinned in `go.mod`, not a binary on PATH
the Go extension can resolve; leaving it on produces a "tool not found" error
on every save and tempts the next reader to install a second, unpinned copy.
`task lint` owns linting, and the `lint` pre-commit hook runs the same target.
`gopls.formatting.gofumpt` and `source.organizeImports` are a pair, matching
the `gofumpt` and `goimports` formatters enabled in `.golangci.yml`: with only
the first, a format-on-save file still fails `task fmt` on import
grouping.

`postCreateCommand` runs `go mod download` and nothing else. Installing the git
hooks is deliberately left to the host: `.git/` is inside the bind mount, and
`uvx pre-commit install` writes an absolute interpreter path into the shared
`.git/hooks/pre-commit`, so a container-side install breaks `git commit` on the
host and a host-side install breaks it in the container — whichever ran last
wins. Pointing `core.hooksPath` at a container-only directory is no escape,
since `.git/config` is in the same mount. Run `task hooks:install` once on the
host; inside the container, run the gates through `task check`.
