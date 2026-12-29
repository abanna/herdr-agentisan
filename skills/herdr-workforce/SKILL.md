---
name: herdr-workforce
description: >
  Boss-only. Delegate by worker type and keep Claude and Codex about even
  unless one is low on its weekly limit. Build out, inspect, resize and
  rotate the boss's herdr team through the herdr-agentisan plugin's
  workforce commands (team check, team up, team status, worker spawn, worker retire,
  ADR-001 D7, D11, D12). Use when the boss is asked to build out its team,
  check on the team, add or remove workers, act on a worker's context
  notice, maintain its coordination loop, or coordinate an authorized handoff.
  Reports "unavailable" when the installed herdr-agentisan lacks a command.
allowed-tools: Bash
---

# herdr workforce

Start a new team with `herdr-agentisan team check --project P`, using its
project name for P. Read all five rows even on exit 0. Follow `next` for a
`missing` prerequisite and verify anything `unknown`. The check only reports.
Confirm the workspace, boss tab and agent name before any rename. Have the
owner find the team's workspace with `herdr workspace list` and verify the
`<short>-boss` tab with `herdr tab list`. Before `team up`, opening the
dashboard or the first boss shift, the owner sets the name once by hand
with `herdr workspace rename <workspace> P`, using the verified workspace
ID even if the name already matches. An automatic name can change to the
dashboard's folder when the old boss pane closes. If P disappears, repeat
the check and rename, wait one poll and retry `board read`. If several
workspaces show P, only the first in sidebar order counts. Never guess
which one to rename.

Check the running route before starting workers. Typed mail can answer an open form.
For Claude, set `delivery = "board"` under `[projects.P.notices]`, validate
with `herdr-agentisan config resolve --config-dir DIR --project P` and run
herdr's `daemon-restart` action after changes. Check again and follow the
[board loop](#board-loop) when delivery is `board`. That row then says how
to test the wake-up hooks by hand; the check does not judge them. Do the test
once when the hooks are set up. In Go, fix any tdaddy
refusal. The skill check compares the project's Claude copy. Check personal
skills with `/skills` in Claude. For Codex, check `.agents/skills` in the
repo and `~/.agents/skills` yourself. Back up local edits outside
`.claude/skills` before reinstalling.

Before assigning work, read the project row's `next` even on `fine`.
Tell the user the task's tracker, whether the coding skill can read that issue, whether
it accepts the exact test command, and the heavy job's own memory cap.
In a trusted project, if the installed bundle or plugin offers `workflow.probe`,
ask it once at the project root through its MCP server. Supply `tracker`
only when the task names it. Give the result and next step separately
for the tracker mapping and Basic's test command form. A mapping cannot
prove access. Basic cannot speak for other skills. If unavailable, check
the installed instructions and say what remains unknown. Keep the test
wrapper. A lock alone cannot prove a cap. Give each worker the dashboard
closing lines.

Codex asks once per folder whether to trust it. Before the first Codex
worker starts, the user runs codex --no-daemon once in a herdr pane in
the project's repo and answers the prompt.

The boss owns the size and makeup of its team. The herdr-agentisan daemon
executes the boss's commands and never spawns, retires or replaces an agent on
its own (ADR-001 D1). The user and herdr can still close panes or rename tabs,
so read `team status` before you act on the team. Workers never use this
skill.

## Delegate by worker type

Your session has to last. Leave the long reads, edits and test runs to
workers. You decide, brief them, judge their reports and talk to the user.
If you reach for a third file to answer one question, stop and hand it out.

| Type | When to use it | Why |
| --- | --- | --- |
| `research` | Before a change, trace a bug, compare two approaches and their sizes, or read a long thread | The answer fits in a short report |
| `coder` | Give one coder the change, tests, refactoring, cleanup and rehearsals until the user merges it | Two coders on one item can undo each other's work |
| `precheck` | Ask what breaks the plan before the build, or the change before review | Catch a bad assumption while it is cheap to fix |
| `qa` | Run the finished change independently on a separate copy | The author may have missed a case |
| `review` | Give a fresh reader one pull request, read-only | Judge the exact change proposed for merge |
| `librarian` | Keep docs, issues, the tracker and your records current | Small updates add up in your context |
| `debugger` | Trace what happened to the team, read-only | The event trail can settle what a pane no longer shows |

At takeover, after each merge and whenever you read `team status`, check
the queue against each type. Hand out real, authorized work. Leave a type
empty when it has none. Plan a refactor when findings share a cause, the
same code keeps changing or a change leaves code unused.

Say what counts as done, what the worker may decide alone, where to report
and when to stop. Ask for a short report and work from that.
After spawn succeeds, give the brief by `send --message-id <id>` with a fresh, saved ID. `--task-file` holds JSON routing data the worker never sees.

## Use both providers

Keep Claude and Codex workers about half and half across the team. Use just
one only when the other is low on its weekly limit, and tell the user why.
Check `data.weekly` in `team digest --json`. Subtract `used` from 100 for
the percentage left. A missing reading is unknown.
Have Codex check Claude's work and Claude check Codex's. Use `precheck` or
`qa` for a Claude check. For now `review` runs only on Codex and `debugger`
only on Claude (ADR-001 A62).

Check each worker's `provider`, where recorded, in `team status`.
`team up` fills seats with each group's default provider. To control the
mix, use `worker spawn --provider`. Without that flag or a task packet's
`provider_preference`, spawn takes the same default. One `--count 6` asks
for six of a kind. For three of each where both are allowed and six slots
are free, use the same `--group` twice, first with `--count 3 --provider claude`,
then with `--count 3 --provider codex`. Check the first result before the second.

Take the provider's configured model from `herdr-agentisan.toml`. With
routing on, use a binding the role allows (`[routing.bindings.<name>]`).
If unsure, omit `--model`. It never selects the provider (ADR-001 A66).
Use the strongest allowed model for design, hard logic and adversarial
checks, a lighter one for records and small changes.

## Boss continuation contract

After each action or delivered event, reconcile current authorized work and
choose one outcome. A `BOSS:` line or pane status alone is not completion.

| Outcome | Required condition and next step |
| --- | --- |
| `act` | An authorized next action is possible: do it, then reconcile again |
| `wait` | Work remains but needs an event: retain one owned, supported observer with exact handles and finite poll/rearm budgets |
| `complete` | Every assigned obligation is evidenced complete or explicitly released by its owner: report that boundary and retire the observer |
| `blocked` | No authorized action or supported wait can advance the remaining work: name the missing capability/evidence, owner and resume condition. At your own context boundary, checkpoint, report the unavailable automatic boss handoff as blocked, and wait for authorization to use the team's manual shift |
| `user_pause` | User pause/cancel/Esc, unsent input or a user/approval wait protects the affected scope; completion events do not authorize resuming it |
| `handoff` | A configured context boundary or authorized ownership transfer requires a checkpoint and acknowledged transfer |

User direction, approval boundaries and configured context policies win over
continuation. Apply a pause to its requested scope; independent authorized
work may proceed only when that scope permits it. Never turn a wait into an
unbounded loop or claim that command completion restarts an ended Codex turn.
Before choosing `wait`, read [the observer contract, host adapters and scenario
matrix](references/boss-loop.md). This is an instruction contract, not a Stop
hook veto or an installed external idle-wake mechanism.

## Availability

Use the installed plugin's commands directly. If a required command or
option is uncertain, check the exact verb and flag with
`herdr-agentisan <group> <verb> --help`: read that the verb and the flag are
listed, since a parent's help can exit 0 for a verb it lacks. Report a missing
capability and stop that action. Automatic boss handoff (`boss handoff`) and
replacement spawn (`worker spawn --replaces`) are unavailable in this
release.
The board has its own direct commands: their availability note is in
[Board loop](#board-loop).

## Under Codex

A herdr-launched Codex boss needs permission to reach the installed daemon's
socket. Launcher profiles may supply `--sandbox danger-full-access`; inspect
the active host contract and the native CLI's reachability result rather
than inferring access from the provider name. This skill does not set sandbox
flags or change
permissions. Socket access and supported wait/poll delivery are separate checks.

## Run a command

```bash
herdr-agentisan team status
```

Call the plugin binary directly. `worker retire --after-handoff` can wait up
to 25 minutes for the worker's handoff: run the native command through one
supported host wait/poll adapter and retain its exact handle, output location
and deadline as described in [boss-loop.md](references/boss-loop.md), with the
deadline past the command's own budget. Backgrounding alone does not arrange
completion delivery. If the command is interrupted, ends without a JSON
answer, or answers a code not among its refusals, the outcome is unknown:
the daemon runs the request to its end even when your command is gone. Follow
[After an unknown outcome](#after-an-unknown-outcome) before anything else.
The workforce commands are:

| Command | Use |
| --- | --- |
| `team up [--project <p>]` | Fill each group up to its default count from the project profile, counting the workers `team status` lists (a recorded worker counts for its own group, wherever its tab is), and try to open the team's dashboard above you when none is open. Check `data.dashboard_error` even on success |
| `team status [--project <p>]` | Every worker's group, status, ctx, item, stage and idle time, plus open slots |
| `team digest --json [--project <p>]` | Read the cached snapshot, including weekly usage when reported |
| `worker spawn --group <g> [--count <n>] [--model <m>] [--provider <claude-or-codex>] [--effort <level>] [--task-file <path-or->]` | Add workers. An explicit `--provider` and the task packet's preference must agree (else `provider_mismatch`); either wins over the group's default; `--effort` is subject to the configured routing constraints |
| `worker retire <id> [--after-handoff]` | Close a worker's pane; with `--after-handoff`, once a handoff mark is on it (see [Shrink the team](#shrink-the-team)) |

`team status`, `team up` and `worker spawn` take `--project <p>` when the
pane you run them from does not select the team.

Before sending an order, run `herdr-agentisan message new-id` locally.
Save its successful `data.id` with the order, sender, recipient and time
in your handoff record before `herdr-agentisan send --message-id <id> -- <to> <body|->`.
Use a fresh ID per order. If the build lacks the flag, stop and tell the user.

## Read the result

Each workforce command prints one JSON object on stdout:
`{"ok":true,"data":…}` with exit 0, or
`{"ok":false,"error":{"code","message"}}` with exit 1. A help page or a
shell's command-not-found error is not such an object.

| Result | Meaning | What you do |
| --- | --- | --- |
| `ok` true | The daemon ran the command | Act on `data`. Tell the user about any `data.warnings`, such as messages that cannot reach the boss |
| one of the command's refusal codes below | Refused before a team change, except for the confirmed cleanup in `spawn_prompt` | Act on `error.message` (see Refusals), never by `herdr agent prompt`, whatever it says: fix the command (a verb or flag the build lacks is unavailable), send a `too_large` body by file under the same saved ID ([messaging.md](references/messaging.md#body)), or for `daemon_unavailable` restore plugin and daemon access (the `daemon-restart` action) or tell the user |
| any other code, or a missing or malformed result after the command was submitted | The outcome is unknown: the daemon may have changed the team, and may still be running it | Follow [After an unknown outcome](#after-an-unknown-outcome). You can repeat `team status` and `team digest --json` safely |

In `team status`, check `data.waiting_mail` for worker mail over a minute old still queued or being tried under this project name. Do not resend it.

The refusal codes, by command:

- every command: `daemon_unavailable`, `unknown_op`, `unsupported_version`
- `team up`: `unknown_project`, `config_invalid`, `bypasses_agentisan`,
  `preflight_failed`, `invalid_id`, `unknown_role`, `override_refused`,
  `routing_blocked`, `provider_mismatch`
- `worker spawn`: those of `team up`, and `unknown_group`, `slot_cap`,
  `provider_refused`, `spawn_prompt`
- `worker retire`: `bad_request`, `config_invalid`, `bypasses_agentisan`,
  `unknown_worker`, `not_a_worker`, `handoff_timeout`
- `send`: `bad_request`, `too_large`, `caller_unverified`, `unknown_sender`,
  `unknown_recipient`, `herdr_failed`, `herdr_gone`, `config_invalid`,
  `bypasses_agentisan`, `message_id_conflict`
- `message status`: `message_unavailable`, `bad_request`, `caller_unverified`,
  `unknown_sender`, `herdr_failed`, `herdr_gone`, `config_invalid`, `bypasses_agentisan`

A conflict or unavailable status leaves the original order uncertain.
Do not send again. Tell the user what happened.

Every other code is an unknown outcome, among them `not_ready`, `timeout`,
`failed`, `daemon_no_answer`, `store_failed`, `pane_changed`, `spawn_failed`,
`handoff_pending`, `no_handoff`, `handoff_changed`, `stage_mismatch`,
`worker_starting`, and `bad_request`,
`herdr_failed` or `herdr_gone` from a command whose list lacks it.

When a command is unavailable, never report a team change, never describe the
team from memory, and never emulate the command with raw herdr pane or agent
commands. If the user wants the change anyway, use your existing manual
process and say so. Check each flag against the table above and its `--help`
before you run `team up` or `worker spawn`: their `bad_request` is an
unknown outcome.

## After an unknown outcome

The outcome is unknown when your command is interrupted, killed, ends
without a JSON answer or answers a code not among its refusals above; the
daemon runs each request to its end even then. For a send with a saved ID,
read `herdr-agentisan message status <id>` on the same server. Check the
parties and report the row's state and any return. A read proves only
what was recorded for that ID. A miss (`message_unavailable`) can race
the send. A conflict (`message_id_conflict`) cannot identify the body.
Without a saved ID or a conclusive read, report the outcome as unknown.
Matching text never proves delivery. After an unknown outcome of `team up`, `worker spawn`,
`worker retire` or `send`:

- never run it again, even after an inconclusive read;
- after `team up` or `worker spawn`, run nothing else that changes the
  group (for `team up`, the groups it fills); after `worker retire` or
  `send`, nothing else that changes that worker (for `send`, its
  recipient). The rest of the team goes on as before;
- tell the user the command, its arguments, when it ended, and what
  `team status` shows now: in your final message of the turn, and also
  where your team keeps what waits on the user, if it keeps such a place.
  Then wait for their decision on that group or worker.

`message status`, `team status`, `team digest --json` and plain `board wait`
change nothing. Run them again freely. For `board read` and `board wait --skip`, follow
[The loop](#the-loop).

## Refusals

- **Startup prompt.** On `spawn_prompt`, every worker in this spawn stopped at
  a named prompt. The daemon marked every row failed and herdr confirmed
  every pane closed. Only the user answers the prompt. Pass them the steps
  in the message and wait for their confirmation before spawning again.
  A prompt named in `spawn_failed` still means an unknown outcome.
- **Slot cap.** A spawn above a group's slot cap is refused, and the error
  names the cap. The cap changes only in the project's herdr-agentisan
  configuration. Retire or rotate a worker first, or ask the user to raise it.
- **Jev (A57).** A coder `worker spawn` with `--task-file` can send its
  packet to Jev, a billed request, before it answers `slot_cap`,
  `unknown_group`, `unknown_project`, `bypasses_agentisan` or
  `preflight_failed` after a change. Even on an unchanged team, an invalid
  stronger model can cause `config_invalid`, and a startup prompt can cause
  `spawn_prompt`. Check `team status` for a free slot first.
  Sending does not prove billing. Report the Jev status in
  `error.message`. For unknown delivery, missing status or no answer,
  tell the user a request may have been billed.
- **tdaddy (D12, A10).** In a repo with a `go.mod`, `team up` and
  `worker spawn` refuse unless `tdaddy` is on the daemon's PATH and the repo's Taskfile has
  `tdaddy:index` and `tdaddy:impact` tasks. Pass the error's instructions to
  the user. Do not work around it.
- **Agentisan.** Every session the daemon launches runs in a repo with the
  Agentisan bundle or the Agentisan plugin. A repo with neither, or a profile
  whose agent command bypasses Agentisan, fails before any spawn.

## Message a worker or a boss

Send orders with `herdr-agentisan send --message-id <id> -- <to> <body|->`, never with `herdr agent prompt`.
`<to>` is `boss` (your own team's boss), `<short>-boss` (another team's boss) or
a worker's logical id such as `ha-coder-2`. A body is at most 8 KiB: a larger
one is refused with `too_large` and nothing is delivered. Use the saved ID:
`herdr-agentisan send --message-id <id> --file <path> -- <to>`. `-` reads the body
from stdin; a body that starts with `-` goes after `--`. The daemon queues the
message and types it once into the recipient's agent pane, prefixed
`[msg <id> from <sender>]`; `delivered` means the input took the text, not that
the recipient acted. A boss in board mode reads its messages on the board,
not in its pane: see [Board loop](#board-loop). After sending to an idle
worker, its pane shows whether a turn is running, not which message started
it. After an unknown outcome the message may be queued already,
and a second plain `send` is a second message. No body
you see shows which message it belongs to. Do not resend: follow
[After an unknown outcome](#after-an-unknown-outcome). Never use
`herdr agent prompt` for it. The direct command, its receipt and its
failures: [messaging.md](references/messaging.md).

## Board loop

In board mode the daemon posts your notices and your team's messages on the
team's board instead of typing them into your input box (ADR-001 A74). A
background `board wait` tells you when posts wait. If you run Claude Code
with the wake hooks installed, they can also wake you when you are idle.
Your own wait takes precedence (ADR-001 A90). Workers never use this section.

Read `herdr-agentisan daemon health --json` and find your project under
`delivery`. Its `mode` is `board`, `typed` or `held`. The daemon remembers the
last boss `provider` it saw. `changed_at` gives the time of the poll that
last saw the provider change.
An empty provider and null time mean none seen since startup. In held mode
messages wait for that first sighting. If the entry is missing or health
fails, delivery is unknown. `config resolve` reads the file, which may have
changed since startup.

After the availability checks below, keep one `board wait` running
whatever the configuration says. Delivery can change after the health
check, and a typed boss may still have unread posts.

The board keeps a post 30 days and at most 2,000 posts a board, read or not:
a post left unread past that is gone, and no command shows that it was.

### Availability (board loop)

Check a board command directly with `herdr-agentisan board wait --help` (or
`board read --help`). `board read` and `board wait` come with ADR-001 A60.

- If the help check fails, tell the user the command is unavailable and quote
  the error. Never emulate it with raw herdr pane or agent commands.
- Before the session's first `board read`: `board read --help | cat` must say
  `After a failed read`. If it does not, the installed command is older than
  this page and can mark posts read before it prints them. Do not run
  `board read` or start the loop until it is updated: tell the user so, and
  that posts after the last `seq` you acted on may be marked read unseen.

### The loop

For a preview, `herdr-agentisan team digest --board` shows your mark, newest
seq, unread count and up to ten unread posts, oldest first, with the count
left. The team's cached PRs, seats and test slots follow. No mark moves.
Use `--board` without `--project`, `--read-in` or `--json`. Plain `team digest`
and its JSON form read only the snapshot.

- Keep one `herdr-agentisan board wait` running in the background.
- When it ends:
  - On exit 0 with `--skip`, act on `data.posts` with no `board read`.
    After a plain wait exits 0, run `herdr-agentisan board read` (again while
    `more` > 0) and act on its posts. Restart the same wait in either case.
    Record each `seq` you act on, and skip a post whose `seq` you already
    acted on. If you lose the output of a read or a wait with `--skip`
    after it printed, page through the posts with
    `herdr-agentisan board peek --after <last seq you acted on>`. With no such
    `seq`, tell the user that posts may be missing;
  - exit 3: start it again;
  - `superseded`: another wait as your team's boss, from any pane, replaced
    yours, and no answer shows that it runs for you: start yours again. If it
    is superseded again, tell the user that another program takes your team's
    board wait, and report `blocked` ([boss-loop.md](references/boss-loop.md));
  - `daemon_gone`, `daemon_unavailable` or `daemon_no_answer`: start it
    again once `herdr-agentisan daemon health` answers. A wait can mark
    skipped posts without printing them. Never fall back to `herdr agent prompt`;
  - `board read` ending in any `error.code` but `bad_request`: make the
    [check](#availability-board-loop) again. If it passes, the read marked
    nothing: read again once `herdr-agentisan daemon health` answers, within a
    finite budget ([boss-loop.md](references/boss-loop.md));
  - If `board read` or a wait with `--skip` exits 1 after an `ok` answer,
    act on its posts. Your mark may not have moved, so a post may return.
    If the same page comes back a second time, stop and tell the user.
- Another program in your tab can read the board as you do (ADR-001 A60),
  and each consuming `board read` moves the one mark you share. A post it takes never
  reaches you. No answer names what was taken: the `mark` that `board wait`
  and `board read` report shows only that your mark moved (#232). At each
  session start, tell the user so, in your final message of the turn and
  also where your team keeps what waits on the user, if it keeps such a
  place.
- Start it after every session start, and again each time it ends, as above.
  A plain wait answers at once if any post is unread.
- Each read returns a batch of posts, each a small JSON object: act on the
  batch, not post by post.
- The continuation contract above still governs. A user pause, cancel or Esc,
  a handoff, or `complete` retires this wait through its own handle; do not
  start it again until work is authorized again, and read the board first
  then.

### Run the wait

```bash
herdr-agentisan board wait
```

- **Run it in the background,** with your shell tool's background mode. In
  Claude Code, that is Bash with `run_in_background`. Its completion notice
  opens your next turn.
- **Never in the foreground:** it blocks your turn until a post comes, up to
  its timeout.
- **This wait is your one observer for the board**
  ([boss-loop.md](references/boss-loop.md)). Keep its task ID. Never start a
  second while it runs: the second ends the first with `superseded`.

To sleep through CI passes and thumbs-up, run this wait instead (ADR-001 A78):

```bash
herdr-agentisan board wait --skip ci_passed,approved
```

- Only the boss can skip these two kinds. Leave out a kind you are waiting for.
  Messages, split posts, `turn_ended` and `ctx_soft` always wake you.
- On exit 0, act on `data.posts` with no `board read`. The wait printed those
  posts and marked them read. Restart the same wait in the background.
  `data.more` counts all remaining posts, even ones the next wait may skip.
- The wait marks skipped posts read too. While retained, see them with
  `herdr-agentisan board peek --after <seq>`.
- On `bad_request`, run the plain wait. Older builds may lack `--skip`.

| Command | Use |
| --- | --- |
| `board wait [--skip <kinds>] [--timeout <d>]` | Wakes on the first post past your read mark that you did not ask to skip. `--timeout` defaults to 30m, at most 6h. Leave `--after` unset. It cannot be combined with `--skip` |
| `board read [--limit <n>]` | Your unread posts, oldest first; it moves your read mark past them once it has printed them. `more` is how many are left. `--limit` defaults to 50, from 1 to 200 |
| `board peek --after <seq> [--limit <n>]` | The posts after that seq, oldest first, read or not. It moves no mark and takes no wait. A page shorter than `--limit` is the end. `--limit` defaults to 50, from 1 to 200. Always give `--after`: a daemon built before #276, such as 00fec10, refuses a peek without it (`bad_request`), and one built before #257 has no peek (`unknown_op`) |
| `daemon health` | Answers while the daemon is up |

### Read the result

stdout is one JSON object: `{"ok":true,"data":…}` or
`{"ok":false,"error":{"code","message"}}`.

| Exit | stdout | What you do |
| --- | --- | --- |
| 0 | `ok`, with `data.unread` | With `--skip`, use `data.posts`. Otherwise run `board read`, again while `more` > 0. Act on the batch, but skip a `seq` you already acted on. Restart the same wait |
| 3 | `ok`, with `data.timed_out` true | Start it again |
| 1 | `error.code` is `superseded` | Another wait as your team's boss, from any pane, replaced it; no answer shows that it runs for you: start yours again, and if it is superseded again, tell the user and report `blocked` |
| 1 | `board wait`: `error.code` is `daemon_gone`, `daemon_unavailable` or `daemon_no_answer` | Start it again once `herdr-agentisan daemon health` answers. Poll it within a finite budget ([boss-loop.md](references/boss-loop.md)). Never fall back to `herdr agent prompt` |
| 1 | `board read`: any `error.code` but `bad_request` | Make the [check](#availability-board-loop) again. If it passes, the read marked nothing: read again once `herdr-agentisan daemon health` answers, within a finite budget ([boss-loop.md](references/boss-loop.md)) |
| 1 | `board read` or a wait with `--skip`, after an `ok` answer | The posts were printed, but your read mark may not have moved: act on them, and skip any that return again. If the same page comes back a second time, stop and tell the user |
| 1 | any other `error.code` | Do not restart it in a loop. Tell the user, quoting `error.message` |

## Context notices (D7)

The daemon notifies you when a worker crosses a context level. You decide what
happens; the daemon never acts alone.

| Level | Context used | You normally |
| --- | --- | --- |
| Soft | 55% | Let the worker finish its unit, then rotate it |
| Hard | 65% | Rotate it now |
| Ceiling | 75% | Act now. The user is alerted too |

The thresholds are configurable per project and role; these are the defaults.
A configured token ceiling can put a worker's levels lower still. `team status`
shows no levels. A notice names the level crossed. A worker can check its own
levels with `herdr-agentisan worker ctx`. Your pane gets `not_a_worker`.
For your own ctx, check `data.boss[].ctx` in `team status`.
An explicit session/project rotation policy takes precedence, including a
checkpoint/rotation at 55%; outstanding work does not raise that boundary.
The same boundary applies to you. See
[Hand off your own session](#hand-off-your-own-session-d7-a7).
At any level you may instead reassign the work or retire the worker.
`team status` shows the load (each worker's idle time, open slots), so the
same commands serve rotation and scaling. The configuration can switch off
every notice but the ceiling's (`notices.skip`), and no answer shows what the
running daemon sends: never wait for a notice. Read each worker's ctx with
`team status` at the end of each unit of work, and act on the levels that apply to it;
for a worker with `"ctx": null`, tell the user its context is unknown.

## Rotate a worker (D7)

Automatic replacement spawn is unavailable in this release. Checkpoint the
old worker under the team's authorized handoff procedure. If staffing must
change, use the flow in [Shrink the team](#shrink-the-team) only with authority. A
fresh ordinary spawn is a separate operation. It does not promise worker-ID
continuity or inbox transfer.

## Shrink the team

`worker retire <id> --after-handoff` closes the pane once a handoff mark is
on it, and returns its undelivered messages to you. Retire, with or without
`--after-handoff`, only a member `team status` lists with `"recorded": true`,
by its `id`. For any other member, retire nothing and tell the user. A mark can be left
from an earlier rotation, and no answer shows which checkpoint it stands for, so:

1. Once `team status` shows the worker `idle` or `done`, wait 25 s: a `handoff ready`
   it ran can still land until then. Then run
   `herdr-agentisan handoff ready <id> --clear`.
2. Go on only when it answers `ok` with `"ready": false`. On any other
   answer, do not use `--after-handoff`: tell the user.
3. Have the worker write a checkpoint listing every file it wrote, scratch paths
   holding the only copy of anything, and jobs still running. Before either of you
   marks ready or anyone retires the worker, verify that all pane-dependent work
   has finished or been safely handed off. The worker then marks the checkpoint
   with `herdr-agentisan handoff ready`. A worker that cannot reach the daemon
   (a sandboxed Codex worker's command answers `daemon_unavailable`) tells
   you instead: read its checkpoint yourself, then run `herdr-agentisan handoff ready <id>`
   (ADR-001 A33).
4. Run `worker retire <id> --after-handoff`. Read its answer as
   [Read the result](#read-the-result) says: of the handoff codes only
   `handoff_timeout` is a refusal.

Without `--after-handoff` the pane
closes at once: use that only for a worker with nothing to hand off.

After a crash or restart, check each `lost` row under `unbound` in
`team status`: its worker may still be working, in a `"recorded": false` pane.
First confirm it has stopped and left nothing to hand off. If unsure, retire
nothing and tell the user. Otherwise run `worker retire <id>` by that row's
logical id without `--after-handoff`, never by pane id. Close the tab
`data.message` names by hand only if it is empty.

## Hand off your own session (D7, A7)

At a configured context boundary, write a checkpoint and stop. Automatic boss
handoff is unavailable in this release: report `blocked`, name the missing
capability, and wait for authorization to use the team's manual shift. Never
type `/compact` into a pane.

1. Write your checkpoint first: team state, open items, standing orders,
   each worker's outstanding work, and the last board seq you read. This
   skill blocks no tool. Use your file tools for briefs and checkpoints. Until
   the successor acknowledges, add to it each post (by `seq`) or message (by
   its id) you act on after that, with what you did.
2. Report `blocked` and wait for the user to authorize the manual shift.
3. The successor reads your checkpoint and acknowledges. Until it has, you
   stay in charge: require an acknowledged successor and keep one boss in
   charge.

Workers keep running during the handoff. Nothing holds messages to the boss
for your successor: until your pane closes, the daemon types them into it,
or posts them on the board, where your reads move the mark your successor
reads from. A message after your checkpoint may reach no one. So the
successor, after it acknowledges, reads the checkpoint again, runs
`herdr-agentisan board peek --after <the checkpoint's board seq> --limit 200`,
then again with `--after` the last post's `seq` while a page holds 200 posts,
acts, oldest first, on each post it returns that the checkpoint
does not record as handled, recording each and skipping one its
`board read` returns again, asks each worker with outstanding work for its
latest result with `send`, and tells the user that messages between the
checkpoint and its takeover may be lost. It starts its board wait only after it acknowledges. Exactly one boss
is in charge at all times.
