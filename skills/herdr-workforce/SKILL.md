---
name: herdr-workforce
description: >
  Boss-only. Build out, inspect, resize and rotate the boss's herdr team
  through the herdr-agentisan plugin's workforce commands (team up, team
  status, worker spawn, worker retire; herdr-agentisan ADR-001 D7, D11, D12),
  and coordinate an authorized handoff. Use when the boss is asked to build
  out its team, check on the team, add or remove workers, act on a worker's
  context notice, maintain its coordination loop, or hand off its session.
  Reports "unavailable" when the installed herdr-agentisan lacks a command.
allowed-tools: Bash
disallowed-tools: Write Edit MultiEdit NotebookEdit
---

# herdr workforce

The boss owns the size and makeup of its team. The herdr-agentisan daemon
executes the boss's commands and never spawns, retires or replaces an agent on
its own (ADR-001 D1). Nothing about the team changes unless you run one of the
commands below. Workers never use this skill.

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
[Board loop](#board-loop-board-mode-boss).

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
completion delivery. If the command is interrupted, or ends without a JSON
answer, the outcome is unknown: the daemon runs the request to its end even
when your command is gone. Follow
[After an unknown outcome](#after-an-unknown-outcome) before anything else.
The workforce commands are:

| Command | Use |
| --- | --- |
| `team up [--project <p>]` | Fill each group up to its default count from the project profile. It fills only the slots still empty when it takes the team's lock, so a second `team up` adds nothing the first one added |
| `team status [--project <p>]` | Every worker's group, status, ctx, item, stage and idle time, plus open slots |
| `worker spawn --group <g> [--count <n>] [--model <m>] [--provider <claude-or-codex>] [--effort <level>] [--task-file <path-or->]` | Add workers. An explicit `--provider` wins over the task packet's preference and the group's default; `--effort` is subject to the configured routing constraints |
| `worker retire <id> [--after-handoff]` | Close a worker's pane, after its handoff with `--after-handoff` |

`team status`, `team up` and `worker spawn` take `--project <p>` when the
pane you run them from does not select the team.

## Read the result

Each workforce command prints one JSON object on stdout:
`{"ok":true,"data":…}` with exit 0, or
`{"ok":false,"error":{"code","message"}}` with exit 1. A help page or a
shell's command-not-found error is not such an object.

| Result | Meaning | What you do |
| --- | --- | --- |
| `ok` true | The daemon ran the command | Act on `data` |
| `bad_request` | The command line was refused before the daemon was asked: an unknown verb or flag, or a bad argument. Nothing ran | Review the command and flag against the table above and its `--help`; a verb or flag the installed build lacks is unavailable |
| `daemon_unavailable` | No daemon could be reached. Nothing ran | Restore plugin and daemon access (the `daemon-restart` action), or tell the user, quoting `error.message` |
| `daemon_no_answer`, or a missing or malformed result after the command was submitted | The outcome is unknown: the daemon may still be running it | Follow [After an unknown outcome](#after-an-unknown-outcome) |
| any other `error.code` | The daemon refused or failed | Read `error.message`; see Refusals. Do not resend it unchanged |

When a command is unavailable, never report a team change, never describe the
team from memory, and never emulate the command with raw herdr pane or agent
commands. If the user wants the change anyway, use your existing manual
process and say so. An unknown-flag `bad_request` can also be your own typo.
Compare the flag with the table above before reporting the command as
unavailable.

## After an unknown outcome

The daemon runs each request to its end even when your command is gone:
interrupted, killed, or ended with `daemon_no_answer`. No request carries
a key, so waiting alone never makes a repeat safe: only what you read once
the request has settled can. Count from the moment your command ended (the
interrupt, or the answer you lost), never from when you started it: the
daemon may have taken the request only just before. A request has settled
this long after that (its budget, plus 15 s):

| Command | Settled after |
| --- | --- |
| `team status`, `worker retire`, `send`, `board read` | 25 s |
| `team up`, `worker spawn` | 2 min |
| `worker retire --after-handoff` | 26 min |

Until then run nothing that changes the same group, worker or board. Then
read, and act only on what you read:

- `worker retire <id>`: run `team status` and find the members with id
  `<id>`. Only one with `"recorded": true` is the worker (a live row binds
  its pane): if there is one, the retire did nothing, and you may run it
  again. If none has `"recorded": true`, the retire happened, even when a
  member `<id>` with `"recorded": false` is listed (a pane left in the
  worker's tab, listed by the tab's label): never run it again, since a
  repeat closes that pane (#245).
- `worker spawn`: read the group with `team status` before every spawn.
  Once the spawn has settled, run `team status` twice at least 5 s apart
  (the daemon checks herdr every 3 s). When both agree, compare the group's
  members with `"recorded": true`, and its `unbound` rows, with your read
  from before: what is new is the first spawn's. Spawn only seats still missing, within your authority.
  Without a read from before, you cannot tell: stop, and tell the user what
  the group holds now.
- `team up`: repeat `team up`, never `worker spawn`: it fills only the
  slots still empty, so a repeat adds nothing the first one added.
- `send`: see [Message a worker or a boss](#message-a-worker-or-a-boss).
- `board read`: see [A lost board read](#a-lost-board-read).

## Refusals

- **Slot cap.** A spawn above a group's slot cap is refused, and the error
  names the cap. The cap changes only in the project's herdr-agentisan
  configuration. Retire or rotate a worker first, or ask the user to raise it.
- **tdaddy (D12, A10).** In a repo with a `go.mod`, `team up` and
  `worker spawn` refuse unless `tdaddy` is on PATH and the repo's Taskfile has
  `tdaddy:index` and `tdaddy:impact` tasks. Pass the error's instructions to
  the user. Do not work around it.
- **Agentisan.** Every session the daemon launches runs under Agentisan. A
  profile whose agent command bypasses Agentisan fails before any spawn.

## Message a worker or a boss

Send with `herdr-agentisan send <to> <body|->`, never with `herdr agent prompt`.
`<to>` is `boss` (your own team's boss), `<short>-boss` (another team's boss) or
a worker's logical id such as `ha-coder-2`. A body is at most 8 KiB: a larger
one is refused with `too_large` and nothing is delivered. `-` reads the body
from stdin; a body that starts with `-` goes after `--`. The daemon queues the
message and types it once into the recipient's agent pane, prefixed
`[msg <id> from <sender>]`; `delivered` means the input took the text, not that
the recipient acted. A boss in board mode reads its messages on the board,
not in its pane: see [Board loop](#board-loop-board-mode-boss). After sending to an idle worker, read its pane to confirm
a turn started. After an unknown outcome the message may be queued already:
`send` has no key, so a second `send` is a second message, and no command
shows a message still queued. Once it has settled (25 s after your command
ended), look for its body in the recipient's pane (or on its board). If it is
there, it arrived. If not, you cannot tell: do not resend; tell the user which
message, to whom, and when. Never resend with `herdr agent prompt`. The direct command, its receipt and its
failures: [messaging.md](references/messaging.md).

## Board loop (board-mode boss)

In board mode the daemon posts your notices and your team's messages on the
team's board instead of typing them into your input box (ADR-001 A74). You
learn of a post only through a `board wait` you keep running in the
background. Workers never use this section.

Every team is a tabs team. This section applies only when both hold:

| Condition | How you check |
| --- | --- |
| Its `notices.delivery` is `board` | `herdr-agentisan config resolve --config-dir <dir> --project <project>` prints `notices.delivery = "board"`. `"typed"` is the default |
| You run Claude | The daemon delivers on the board only to a boss whose agent it has seen and remembers as a supported board provider, currently Claude (ADR-001 A74). A boss running another agent is typed to, as before |

`<dir>` is herdr's configuration directory for the herdr-agentisan plugin; ask
the user if you do not know it. A pane shell has no `HERDR_PLUGIN_CONFIG_DIR`,
so pass it. The daemon reads the key once at start, so a change takes effect
at its next restart: until then `config resolve` can print `board` while the
daemon still types to you, and a wait started in that gap only waits.

### Availability (board loop)

Check a board command directly with `herdr-agentisan board wait --help` (or
`board read --help`). `board read` and `board wait` come with ADR-001 A60;
`notices.delivery` comes with A74.

- In a build without `notices.delivery`, `config resolve` prints no such line.
  No team is then in board mode, and this section does not apply.
- If the help check fails, tell the user the command is unavailable and quote
  the error. Never emulate it with raw herdr pane or agent commands.

### The loop

- When your team's `notices.delivery` is `board`, keep one
  `herdr-agentisan board wait` running in the background.
- When it ends:
  - exit 0: run `herdr-agentisan board read` (again while `more` > 0), act,
    and start the wait again;
  - exit 3: start it again;
  - `superseded`: another wait of yours took over;
  - `daemon_gone`, `daemon_unavailable` or `daemon_no_answer`: start it
    again once `herdr-agentisan daemon health` answers. A wait changes
    nothing, so a repeat is safe. Never fall back to `herdr agent prompt`;
  - `board read` ending in `daemon_no_answer`: follow
    [A lost board read](#a-lost-board-read) before you read again.
- Start it after every session start, and again each time it ends, as above.
  A late wait answers at once for every unread post.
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

| Command | Use |
| --- | --- |
| `board wait [--timeout <d>]` | Ends when a post past your read mark is on the board, at once if one is there already. `--timeout` defaults to 30m, at most 6h. Leave `--after` unset: it defaults to your read mark, so no post is missed |
| `board read [--limit <n>]` | Your unread posts, oldest first, and moves your read mark past them. `more` is how many are left. `--limit` defaults to 50, from 1 to 200 |
| `board read --all [--limit <n>]` | The newest posts, newest first, read or not, and your mark as `data.mark`. It moves no mark: use it to look back or to recover a lost read, never as the loop's read |
| `daemon health` | Answers while the daemon is up |

### Read the result

stdout is one JSON object: `{"ok":true,"data":…}` or
`{"ok":false,"error":{"code","message"}}`.

| Exit | stdout | What you do |
| --- | --- | --- |
| 0 | `ok`, with `data.unread` | `board read`, again while `more` > 0; act on the batch; start the wait again |
| 3 | `ok`, with `data.timed_out` true | Start it again |
| 1 | `error.code` is `superseded` | Nothing: a later wait of yours is running |
| 1 | `board wait`: `error.code` is `daemon_gone`, `daemon_unavailable` or `daemon_no_answer` | Start it again once `herdr-agentisan daemon health` answers. Poll it within a finite budget ([boss-loop.md](references/boss-loop.md)). Never fall back to `herdr agent prompt` |
| 1 | `board read`: `error.code` is `daemon_no_answer` | The daemon may have moved your read mark past posts that never reached you. Follow [A lost board read](#a-lost-board-read) |
| 1 | any other `error.code` | Do not restart it in a loop. Tell the user, quoting `error.message` |

### A lost board read

Keep `data.mark` from the last board answer that reached you: `board wait`
and `board read` both report it. Call it `L`. A lost read may have taken the
posts with `seq` above `L`. Seqs are shared with every other team's board,
so they skip numbers: never judge a gap by the numbers.

1. Wait 25 s from when the lost read ended: until it has settled it may
   still move your mark.
2. Run `herdr-agentisan board read --all --limit 200`. It moves no mark, so
   run it again if it too ends without an answer. Its `data.mark` is your
   mark now; call it `M`.
3. If `M` equals `L`, the lost read took nothing: go on with the loop.
4. Otherwise act, oldest first, on each post with `seq` above `L` and at
   most `M`. Posts above `M` are still unread: the next `board read` brings
   them, so leave them for it.
5. That covers every lost post only if the answer holds fewer than 200 posts
   or its oldest post's `seq` is `L` or lower. If not, the posts between `L`
   and the oldest one shown were marked read and no board command can show
   them: tell the user at once, naming `L`, `M` and that oldest `seq`, then
   go on with the loop.
6. If you hold no `L` (no board answer reached you since your session
   started), a gap cannot be ruled out: act on the posts up to `M` that your
   own record does not show as handled, and tell the user the same way.

## Context notices (D7)

The daemon notifies you when a worker crosses a context level. You decide what
happens; the daemon never acts alone.

| Level | Context used | You normally |
| --- | --- | --- |
| Soft | 55% | Let the worker finish its unit, then rotate it |
| Hard | 65% | Rotate it now |
| Ceiling | 75% | Act now. The user is alerted too |

The thresholds are configurable per project and role; these are the defaults.
An explicit session/project rotation policy takes precedence, including a
checkpoint/rotation at 55%; outstanding work does not raise that boundary.
The same boundary applies to you. See
[Hand off your own session](#hand-off-your-own-session-d7-a7).
At any level you may instead reassign the work or retire the worker.
`team status` shows the load (queued work, idle workers, open slots), so the
same commands serve rotation and scaling. Until the daemon sends notices,
check ctx with `team status`.

## Rotate a worker (D7)

Automatic replacement spawn is unavailable in this release. Checkpoint the
old worker under the team's authorized handoff procedure. If staffing must
change, use the supported retire/handoff-ready flow only with authority. A
fresh ordinary spawn is a separate operation. It does not promise worker-ID
continuity or inbox transfer.

## Shrink the team

`worker retire <id> --after-handoff` closes the pane only after the worker's
handoff, and returns its undelivered messages to you. The worker writes its
checkpoint, then marks it written with `herdr-agentisan handoff ready`. Read
a refusal's code (`handoff_pending`, `pane_changed`, `herdr_failed`,
`handoff_failed`) before acting on it. Without `--after-handoff` the pane
closes at once: use that only for a worker with nothing to hand off.

## Hand off your own session (D7, A7)

At a configured context boundary, write a checkpoint and stop. Automatic boss
handoff is unavailable in this release: report `blocked`, name the missing
capability, and wait for authorization to use the team's manual shift. Never
type `/compact` into a pane.

1. Write your checkpoint first: team state, open items, standing orders.
2. Report `blocked` and wait for the user to authorize the manual shift.
3. The successor reads your checkpoint and acknowledges. Until it has, you
   stay in charge: require an acknowledged successor and keep one boss in
   charge.

Workers keep running during the handoff, and messages to the boss queue.
Exactly one boss is in charge at all times.
