# ADR-002 — Workers fetch their own mail

**Status** Proposed. A build has been tried on a test server.

## 1. The problem and the decision

Today the daemon checks a worker's terminal, then asks Herdr to type the message there.
Between those steps a dialog can open or a new pane can take the worker's name.
In forced tests both took mail meant for the worker. We do not know how often that happens in ordinary use.

With `worker spawn --fetch`, the team's boss can start a Claude worker that reads its own mail.
The daemon never types that mail, even if the worker fails to wake.
It recognises the Claude process it saw start. It cannot tell which conversation asks.
The worker confirms receipt before doing the job.
Unconfirmed mail stays on the project's list. After about five minutes the daemon posts a count on the project's board.

## 2. How it works

### Start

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

### Reader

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

### Receipt

| Operation | Arguments | What it does |
|---|---|---|
| `inbox.status` | None | Counts waiting messages without showing their text. |
| `inbox.claim` | None | Shows the oldest message. Each claim shows it again until confirmation. |
| `inbox.ack` | `message_id` | Confirms receipt. Repeating it with the same ID leaves the receipt unchanged. |

The worker should wait for `inbox.ack` to succeed before starting work.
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

### Wait

At session start and turn end the mail plugin runs `mail wait`.
It uses the board's way of waking Claude. The hook gets the count and the time of the newest message.
It cannot claim a message. It wakes Claude with the count and asks it to search the `herdr-mail` tools for `inbox`.

The hook asks again while the worker starts. The daemon checks the mailbox every ten seconds.
A new wait replaces the worker's previous wait. Each wait ends with its caller.
The mail and board hooks keep separate notes for the same Claude. A new session resets the reminder. The open message stays put.

The daemon checks for overdue mail at startup and once a minute.
Once a message has waited five minutes, the next successful scan posts a count directly on the project's board.
It bypasses notice batching, groups messages due together for that worker and counts each once. The post contains no mail text.

### End

The boss retires the worker. `worker retire --after-handoff` can still wait for the handoff token.
There is no replacement handoff for a fetching worker. Its queue stays with it. A new worker gets a new ID.

Retirement leaves the pane open. So does a failed start or a failed write of the worker's row after the tab opens.
The boss checks the pane and closes it by hand. A running agent can still occupy a slot.

### What the boss does

Only the project's boss can list and close unconfirmed mail for fetching workers.

- Run `mail list` at any time, even after retirement. It shows the text and how often each message was shown.
  Messages come oldest first, up to 20 per page. The board's 12 MiB reply limit applies.
- Use `--worker` to narrow the list and pass the page's `next` value to `--after` to continue.
- After a minute, `team status` distinguishes “not fetched yet” from “shown, not confirmed” for the oldest waiting message.
- Once the worker has ended and you have read the message, run `mail close --id <id>`. It marks the message `failed` with the reason `read by the boss`.

## 3. What this does not protect against

After `/clear`, a new conversation in the same Claude process can fetch and confirm the open message.
A call from that process cannot prove who prompted it.
The checks cannot protect against a program that can control Claude or read the database directly.
If no helper is registered, the daemon cannot distinguish a copy that Claude starts directly and that passes every check.

There is no deadline for waking Claude. A busy worker may get an order later than with typed delivery.
After Esc or an API error an older wait may still wake Claude. A new wait is not guaranteed.

## 4. What changes for whom

Existing workers and new workers started without `--fetch` keep typed delivery and their usual cleanup.
For Codex, Herdr still types the message and presses Enter. Spawn refuses `--fetch` for Codex.
The name check, warnings, advice to rename and rules for a prompt timeout or crash still apply to typed mail.
A missing name does not hold up fetched mail. A sender that chose a message ID can still use `message status`.

Each worker keeps its delivery method for life. Migration 0015 adds `fetches` and `agent` to workers
and `fetched`, `shown` and `told_at` to messages. The existing retention rules stand.
ADR-001 amendment A92 lists the exceptions for fetching workers.

The cost is maintaining both delivery paths and closing fetching workers' panes by hand.
The build adds about 1,760 program lines (Go, one SQL migration, two plugin files) and about 2,500 test lines.

## 5. Results

A receipt tells us the worker confirmed the message. We checked separately whether it did the work.
Counts are passes out of tries. A dash means the check did not run.

### Step 0 with stand-ins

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

### What failed and what changed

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

### Live starts and mail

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

### Not tested

The live trials covered one computer, one day, Claude Code 2.1.358 and Herdr 0.9.5.
We did not try Codex, a real code project or a newer main branch than the one the build started from.
We did not test a long or busy session, simultaneous messages, a repeated order, mail from a worker or the daemon,
or a stranger started by the worker's own agent. We read the notice with `board read` without testing whether it woke the boss.
The trials establish no failure rate, wake deadline, proof of conversation or protection against control of the agent.

## 6. Switching it off and the way back

Stop sending new work. Check `mail list`, retire the fetching workers and inspect and close their panes by hand.
Read and close what they left. To use typed mail again, start new workers without `--fetch`.

Changing the next launch does not undo the migration. A daemon that knows only the older schema refuses the migrated database.
Merging, installation and live use each need a separate decision.

## 7. Not built

- No project switch or change of delivery method for a running worker.
- No automatic return to the boss or transfer to a successor.
- No way to put mail on hold or resolve a disputed receipt.
- No check that ties a mail call to a particular conversation.
