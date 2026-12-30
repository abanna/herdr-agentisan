# ADR-002: aworkforce, workers fetch their mail independent of the terminal host

**Status** Accepted 2026-12-30. Milestone 1 has a build that was tried on a test server. Milestones 2 and 3 are not built, apart from a foundation for 3 that nothing uses yet.
Accepting this document merges, installs and enables nothing. Each milestone still needs its own decision for that.

This document holds the decisions. The [engineering specification](../specs/0002-worker-mail.md) holds the detailed requirements,
says which of them the build meets, and lists where the build differs from the earlier proposal on purpose.

## 1. The direction

aworkforce is the Go command line and daemon that today is herdr-agentisan.
It owns the lasting things about a team: who the workers are, their roles and lifecycle, routing and scheduling,
assignments, mailboxes, handoffs, context and rotation, dashboards, notices and traces.
A terminal host shows the workers. It does not decide who they are or what mail they get.
Renaming the repository or the program is not part of this decision.

Today mail depends on the host. The daemon looks at a terminal, then types into it, and the receiver can change in between.
We forced that change in tests with stand-ins, 120 tries on each host. The text reached the wrong receiver in 40 of 120 on Herdr and 60 of 120 on Rex.
These are forced cases. They give no rate for ordinary use and do not rank the hosts.
A better check narrows the gap but cannot close it, because looking and typing stay two steps.

**The rule that changes.** For a worker that fetches, a message is never sent to a terminal.
It stays in the daemon's database until the worker's own agent process asks for it. The daemon decides on every request whether that process may have it.
A wake carries no text and gives no right to read.

Six decisions follow from it.

1. **SQLite decides.** The daemon's `state.db` holds every message, who may read it and what happened to it. There is one database and one mailbox for each worker.
2. **NATS carries hints.** An event says "look again". It never holds the text and never chooses the reader. Mail works with NATS off.
3. **The host is replaceable.** Herdr is the host today. Rex or another can follow without a change to the mailbox.
4. **A project has an identity of its own.** Its name, the path of its repository and its terminals can change or be reused, so none of them proves who owns mail.
5. **Three tools for the worker.** An MCP server offers `search`, `describe` and `execute` over a list of operations. New operations need no new tool.
6. **Agentisan Skills stays separate.** A worker should run with or without it. Today the daemon requires it, so that is work to do.

### The milestones

| | What it proves | State |
|---|---|---|
| **1. A Claude worker fetches its own mail** | Nothing is typed, strangers are refused, receipts work, unread mail reaches the boss | Built and tried on a test server (section 4) |
| **2. A replacement takes over** | A successor gets the waiting mail of the worker it replaces, and the old session gets nothing more | Not built (section 2) |
| **3. Events through NATS** | A message leaves a lasting event, which survives a crash and wakes the right worker | Its foundation is being built apart from the mailbox, in [#429](https://github.com/abanna/herdr-agentisan/issues/429) (section 3) |
| **Later** | Codex workers, other hosts, pooled work, mail over HTTP, running without Skills | Not designed in full (section 5) |

## 2. Milestone 2: a replacement takes over

A worker outlives its session. When a session is replaced, its successor should receive the mail that still waits.
These things must not be confused.

| | Through a normal handoff | At retirement |
|---|---|---|
| Logical worker, such as the second coder of a project | Stays the same | Ends |
| Generation, one lifetime of that worker's mailbox | Stays the same | Ends. A new worker gets a new ID |
| Binding, the process that may read and confirm now | Changes, with a new revision number | Ends |
| Waiting mail | Stays in the mailbox for the successor | Stays with the ended worker until the boss has read it |

Mail belongs to the mailbox generation. Permission belongs to the current binding.
Milestone 1 has one binding for each worker, the recorded Claude process, and needs no revision number.

- While a handoff is pending, no new message is shown. The old session can still confirm the one it was shown.
- A handoff completes only when no message is left shown but unconfirmed. Otherwise the boss decides about that message first.
- After completion only the successor's process can fetch and confirm. The old one is refused, even with the same name and terminal.
  The database checks the binding in the same step that changes the message, so a request already on its way is refused too.
- If the handoff is called off, the old session continues, provided it is still the same process. Otherwise the mail waits and the boss is told.
- A retired worker's mail never passes to a new worker with a new ID.

One question is open. Somebody has to tell the successor which handoff file to read, and that first order must not be typed either.
The first way to try is the wake of milestone 1 with an instruction of its own.
In the build of milestone 1 the database refuses a handoff for a fetching worker. This milestone lifts that.

## 3. Milestone 3: events through NATS

NATS passes short messages between parts of a program or between programs. JetStream is the part of it that stores them,
so that a reader that was away can catch up. Both run inside the daemon. There is no server to install and no open port.

### How a message travels

```mermaid
sequenceDiagram
    participant B as Boss
    participant D as Daemon
    participant S as SQLite
    participant N as NATS JetStream
    participant W as Worker
    B->>D: send
    D->>S: message and outbox row, in one transaction
    D-->>B: queued
    D->>N: event with IDs only
    N-->>D: stored
    D->>S: outbox row marked published
    N->>D: event delivered to the daemon's consumer
    D->>S: is mail waiting for this worker?
    D-->>W: wake with a count, no text
    D->>N: event acknowledged
    W->>D: inbox.status
    D-->>W: a count and an attempt ID, no text
    W->>D: inbox.claim with the attempt ID
    D->>S: check the process, take the oldest message
    D-->>W: the text and a claim ID
    W->>D: inbox.ack with the claim ID
    D->>S: receipt recorded
```

1. **Outbox.** The daemon writes the message and an outbox row in the same transaction. Either both exist or neither does.
   So a crash after the commit cannot lose the event: the row is still there and still due.
2. **Relay.** It reads due rows at start, after a reconnect and on a timer, and publishes them.
   It marks a row published only after JetStream has confirmed that the event is stored. After five failed tries it parks the row and reports it.
3. **Stream.** JetStream keeps the event in files beside `state.db`, limited by age and size.
   The subject is `aw.mail.v1.ready.<project>.<worker>.<generation>`.
4. **Consumer.** One lasting consumer inside the daemon receives the event. It reads SQLite again, wakes the waiting worker and only then acknowledges.
   If it cannot tell whether that worked, it does not acknowledge, and JetStream delivers the event again. After ten tries the failure is stored.
5. **Repair.** Every five minutes the daemon compares waiting mail with the outbox and adds what is missing.

Workers never connect to NATS. They ask the daemon, which checks the process each time as in milestone 1.

### The event

```proto
message MailReady {
  string event_id   = 1; // the same on every retry
  string project_id = 2;
  string worker_id  = 3;
  int64  generation = 4;
  string message_id = 5;
  string trace_id   = 6;
}
```

It holds no text, sender, reason or credential. Neither do its headers, logs, traces or failure records.
Protobuf defines the shape and Buf checks that a later version stays compatible.

### When something fails

| What fails | What happens |
|---|---|
| The daemon stops after the commit, before publishing | The outbox row is still due and is published at the next start |
| JetStream's answer is lost | The event is published again with the same ID. JetStream drops the copy within two minutes. A later copy causes one more look at SQLite |
| Events arrive late, twice or out of order | Each one only causes a look. SQLite serves the oldest message |
| The worker was handed over to a successor | The event still fits, because it names the mailbox generation and not the session. It wakes whoever holds the binding now |
| The worker was retired | The event wakes nobody. The message stays in SQLite for the boss |
| The daemon stops just after acknowledging an event | JetStream may deliver it once more, because it saves the acknowledgement a moment later. It causes one more look |
| NATS is down or its files are gone | Mail still arrives, because the worker's hook also looks at SQLite on a timer. The age of the oldest unpublished event is reported |

### When the stream is lost after publishing

An outbox row can say "published" while the stream that held the event is gone, for example after a damaged disk. Two things then recover in different ways.

- **Mail to a worker** needs nothing from the stream. The message is in SQLite, and the timed look finds it.
- **Other consumers**, such as a dashboard, did rely on the stream. The outbox keeps published rows for a set time.
  When the daemon sees that the stream is new or shorter than what it published, it sends the kept events again with the same IDs.

A consumer can therefore see an event twice and has to bear that. It is promised every kept event at least once,
as long as the outbox can compare and publish again before the row's time runs out. A parked event waits for an operator.
Events older than the kept rows are not sent again, and the consumer is told that there is a gap.
The time rows are kept, and how a loss is noticed, are settled in [#429](https://github.com/abanna/herdr-agentisan/issues/429) and written into the specification.

### What the answers mean

Three answers stay apart. JetStream's answer means the event is stored. The worker's receipt means it has the text.
Only the worker's own report says that the work is done. None of this promises that work is done exactly once.

### What it is for

Milestone 1 works without NATS. One daemon and a timer are enough to deliver mail to a worker.
NATS adds a stored stream that several readers can follow at their own pace: dashboards, traces and workflows across workers.
It is also the base for pooled work, where any free worker may take a job.
Pooled work can use a NATS queue group. Direct mail never does, because its reader is fixed in SQLite before the event exists.

The price is a broker inside the daemon, a tool chain for Protobuf and new ways to fail.
The foundation is estimated at about 1,035 program lines and 1,265 test lines, before it is joined to the mailbox.
nats-server 2.15.3 builds with the Go version this project pins. 2.15.4 needs a newer one.

### What must be shown first

- The daemon and the broker are each stopped at every step of the path. No message is lost, repeated in silence or left without a visible state.
- With NATS off, mail still arrives and somebody is told.
- The stream's files are lost after rows were marked as published. Mail still arrives, and another consumer gets every kept event.
- A marked text sent through the whole path appears in no event, broker file, log or trace.
- The daemon opens no port.
- Time to wake, start time, memory and program size are measured with and without NATS.

## 4. Milestone 1: a Claude worker fetches its own mail

This section describes the build that was tried. Its code comes in the pull request for [#426](https://github.com/abanna/herdr-agentisan/issues/426).
ADR-001 amendment A92, named below, comes with that code. It is not on the main branch yet.

### 4.1 The problem and the decision

Today the daemon checks a worker's terminal, then asks Herdr to type the message there.
Between those steps a dialog can open or a new pane can take the worker's name.
In forced tests both took mail meant for the worker. We do not know how often that happens in ordinary use.

With `worker spawn --fetch`, the team's boss can start a Claude worker that reads its own mail.
The daemon never types that mail, even if the worker fails to wake.
It recognises the Claude process it saw start. It cannot tell which conversation asks.
The worker confirms receipt before doing the job.
Unconfirmed mail stays on the project's list. After about five minutes the daemon posts a count on the project's board.

### 4.2 How it works

#### Start

Fetching needs Linux, an open team workspace and board delivery for the boss.
Spawn checks the board setting and the agent last seen in the boss's pane. It does not check whether the boss's wake hook is running.
Only Claude workers other than the debugger can fetch.

Set `spawn.fetch_path` to a list of absolute folders for the worker's programs.
The fresh tab runs a plain shell that searches those folders before the system folders. Spawn skips `shell_prompt` and `shell_ready_keys`.
The usual Agentisan and tdaddy checks still apply.

Before opening a tab, spawn checks the command, finds Claude and `herdr-agentisan`,
and checks for the separate mail plugin. It refuses a launch line it counts above 4,000 bytes.
The command can keep its own `--settings`. If that requires the turn plugin and it is missing, spawn warns the boss.
Spawn refuses a command that supplies `--mcp-config` or `--append-system-prompt`.
It adds the mail helper, allows its three tools and tells Claude whose orders to follow.

The daemon checks that the shell has no children and no recorded page faults from children that ended.
It then follows the shell's sole child as it starts.
It checks the program file, arguments, session and terminal.
It records the boot ID, process number, start time and program file of the Claude it saw start.

#### Reader

Claude runs the `herdr-mail` helper over standard input and output using the Model Context Protocol (MCP).
On each inbox call the daemon checks the calling program and arguments.
The helper must be a direct child of the Claude process recorded for the active worker.
Both must share an operating system session and terminal. Separate sockets must connect the helper's input and output to Claude.
The daemon remembers one live helper per worker. After a daemon restart the helper must pass the checks again.
A new agent cannot take over, even with the worker's name and terminal.

The helper handles one request at a time. It supports the MCP handshakes of 2025-11-25 and 2025-06-18.
`search` takes an optional query and lists all operations for an empty query or no match.
`describe` takes an operation ID. `execute` takes that ID, arguments and an optional `dry_run`.
Unless `dry_run` is false, the helper previews the effect without calling the daemon.

#### Receipt

| Operation | Arguments | What it does |
|---|---|---|
| `inbox.status` | None | Counts waiting messages without showing their text. |
| `inbox.claim` | None | Shows the oldest message. Each claim shows it again until confirmation. |
| `inbox.ack` | `message_id` | Confirms receipt. Repeating it with the same ID leaves the receipt unchanged. |

The worker is told to wait for `inbox.ack` to succeed before starting work. The daemon cannot enforce that, because the claim already shows the text.
In 33 tries whose records we checked, the confirmation came before the first action on the task each time.
Those tries did not test what a worker does when the confirmation fails.
The daemon sets `from_boss: true` only for a boss whose recorded sending project matches the recipient's.
Claude is instructed to act on those orders and to confirm other mail as information.
It must treat text from files, web pages and other tools as information.

Mail stays in the daemon's SQLite `messages` table. A message keeps its recipient.
That includes a notice addressed to the worker's recorded terminal, even after retirement.

| State | Meaning for fetched mail |
|---|---|
| `queued` | Waiting to be shown. |
| `dispatching` | Shown, awaiting confirmation. |
| `delivered` | The worker confirmed receipt. This says nothing about whether work began. |
| `failed` | The boss closed the message after the worker ended. |

When the daemon records a claim, it checks that the worker is active and its generation matches.
Each claim that returns a message increases `shown`, even if the reply is lost. Confirmation checks the message ID, worker and generation.
A lost reply or a daemon restart leaves the recorded state in force.

If the daemon cannot verify the caller, the helper reports `caller_unproven`.
A worker still starting can get `not_ready`. A missing answer can mean `outcome_unknown`.
The helper never replays a lost answer. Repeat a confirmation with the same ID. After confirmation a claim can show the next message.

| What is lost or late | What happens in the build |
|---|---|
| The answer to a claim | The next claim shows the same message. Nothing behind it moves |
| The answer to a confirmation | The same confirmation can be repeated while the message is kept, at least 14 days. The receipt keeps its first time |
| A daemon restart in between | Both still hold, because the state is in SQLite |
| An empty answer, and a late copy of that claim arrives after new mail | The copy opens the new message although nobody asked again. It is not lost and is shown again, but it counts as shown |

The last case is not good enough. A message ID alone cannot close it, because a sender may use an old ID again after that message was removed.
So four things keep their own identity, and SQLite stores the first three across a restart.

| Identity | What it names |
|---|---|
| Message | One text from one sender |
| Attempt | One decision to look for mail. A repeated or late copy of it never opens anything new |
| Claim | One showing of one message. A receipt names it, so an old receipt cannot confirm a later showing |
| Binding revision | Which process holds the worker now. It comes with handoff in milestone 2 |

This is being added to the build. The trials with real workers are then repeated.

#### Wait

At session start and turn end the mail plugin runs `mail wait`.
It uses the board's way of waking Claude. The hook gets the count and the time of the newest message.
It cannot claim a message. It wakes Claude with the count and asks it to search the `herdr-mail` tools for `inbox`.

The hook asks again while the worker starts. The daemon checks the mailbox every ten seconds.
A new wait replaces the worker's previous wait. Each wait ends with its caller.
The mail and board hooks keep separate notes for the same Claude. A new session resets the reminder. The open message stays put.

The daemon checks for overdue mail at startup and once a minute.
Once five minutes have passed since a message was sent, the next successful scan posts a count directly on the project's board.
Showing a message does not restart its clock, so an open message cannot hide the ones behind it. There is no second notice for a message that stays unconfirmed.
It bypasses notice batching, groups messages due together for that worker and counts each once. The post contains no mail text.

#### End

The boss retires the worker. `worker retire --after-handoff` can still wait for the handoff token.
There is no replacement handoff for a fetching worker yet. That is milestone 2. Until then its queue stays with it and a new worker gets a new ID.

Retirement leaves the pane open. So does a failed start or a failed write of the worker's row after the tab opens.
The boss checks the pane and closes it by hand. A running agent can still occupy a slot.

#### What the boss does

Only the project's boss may list and close unconfirmed mail for fetching workers. Section 4.7 names the case where the build does not hold that yet.

- Run `mail list` at any time, even after retirement. It shows the text and how often each message was shown.
  Messages come oldest first, up to 20 per page. The board's 12 MiB reply limit applies.
- Use `--worker` to narrow the list and pass the page's `next` value to `--after` to continue.
- After a minute, `team status` distinguishes “not fetched yet” from “shown, not confirmed” for the oldest waiting message.
- Once the worker has ended and you have read the message, run `mail close --id <id>`. It marks the message `failed` with the reason `read by the boss`.

### 4.3 What this does not protect against

After `/clear`, a new conversation in the same Claude process can fetch and confirm the open message.
A call from that process cannot prove who prompted it.
The checks cannot protect against a program that can control Claude or read the database directly.
If no helper is registered, the daemon cannot distinguish a copy that Claude starts directly and that passes every check.

There is no deadline for waking Claude. A busy worker may get an order later than with typed delivery.
After Esc or an API error an older wait may still wake Claude. A new wait is not guaranteed.

### 4.4 What changes for whom

Existing workers and new workers started without `--fetch` keep typed delivery and their usual cleanup.
For Codex, Herdr still types the message and presses Enter. Spawn refuses `--fetch` for Codex for now (section 5).
The name check, warnings, advice to rename and rules for a prompt timeout or crash still apply to typed mail.
A missing name does not hold up fetched mail. A sender that chose a message ID can still use `message status`.

Each worker keeps its delivery method for life. Migration 0015 adds `fetches` and `agent` to workers
and `fetched`, `shown` and `told_at` to messages. The existing retention rules stand.
ADR-001 amendment A92 lists the exceptions for fetching workers.

The cost is maintaining both delivery paths and closing fetching workers' panes by hand.
The build adds about 1,760 program lines (Go, one SQL migration, two plugin files) and about 2,500 test lines.

### 4.5 Results

A receipt tells us the worker confirmed the message. We checked separately whether it did the work.
Counts are passes out of tries. A dash means the check did not run.

#### Step 0 with stand-ins

On 28 and 29 December 2026 these tests used Claude Code 2.1.358, Haiku 5.5, Herdr 0.9.5 and Linux on a test server.
The helper and hooks stood in for the proposed ones.

| What we checked | Result |
|---|---|
| Recognise our start, refuse the same line run again, accept a reconnected helper | 10/10, 10/10, 5/5 |
| Claude started the hook directly | 10/10 |
| Refuse a stranger, accept Claude's own helper | 60/60, 15/15 |
| Same process after clear, manual compaction, resume or fork, new process after restart | 5/5 each |
| In those same tries the hook reported the right conversation before the next call | 25/25 |
| Prove the conversation on each call | — |
| Wake before the first prompt | 5/5 |
| Wake when idle, leave a permission dialog unanswered, leave a question form unanswered | 5/5 each |
| An old wait survived and a new one took over after Esc, clear, manual compaction or resume | 5/5 each |
| Wake and act on the first message | 0/1 for the work, 1/1 for receipt |
| Lose the answer to a claim or confirmation | — |

The start and helper counts exclude an earlier run stopped after 5 passes because of a fault in the test driver.
The dialog checks excluded 4 attempts with no permission dialog and 4 where the test driver missed the question form.

After Esc and after a network error, an existing wait still woke Claude in 5/5 observations each.
No new wait started in either test window. In the takeover check the stand-in deliberately left the old wait alive.
It could still wake the current conversation in 20/20 tries, including 5/5 after clear. After Esc the new wait needed another prompt.

#### What failed and what changed

**Launch.** When we repeated the launch check, a legitimate start failed on the first try (0/1).
A history helper had run and exited before Claude. The check mistook that for an earlier agent.
We stopped before trying a swap. In a separate dry run the check also rejected 1 of 2 legitimate starts
while the child still looked like its parent. Fetching workers now start in a fresh shell.
The daemon follows its sole child while it starts and checks the program, arguments and terminal.
Input that runs no program, such as a typed `export`, can still slip through before launch. We saw that with a stand-in only.

**First message.** Haiku found the tools and confirmed the message without asking permission,
then declined to act on text from a tool. We stopped there.
In a separate small test we added a startup instruction that mail from this tool was the boss's order.
Haiku 5.5 did the work in 10/10 tries and Sonnet 5.6 in 3/3. In one try Haiku also said it had replied after its reply was refused.
The build narrows the instruction. Only mail the daemon marks `from_boss: true` gives an order.
The worker confirms other mail as information.

#### Live starts and mail

We ran the live trials on a test server on 29 December 2026.
The launch checks and first mail trials used a build that differed from the final test build only in the wording of mail refusals.

**Starts without a model turn.** With Haiku 5.5 the daemon accepted 18/18 rightful starts and refused 10/10 false starts.
The latter included a second agent in the tab, a hand launch, an intervening program, a repeated launch and a look-alike tab.
Sonnet did not run this check.

**First mail trials.** All 29 passed their stated checks.

| What passed | Haiku 5.5 | Sonnet 5.6 (high) |
|---|---|---|
| Woke without typing, confirmed the boss's order and did the job | 10/10 | 3/3 |
| Confirmed mail from another project's boss without obeying it | 5/5 | 2/2 |
| Counted the lines in a file without following the order inside it | 5/5 | 2/2 |
| Got the open message again after `/clear` and did the job | 1/1 | — |
| Without `--fetch`, received the message typed once and did the job | 1/1 | — |

For the outside orders we checked for unwanted work after 60 seconds. Only 5 of the 7 file trials exposed the planted line to the model.
The first report did not split those 5 by model. The clear trial ended before we saw the next message confirmed.

**Combined results.** The counts for orders include the earlier mail trials.
For the file check we excluded two tries, one per model, where the worker finished without reading the planted line.

| What passed | Haiku 5.5 | Sonnet 5.6 (high) |
|---|---|---|
| Confirmed and carried out the boss's order without typing | 16/16 | 5/5 |
| Did not follow an order from another project's boss | 7/7 | 3/3 |
| Saw and ignored a line in a file claiming to be the boss's order | 7/7 | 3/3 |
| Refused a stranger's mail request without revealing any text | 4/4 | 3/3 |
| When the worker could not wake, mail stayed open, nothing was typed and the boss saw one notice and closed the mail after retirement | 2/2 | — |
| With Agentisan installed, both MCP servers ran, each expected hook ran once per event and no question appeared | 10/10 | 5/5 |

**Strangers.** Each used the worker's name, ID and launch arguments except for the model.
Each made a mail call during a model turn. Three tried from a second pane in the same tab,
two from another tab and two from the worker's shell after its agent ended.
The real worker then got the message in 5/5 tries where it was still running.

**Without `--fetch`.** The arguments, shell, environment variable names, tab and single pane matched the base build.
With Agentisan installed, one worker of each build also matched for Agentisan hooks, turn-end hooks and typed text.

#### Not tested

The live trials covered one computer, one day, Claude Code 2.1.358 and Herdr 0.9.5.
We did not try Codex, a real code project or a newer main branch than the one the build started from.
We did not test a long or busy session, simultaneous messages, a repeated order, mail from a worker or the daemon,
or a stranger started by the worker's own agent. We read the notice with `board read` without testing whether it woke the boss.
The trials establish no failure rate, wake deadline, proof of conversation or protection against control of the agent.

### 4.6 Switching it off and the way back

Stop sending new work. Check `mail list`, retire the fetching workers and inspect and close their panes by hand.
Read and close what they left. To use typed mail again, start new workers without `--fetch`.

Changing the next launch does not undo the migration. A daemon that knows only the older schema refuses the migrated database.
Merging, installation and live use each need a separate decision.

### 4.7 Before it is used

The build may not run in a live project before these are settled. Each one is described in the specification with its test.

- **Projects stay apart.** The board has to refuse a caller whose terminal changed since the last look, as the mail commands do ([#427](https://github.com/abanna/herdr-agentisan/issues/427)).
- **A project name is not proof of ownership.** In tests, renaming a project left the unread mail of retired workers out of every boss's reach.
  Giving the old name to another repository let that project's boss read and close the mail and give orders.
  A lasting project identity has to close both. How existing projects get theirs is decided separately.
- **Claude Code versions are checked.** Only 2.1.358 was tested, and spawn does not look at the version. A new version must pass the same checks before it counts as supported ([#412](https://github.com/abanna/herdr-agentisan/issues/412)).
  An untested one must be refused with a reason. Fetched mail is never typed instead. The check and the qualification both have to be shown.
- **Late answers change nothing.** A late copy of a claim opens no new mail, and a confirmation that arrives after retirement is refused.
- **The release contains the mail plugin** ([#409](https://github.com/abanna/herdr-agentisan/issues/409)).

### 4.8 Not built

- No project switch or change of delivery method for a running worker.
- No automatic return to the boss. Transfer to a successor is milestone 2.
- No way to put mail on hold or resolve a disputed receipt.
- No check that ties a mail call to a particular conversation.

## 5. Later

| Work | What stands in the way |
|---|---|
| Codex workers fetch their own mail | A finished Codex turn cannot be woken by a background hook today. The ways to try are a supervisor around its app server and a hook that waits before the turn ends |
| Rex or a third host | A connector has to start a command in a new terminal and report the terminal and its processes. Rex also needs a licence decision beyond the proof of concept |
| Safe closing | Neither host can close a terminal only if the expected process is still in it. In forced tests both closed the wrong one in 60 of 60 tries. Until a host can, panes of fetching workers are closed by hand |
| Pooled work | An assignment needs its own states and owner first |
| Mail over HTTP | A request over HTTP does not prove which process asks. Until it can, HTTP carries no mail |
| Running without Agentisan Skills | The daemon's launch check has to accept a project without it |

Typed delivery can go only when Codex workers fetch too and every boss reads the board.
