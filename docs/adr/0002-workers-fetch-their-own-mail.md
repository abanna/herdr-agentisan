# ADR-002 (proposed): Workers fetch their own mail

## Status and metadata

| Field | Value |
|---|---|
| Title | ADR-002: Workers fetch their own mail |
| Status | Proposed. Accepted by the owner as a proposal on 28 December 2026; nothing is built. |
| Target location | `docs/adr/0002-workers-fetch-their-own-mail.md` in herdr-agentisan |
| Decider | The owner |
| Changes | Single clauses of ADR-001 and its amendments, listed in 1.11. Everything else in ADR-001 stays |

## The first page
**The problem.** Today the daemon types a message into a worker's terminal. It looks first, then types. Between the two, a shell, a dialog or another session can take the worker's place, and the text goes there. In forced tests with stand-ins this went wrong on both terminal hosts.

**The one rule that changes.** *For a worker that fetches, a message is never sent to a terminal. It stays in the daemon's database until the worker's own agent process asks for it, and the daemon decides, on every request, whether that process may have it.* A wake-up carries no text and gives no right to read.

**What is decided** (28 December 2026). The rule is accepted as a proposal, and nothing is built. The two deciding live checks, rows 1 and 3 of **step 0**, ran first and passed: 100 of 100 tries (4.2). Step 0 as planned is about 295 tries, most with real Claude sessions, and throwaway stand-ins, before any code of ours. The other rows have not run. The rest is described here, and asked again with the results.

**The open points about proof.** The design would have stopped if step 0 could not tie the Claude we see to the start we asked for, or could not tell its mail helper from a copy. In the tries of 4.2 it could do both. That is shown with stand-ins, not with our daemon. And nothing today proves which *conversation* asks: after `/clear`, a fork or a resume in the same process, the daemon cannot know it if the hook's report is lost. We lean to starting with the process, which is still this worker's own agent.

**The smallest milestone, later.** One real Claude worker, started by `worker spawn`, is woken, finds the mail tool by itself, fetches one message, and confirms it. A second worker and a stranger in the same pane get nothing. A lost reply is repeated safely. A replaced worker's mail goes back to the boss. It is built inside today's daemon and database, for newly started Claude workers, switched on per project. NATS, which passes short "look again" notes between programs, comes later; mail works without it.

**What it costs, and what else is not proven.** Nobody has yet seen a real *worker* woken this way, only an idle *boss*. After Esc or an API error there is no guaranteed wake until a person writes to the session. An urgent order can arrive later than today. If the project's boss cannot receive board mail, returned mail and our notices are held and shown in `team status` and `mail list`. Panes of ended workers are closed by hand, and one whose agent still runs keeps its seat.

**Four questions, in short**

| Question | Answer | Where |
|---|---|---|
| How does an idle worker notice a message, and what happens if it doesn't? | The kind of hook that wakes Claude bosses, looking at the worker's own mail. If it fails, the message stays queued, is never typed, and the boss gets one notice after about 5 minutes. | 1.8 |
| How does a worker prove who it is, so a stranger with its name can't take its messages? | The daemon remembers the exact agent process it started, and hands mail only to the one helper program that process runs for it. A name, a pane or an ID counts for nothing. | 1.5 |
| What works for Codex workers, and what stays typed? | Codex workers, workers already running, workers whose command brings its own `--settings` or `--mcp-config`, and bosses set to `typed` stay typed. Before each typed worker prompt, #401 checks the name and terminal. A finished Codex turn cannot be woken by a background hook today. | 1.8, 3.5 |
| The exact size, and which code can we delete, #388 included? | Estimate, not exact: 2,100 to 3,650 program lines for the first milestone, file by file in 3.3. **It deletes nothing today**, #388 included, because typed delivery still serves everyone else. | 3.3, 3.5 |

A requirement of this design: start from how Claude bosses read the board, and do not build a second way. This plan reuses the hook, the proof by the kernel, and "show first, mark after". It adds one reader per message, a claim with an ID, and a refusal after a change of process.

**How to read the marks.** FACT: we opened the source at the commit named; for Agentisan Skills and the earlier private Go project no commit, path or line is given. DOC: a primary document says so. REPORTED: somebody's test or reading, not reopened here. PICK: our recommendation. OPEN: unverified assumption. Everything under a heading that says "proposed" is PICK unless marked otherwise.

## Part 1. Proposed ADR

"aworkforce" below means the Go CLI and daemon that today is herdr-agentisan. It keeps its whole remit: teams, worker identity, roles, lifecycle, routing, scheduling, assignments, mailboxes, handoffs, context and rotation, workflows across workers, dashboards, notices and traces. This ADR decides only the slice that direct mail needs. Renaming the repository or the binary is not part of it.

### 1.1 Sources inspected

| Short | Source | Commit or version |
|---|---|---|
| HA | herdr-agentisan | `a1b18b41f40b8c881da4ec97d45a6dd004a63a99`, 28 Dec 2026 |
| HA `97d886c` | herdr-agentisan with #401 merged; cited where it says so | `97d886c82665789671c6712ed16aa6273900f56c`, 28 Dec 2026 |
| HA `e66640c` | herdr-agentisan with #405 merged, for `WaitingMail` and `team status` | `e66640c5756f9e1a5871ea85ef86979511514713`, 28 Dec 2026 |
| AS | Agentisan Skills | read 28 Dec 2026 |
| — | an earlier private Go project | not given |
| Tests | forced tests of 27 December 2026: two reports and a check of Rex's own calls | Rex 1.1.0-preview.4, Herdr 0.9.5, HA client at `51babcf` |
| Web | MCP 2026-07-28, Go MCP SDK v1.9.1, Claude Code docs, nats-server v2.15.3 and v2.15.4, unix(7) | read 28 Dec 2026 |

Axx means HA `docs/adr/0001/Axx.md`. ADR-001 means HA `docs/adr/0001-boss-led-workflow-plugin.md`.

**Six facts that change the picture**

| | Fact | Mark |
|---|---|---|
| 1 | No shipped command can *start* a worker handoff. `BeginHandoff` has test callers only (HA `internal/store/handoffs.go:81`; a CLI test pins that `--replaces` is absent, `internal/cli/workforce_test.go:116`). The first milestone therefore replaces a worker by retire and spawn, and proves handoff in tests. The command is the second milestone. | FACT |
| 2 | The current MCP revision has no sessions and no handshake, and a server must not take a connection or process as a stand-in for a conversation ([changelog](https://modelcontextprotocol.io/specification/2026-07-28/changelog), [basic](https://modelcontextprotocol.io/specification/2026-07-28/basic)). Our reader is a process and never stands for a conversation (1.5). A server also *should not* require the same process for related calls; our one known helper departs from that on purpose, for mail only. | DOC |
| 3 | The newest NATS server, v2.15.4, needs Go 1.27 ([go.mod](https://github.com/nats-io/nats-server/blob/v2.15.4/go.mod)); v2.15.3 asks for Go 1.26 ([go.mod](https://github.com/nats-io/nats-server/blob/v2.15.3/go.mod)). HA says `go 1.26.7` with toolchain 1.26.12 (`go.mod:3,5`). That v2.15.3 builds and runs with ours is untried. | FACT / OPEN |
| 4 | No code is copied from the earlier private Go project; only its ideas are used. | PICK |
| 5 | Claude Code can start work on an MCP event, but only as a public beta behind a flag and several conditions ([docs](https://code.claude.com/docs/en/mcp#subscribe-to-events-from-an-mcp-server)). The hook of A90 is the documented wake. | DOC |
| 6 | Today's caller proof matches the user and exactly one pane, and refuses the dashboard. It accepts any process that runs in that pane, a shell after the agent ended included (HA `internal/daemon/workforce.go:446-472`, `internal/report/lineage.go:159-181`). It is not enough for reading mail. | FACT |

### 1.2 What the forced tests prove
REPORTED. Every change was forced after a "ready" look, and the original call was then made anyway. 20 trials per case, stand-in programs, no real agent, no daemon of ours.

| Forced change before the write | Rex: wrong receiver | Herdr: wrong receiver |
|---|---|---|
| Program replaced itself with a shell | 20/20 | 0/20, refused |
| Child shell in front | 20/20 | 0/20, refused |
| Plain approval dialog | 20/20 | **20/20** |
| Program (Herdr: and pane) gone | 0/20 | 0/20 |
| New block or pane with the same name | 0/20 | **20/20** |
| New server on the same socket, restore off | 0/20 | 0/20, stopped by our own socket check |
| **Writes** | **60/120** | **40/120** |
| Close after a change, three kinds | 60/60 closed anyway | 60/60 closed anyway |

- **Proven:** a look followed by a write can deliver to, or close, the wrong receiver on both hosts; a look at processes cannot see a dialog.
- **Not proven:** any rate in real work, that one host is safer, or anything about Herdr after a restart that restores panes. The two columns address the target differently. 20 of Herdr's 40 come from *our* choice to prompt by worker name (A30:10). Fetching was never put through these cases, and no real handoff was tested.
- **Beside the counts:** with restore on, a clean Rex restart left the old IDs pointing at a new shell, and that shell *ran* the old input. In the interrupted exchange a reply was thrown away on purpose; no server was crashed. The restore-on check is a separate one with no trial count, and is not part of the 120. That the server ignored unknown guard fields was seen through Rex's command line only; the report cannot tell whether the command line or the server dropped them (REPORTED).
- **Consequence:** raw terminal delivery stays stopped for the pilot. No better check repairs it, because the check and the write remain two steps.

### 1.3 The changed design rule
It is the sentence in italics on the first page. Before, the daemon pushed into a pane that it found by a name; after, the agent process asks and the daemon answers. M1 to M14 say what that takes.

### 1.4 Decisions
All proposed.

- **M1. One daemon, one database, one mailbox.** Worker mail stays in the `messages` table of the existing `state.db`. A new repository would mean a second store, and two stores cannot exclude each other at one claim.
- **M2. How a worker gets mail is fixed for its life:** `typed` (default) or `pull`, set at spawn from a project setting. A running worker is never converted.
- **M3. A project hold is something else:** a stored switch, read in every claim. It stops new texts for workers that run already. Receipts stay possible (4.3).
- **M4. The message itself is marked "never typed"** when it is queued for a worker that fetches. The mark stays when it returns to the boss. A notice about it is written with the mark and the project from the start. A marked message never enters the checks that belong to typing (2.5). It belongs to its project: it goes to that project's board only, or it is held and shown (2.5).
- **M5. The daemon owns identity.** It stamps recipient, generation, binding revision and claim ID on all mail that is fetched. No inbox operation takes a recipient. The later `message.send` names one, as sending must.
- **M6. The reader is one process,** the agent the daemon started, asking through one helper the daemon knows. Every request proves both again (1.5). No session, connection or token is remembered as proof.
- **M7. Claim, then receipt.** One active claim per worker, with its own ID. After its commit a claim never goes back by itself. A receipt means "the text is in my conversation". It never means "the work is done".
- **M8. No cutover over an unresolved claim** (1.7), **and nothing waits in silence** (1.8).
- **M9. Three MCP tools,** `search`, `describe`, `execute`, over one operation registry in the daemon. The pilot has three operations: `inbox.status`, `inbox.claim`, `inbox.ack`. No gRPC service is needed.
- **M10. The pilot transport is stdio:** a thin helper that Claude starts and that dials the daemon's Unix socket afresh for each call. Streamable HTTP comes second, and carries no mail until it can prove each request (2.4).
- **M11. The wake is a Claude hook** that waits at the daemon. SQLite is read again on a timer, so a lost wake is found.
- **M12. SQLite decides, NATS only carries hints.** A transactional outbox feeds an embedded JetStream in the third milestone of the pilot. Mail must work with the broker off (1.9). That it comes third is what we lean to (Part 5).
- **M13. The daemon closes no pilot pane by itself,** whatever happened to the worker in it, **and no pane that might be one** (2.2).
- **M14. aworkforce does not need Agentisan Skills.** Today it does: every profile is refused unless the bundle is installed in the repository (HA `internal/settings/load.go:128`, `resolve.go:368-380`, FACT). That follows from ADR-001 D11, D12 and I8, and this ADR replaces those clauses. The change is a work package of its own (3.2, package 7). Milestone 1 does not need it, because the pilot's workers have the bundle. That is a named gap, not a solved point. Skills itself is not changed.

### 1.5 Who may read and acknowledge mail
**The words, kept apart**

| Term | Meaning | Who sets it | Changes when |
|---|---|---|---|
| Logical worker | The lasting role, such as the second coder of a project | Daemon, at spawn | never |
| Generation | One employment of that ID. Queued mail belongs to it | Daemon, in the bind transaction | the ID is bound again after its end; **not** at handoff |
| Agent process | The exact Claude process the daemon started: boot, PID, start time, program file | Daemon, seen in the pane it opened | every replacement or restart |
| Helper | The one MCP program that agent process runs for mail | Daemon, at its first call | it ends and is started again |
| Provider session | Claude's conversation ID | Claude's hook reports it | `/clear`, a fork, resume of another conversation |
| Binding revision | A counter over agent process and reported session | Daemon | either of them changes |
| Terminal | Where the agent is shown | Host | live handoff of the host, new pane. **Never proves anything** |
| Mailbox | All waiting messages of one worker at one generation | Database | with the generation |
| Message | One text from one sender, with its own ID | Sender or daemon | never |
| Claim | One attempt to hand one message to one binding revision | Daemon | each new attempt |
| Assignment | The work a message may ask for | Boss | outside the mailbox |

FACT: the row today holds terminal, shell and generation, and no agent process, provider session or revision (HA `internal/store/workers.go:24-57`). FACT: a completed handoff changes pane and terminal and keeps the generation (`internal/store/handoffs.go:193-194`). FACT: ID reuse advances the generation in the store (HA `internal/store/workers.go:211-228`). Spawn is narrower: it never reuses a lost ID and reserves an ended one for 24 hours (A80:6-10). The owner has since decided that worker IDs never come back (#233, merged as #397 after the commit read here). The design holds in each case: the generation check stays and is tested.

**How a binding begins**
1. Spawn opens the pane, notes its terminal and its shell, and has Herdr start Claude there, as today. The arguments hold our MCP configuration, and in it a launch ID made for this one start. Herdr types this launch command into the new shell (A23:15). It holds no mail.
2. The daemon looks into that terminal. It accepts one process only: a child of that shell, started after the request, running Claude's program file, with exactly the arguments the daemon sent. If there is none, or more than one, the spawn fails and nothing is bound. **Not enough yet:** Herdr answers before it knows the process (HA `internal/herdr/workforce.go:172-188, 205-227`, FACT). If the Claude we asked for ended at once and somebody ran the same line again, the second one would fit. Step 0, row 1, found a sign that ties the process to our start: the shell's count of page faults from children that have ended (4.2). Right after a start the argument list can still read empty. That means "not yet", not "wrong": the daemon looks again until its time is up, and binds nothing if the list stays empty.
3. It stores the launch record: the machine's boot ID, the Herdr server, the terminal, the shell, and the agent's PID, start time and program file. The file is kept as device and inode, because an update can put another file at the same path. The boot ID is needed because start times count from the boot (HA `internal/report/lineage.go:36-43`, FACT). The binding revision becomes 1. If the daemon stops before this is stored, the spawn has failed; the record is never made up afterwards from arguments that match.
4. The helper calls the daemon as soon as Claude starts it, before the first turn. Hook and helper are the same program under the same parent; the arguments the kernel shows and a registration call that only the helper makes tell those two apart. While a stored helper lives, no second one is accepted. **An empty place is the weak spot,** before the first registration and after the helper ended: a copy that took over the process of a tool shell has the same parent, program and arguments. The kernel must show that Claude holds the other ends of the helper’s standard input and output. With the place empty, only those connections and Claude’s kernel session and terminal distinguished the helper from the copy (4.2). The daemon must check both. Until a helper is stored, nobody reads.
5. A handoff's successor is recognised in the same way, but bound only in the commit that completes the handoff.
6. Nobody can ask to be bound. A Claude started by hand, by a resume, after an update or by Herdr's own agent resume is a new process and gets nothing. Its worker's mail is held and the boss is told. In the pilot the way out is to retire the worker and spawn a new one.

The launch ID is no secret and grants nothing; what counts is the whole record. There is a precedent: the boss shift finds its Claude by the session ID in the arguments, then holds on to terminal, PID and start time (HA `internal/bossshift/model.go:60-123`, FACT). We do not use `--session-id` here because A71:134 decided that spawn passes none.

**What each request must pass.** The daemon does this for every call, also after a reconnect and after its own restart. It relies on nothing the caller says.

1. The kernel names the process that connected (`SO_PEERCRED`, HA `internal/daemon/peer_linux.go:14-31`, FACT). It runs as the daemon's user, and the daemon can see its PID.
2. That process is the stored helper: same PID and start time, our program file, and its parent is the stored agent.
3. The stored agent still has the same boot, PID, start time and program file.
4. It runs in the terminal bound to the row, by today's lineage check. After a daemon start this waits for the first reconcile, as the workforce commands do (`internal/daemon/bind.go:69-89`, FACT).
5. In one SQLite transaction: the row is live, set to `pull` and not lost; generation and binding revision are those of steps 2 to 4; and, for a text, the project is not on hold. A *new* claim also needs a worker past starting, no pending handoff, no active claim, and the current key (1.9).
6. After the commit and before the first byte of the text, steps 2 and 3 once more. If they fail, no text is sent, and the claim becomes *uncertain*. It does not go back to the queue.

**The wake hook has less.** It is another child of the agent and never the stored helper. The daemon answers it with a count and nothing else, and refuses every inbox operation from it.

**Today's weaker paths, none of which may lead to a mailbox** (FACT, HA `internal/`): the command line finds its own pane by its process ancestry, refuses under a shared Codex server (A64), and without a pane believes the environment variable `HERDR_AGENTISAN_WORKER` (`workforce/workforce.go:242-285`, `send.go:292-301`). Only a send with a chosen ID, and the status of a message, are proven by the daemon itself (`send.go:154-162`). `handoff ack` believes the pane it is told (`workforce/ack.go:65-111`). The board places its reader by pane, and a sole pane in the boss's place needs no name (A60:22-23). They stay for what they do now.

| Case | What stops it |
|---|---|
| A stranger with the worker's name | names are not read |
| A user process in another pane, or a sibling in the same pane | step 2: it is not the stored helper |
| A command the worker runs in its shell tool | step 2: its parent is that shell. If it takes the shell's own process over: as in the row of the wake hook |
| A shell after the agent ended | step 3: the agent process is gone |
| The agent replaced itself with a shell (same PID and start) | step 3: another program file |
| A second Claude, or a nested `claude -p` | step 2: its helper has another parent |
| Copied environment, launch ID, worker ID or claim ID | not used as proof |
| The wake hook, or another program Claude starts directly | step 2, while the real helper lives. With the place empty, the checks in step 4 of "How a binding begins" refused the tested hook and copy. A direct child that matches every check remains indistinguishable (4.2). |
| An old session after handoff | steps 3 and 5 |
| `/clear`, reported | the revision rises; an open claim becomes uncertain (1.7) |
| `/clear`, report lost | **nothing.** The same process goes on; see below |
| Daemon restart | the stored record is checked again; the same process keeps its binding |
| A change between step 6 and the last byte | nothing. The bytes go to the helper's own connection, never to a terminal |

**The conversation: tried in step 0, asked after it**
- **What we know.** A stdio server keeps the session ID it was started with, also after `/clear` ([environment variables](https://code.claude.com/docs/en/env-vars), DOC). So the helper cannot tell us. The `SessionStart` hook can, but it runs beside the request, may come late and may be lost.
- **What we do with reports.** The session is recorded, and a report can only take access away: a new ID raises the revision and makes an open claim uncertain. A report counts only if its hook started later than the last one we took, so a delayed old one changes nothing.
- **What step 0 tries.** Claude can run a `PreToolUse` hook before each call of our tool. It carries the current session ID and may rewrite the arguments, and with `"onFailure": "block"` a failed hook stops the call ([hooks](https://code.claude.com/docs/en/hooks), DOC). The daemon could give that hook a ticket for one call, and refuse a claim without one. That a ticket arrives proves nothing yet: a verifier must match it, once, to conversation, binding, operation and request, and refuse all others (row 6). If that holds, the conversation is proven for each request, for roughly 80 to 150 more program lines and one more process per call.
- **We lean** to starting the pilot with the process, and to saying so in every place that speaks of proof. That question comes with the results.

**What stays unproven, and the trust boundary**
- **Same user is no boundary.** A program of the same Unix user can open `state.db` or debug the agent. A60:30 says it: "Policy, not a boundary." This design stops mistakes, stale processes and strangers that use the daemon. "Zero unauthorized reads" in Part 4 means reads through the daemon.
- **The helper's place must not be open to a copy.** This is not a risk to accept. It is a stop, if row 3 of step 0 finds no way to tell them apart.
- **Linux names who connected,** at the moment of connecting ([unix(7)](https://man7.org/linux/man-pages/man7/unix.7.html), DOC), not who holds the socket now. So the helper opens one connection per call, starts no program and passes the connection to nobody. macOS cannot make this whole check, so the pilot is Linux only.
- On the tested build Claude started the MCP helper directly in all 15 plain starts and reconnects (4.2). **OPEN:** the separate hook check in row 2. The docs promise it for hooks in "exec form" (DOC); the MCP document says only "subprocess". If a shell stands between, there is no exception: the proof fails and the question goes back to the owner.
- **OPEN:** that compaction keeps the session ID, and whether a subagent inside the same process can call our tools. A compaction with a new ID counts as a new revision, which is safe and only more troublesome. A subagent would count as the worker.

### 1.6 When a read is authorized
- **The moment of authorization is the commit of the claim transaction.** Not the wake, not the connection, not the arrival of the text.
- **After the commit the text counts as shown,** even if the reply is lost. Ending the binding stops every later read. It cannot take back bytes already sent.
- **A replay is a new authorization.** It passes the same checks, and the claim counts how often its text was released. The count goes up in the transaction, before a byte is written.
- **Answers still under way are settled before a cutover.** The daemon writes one answer per worker at a time. A cutover first waits for that answer to end, within the time limit of a call. If it cannot, or if the boss forces the cutover, the claim is recorded as *uncertain*. Bytes already released may still arrive after that.
- **A receipt is checked in SQL too:** claim ID, message ID, generation and current binding revision must match in the `UPDATE` itself. FACT: today's settle compares only message ID and state (HA `internal/store/messages.go:249-279`), so it cannot be reused as it is.

### 1.7 An open claim when something changes
A claim is *open*, *received*, *uncertain* or *resolved*. Time alone never moves it. FACT: today the handoff functions never look at `messages`, and only the claim looks at handoffs (HA `internal/store/handoffs.go:81-240`, `messages.go:211-222`). A typed send may therefore still finish into the old session (the comment at `handoffs.go:78-80` accepts that). A fetched claim can stay open for long, so each event gets one outcome:

| Event | With an open claim |
|---|---|
| Handoff begins | Allowed. New claims stop. The old session may still ask for the open one again and confirm it |
| Handoff completes | **Refused** (`claim_open`) while a claim is open or uncertain, until it is received or resolved. Asked before any name moves, and again in the commit |
| Handoff is aborted | The old session continues if its process still passes 1.5. If not, the mailbox is held and the boss is told. The abandoned successor never had access |
| `/clear` or another reported session change | The claim becomes *uncertain*. The mailbox pauses |
| Agent process ends | The same |
| Retirement, or a lost ID bound again (the store still allows it) | In one transaction the row ends, an open or uncertain claim is *resolved*, and the message goes to the boss, marked "shown to the worker, not confirmed". Messages never shown go back without that remark |
| Daemon restart | Nothing changes. The claim stays open. The typed crash rule must not touch it |

Two rules of today change for fetched claims. FACT: today a starting daemon fails *every* row in `dispatching` and sends the sender a notice with the whole text, except for notices and the daemon's own messages (HA `messages.go:305-335, 382, 405-409`). FACT: one such row also blocks a later generation of the same ID, because the check has no generation (`messages.go:215`).

**The successor's first order is not solved.** Somebody must name the handoff file to the new session while its mail is held. A first prompt in the launch arguments would do that, but Herdr types those arguments into a shell (HA `internal/herdr/workforce.go:205-207`, FACT), so it would be a typed order. Milestone 2 does not start before an untyped way is shown. The first to try is the wake of 1.8 with a handoff instruction that is authorized on its own, while normal claims stay held. The rest is today's `handoff ack`: the daemon compares item and stage with the old pane's, when it can read them (HA `internal/workforce/ack.go:157-178, 226-238`, FACT). FACT: the ack moves the herdr names before the store's commit. If it stops between the two, an abort gives the name back first and only then lifts the hold. Fetched mail does not depend on names.

- **The boss resolves a claim** with one command: queue the message again (the worker may see it twice, and is told so), or close it. On an *open* claim the command must be repeated with a word that says so; it first waits for an answer under way, marks the claim uncertain, then resolves it. Who did it, when and why is stored. The daemon accepts it only from the pane that bears the boss's name in the *recipient's* project. The dashboard, a worker, another project's boss and an unnamed pane in the boss's place are refused.
- A2:10 and A30:18 never repeat an ambiguous typed send, because a pane cannot drop a duplicate. That reason is the pane's. The caution about repeating *work* stays ours.
- A receipt that was committed stays *received*, across a handoff too, even if its answer was lost. A receipt from an old binding is refused with `stale_claim` and changes nothing.
- **Received does not mean started.** If the worker is replaced right after its receipt, perhaps neither session does the work. The message then stands as "received, completion unknown" in `team status`, and at a handoff the boss must say who finishes what was received.

### 1.8 What wakes an idle worker, and what happens if nothing does

| Way | Can it wake an idle session? | Holes | Verdict |
|---|---|---|---|
| Claude hook with `asyncRewake`, waiting at the daemon | Yes: "wakes an idle session immediately" ([hooks](https://code.claude.com/docs/en/hooks), DOC). Seen with a real idle boss on 2.1.356 (REPORTED) | Esc, API error, a killed or expired hook, 8 wakes without a tool call (A90:26) | **PICK** |
| A bounded wait operation | No. The model must call it, so it is already awake. A call over two minutes moves to the background and returns later ([docs](https://code.claude.com/docs/en/mcp#automatic-backgrounding-of-long-tool-calls), DOC); whether that wakes an idle session is OPEN | Holds a turn open | Not in the pilot |
| MCP events | Yes, for a client that supports them; the server delivers, the client's runtime acts ([overview](https://modelcontextprotocol.io/extensions/events/overview), DOC) | Public beta: a flag, and the model must subscribe with a prompt; ends at `/clear`, stops after 20 answers without a user message (DOC) | Not as the only wake. Look again when it leaves beta |

Streaming is not waking: an open HTTP stream moves bytes, and only the client decides to start a turn. **The hook,** `mail wait --wake`, runs at `SessionStart` and `Stop`, in the settings that `worker spawn` already passes (HA `internal/workforce/spawn.go:592`, FACT).

- **Its settings:** `asyncRewake`, a timeout of 7 days as the boss's hook has, and exec form, `command` plus `args`, so that Claude starts it directly. Today's hooks use the shell form, which puts `sh -c` between (DOC). The user's own settings are not touched. Each `SessionStart` and each normal end of a turn starts a new one; after its timeout there is none until then.
- **Its line** goes to stderr, with exit code 2: "2 messages wait for you. Use the aworkforce tools: search for 'inbox'." So the worker finds the operations by itself: search, describe, claim, receipt.
- **One hook per binding.** A newer one, by its start time, ends the older. Just before it answers, the daemon checks the binding and counts again. The same waiting message is normally told once, and once more at the end of a turn if it still waits (A90:11); hooks that overlap or a restart can repeat it, which does no harm.
- **It keeps asking,** every 10 seconds, while the daemon is away, the worker is starting or not yet bound, or the mailbox is held. The first `SessionStart` comes before the binding, so this is the normal start.
- It is a command of its own, because A90's hook in a worker's pane is refused for good (HA `internal/daemon/boardwake.go:76-77`, FACT) and must stay so.
- A worker whose command brings its own `--settings` or `--mcp-config` stays typed in the pilot, and spawn says so.

**The bound has two parts,** measured apart. From the commit of a message to the hook's answer: at most 15 seconds, also when every signal is lost, because the daemon reads SQLite again for each waiting hook that often. From the answer to the start of the turn: at most 15 seconds more, which is Claude's part. After a daemon restart: 45 seconds in all, counted from "ready". These are targets for the test, not measurements. They hold only while the daemon and a waiting hook run, the pinned Claude Code version is used, the last turn ended normally, no dialog is open, the cap of 8 is not reached, and the mailbox is not held. **Outside these conditions there is no bound.** After Esc or an API error no `Stop` hook runs, and Claude ignores what the other hooks return (DOC; seen once at Esc, REPORTED). Only a person at the keyboard may write to that session; the boss must not type a wake-up either. The next turn that ends normally starts a new hook, which finds the mail.

**Nothing waits in silence.** The daemon looks through all fetched mail when it starts and then once a minute, whether a hook or a helper exists or not:

- **Told at the first look after 5 minutes:** a message queued and not claimed; mail held by a handoff, a starting or lost worker, a project hold, or a boss who cannot get it untyped; a claim still open without a receipt.
- **Told at the next look:** an uncertain claim.

A case is one waiting mailbox, until its mail has moved on, or one claim. Each gives the boss **one** notice, without the text: which worker, which messages, since when, whether the worker is busy, and what the boss can do. The notice is stored with the case in one transaction, marked "never typed" and with the project of the mail (2.5), so a restart does not repeat it and no terminal gets it. It is the only notice that says fetched mail waits. For a queued message the 5 minutes count from `created_at`, which nothing changes later. If the boss cannot get it untyped, it is held and shown. The case stays visible in `team status` until it ends. A notice changes no claim.

**Cancellation and dialogs**
- A wait ends with its caller; the daemon already does this for attended operations (HA `internal/daemon/server.go:158-166`, FACT). A cancelled wait changes nothing. A cancelled claim may still have committed; the worker asks again (1.9).
- A wake never answers a dialog. With an open *question form* a boss was woken 2 of 2 times and the form stayed (REPORTED). An open *permission* dialog is untested.
- Our three tools are allowed at launch by name, so fetching mail opens no permission dialog. If the user's rules deny them, the claim never comes, and the boss is told by the look above.
- **One behaviour changes.** Typed mail reaches a worker in the middle of a turn (A30:6). Fetched mail does so only if a hook happens to be waiting. In a turn that a wake itself started, it is seen at the next receipt or at the end of the turn. An urgent "stop" can therefore arrive later than today. Each receipt answers how many messages still wait, which shortens this.
- **A new worker's first message.** It is idle and was never prompted, so that `SessionStart` hook must wake it. OPEN; step 0 tries it.
- **Codex.** "Finishing a background hook doesn't start a new turn" (Codex docs, REPORTED). Codex stays typed.

### 1.9 How delivery recovers
**The path:** send and SQLite commit, publication and broker ACK (from milestone 3), wake, authenticated claim, receipt, and at last the worker's own report; drawn in 2.9 for milestone 1. A broker ACK says only that a hint was stored, and a wake says nothing at all. The commit of the claim says that the daemon released the text, the receipt that it is in the conversation, and only the worker's own report to the boss that the worker calls the work done.

**Outbox or reconstruction?** For direct mail alone, the queued rows already tell what is pending, and a scan is enough. PICK: a **transactional outbox**, from the moment a broker exists. Neither way can know whether a lost broker answer hid a publication, and an event ID can be derived in both. The outbox is better at two things: it records that an event was *meant*, also for a state that has passed since, and it has a place for retries, pauses and parked events. The cost is one row per event. Before the broker exists there is no outbox, since nothing would read it. An earlier private Go project shows the gap: it commits, publishes after, logs a failure and hopes for a later sweep (FACT).

| Failure | What happens |
|---|---|
| Crash before the commit of a send | Nothing exists. The sender has no answer. With an ID saved before sending it can ask for the status; if the status is unavailable, the outcome is unknown, and nothing is sent again by itself (A79:11-13) |
| Crash after the commit, before publication | The outbox row is still due. The relay sends it at start. The timed read finds the message anyway |
| Broker answer lost | Published again with the same event ID. A duplicate is harmless |
| Duplicate, late or reordered hint | A hint only causes a read of SQLite. The oldest message by database order is served |
| Broker down | Mail works. The age of the oldest due event is reported |
| Claim reply lost | The same call again returns the **same** claim and text, marked `replayed` |
| Receipt reply lost | The same `inbox.ack` again returns the stored receipt and a fresh count of waiting mail |
| The binding changed in between | No replay. An unconfirmed claim is uncertain, and the boss resolves it. A confirmed one stays received, and the new session's status shows its state, never the text |

**A late retry must not take the next message.** So the daemon gives out a key for each attempt, and a claim must bring the current one. `inbox.status`, `empty`, `settled` and every receipt carry the current key as `next_key`. Only a new decision may use it for a new claim. Both `later` and `same_call` preserve the original arguments, including the key. A key is good for one attempt. An empty answer, a receipt, a resolution by the boss and a new binding revision each replace it. The order that matters: a call finds nothing, its answer is lost, message B arrives, and a late copy of the call comes in. The daemon returns `wrong_key` with `retry: no` and no key. That attempt ends. Neither the helper nor the client may refresh the key and retry. B stays queued until the worker explicitly decides to make a new claim and obtains the current key from `inbox.status`. While a claim is uncertain, every key gets `claim_uncertain`.

| `inbox.claim` with `key` = | Answer |
|---|---|
| the current key, and mail waits | the next message; the key now belongs to this claim |
| the current key, and nothing waits | `empty` with a new key; the old one is used up |
| the key of the open claim | that claim again, text included |
| the key of a settled claim: a retry that came late | `settled`: the state of that claim. No text, nothing taken |
| any other, a used-up one too | `wrong_key`, no key and no retry. Nothing taken |

**Before the work starts** the worker needs a receipt that was confirmed, by the answer to `inbox.ack` or by `inbox.status`, which also answers for one claim ID. An unsure worker asks the status and does not guess. This design does not promise that work is done exactly once. It promises: at most one active claim, a recorded outcome for each message, and no silent repeat.

### 1.10 Alternatives and consequences

| Alternative | Why not |
|---|---|
| A better check before typing (#388 alone) | It narrows the gap and cannot close it. It stays right for typed delivery |
| Move to Rex first | The same gap, more cases, and no condition on write or close. Using it needs a licence decision (2.2) |
| Put worker mail on the board | The board has marks, not claims, and the owner wants workers kept off it. All worker holds would have to be written again |
| A secret token per worker | A child process inherits it, and any process of the same user can read it. The kernel's answer is better on this machine |
| Demand a proven conversation from the first day | Nothing documented gives it for a stdio request. Step 0 tries the one way we found (1.5) |
| A time limit that gives a claim back | Time cannot tell a lost reply from slow work. It would repeat work in silence |
| NATS subjects as the mailbox | The broker would decide who gets a text. A stored hint may also be lost in a machine crash: files are synced every 2 minutes by default ([nats-server v2.15.3](https://github.com/nats-io/nats-server/blob/v2.15.3/server/filestore.go), `defaultSyncInterval`, FACT) |

- **Good:** a fetched text cannot land in a shell or a dialog; a receipt exists for the first time; the mailbox no longer depends on the host, so Rex becomes possible as a place to *run* workers.
- **The price:** a second delivery path beside the typed one for a long time; urgent mail can arrive later; somebody closes the panes of ended pilot workers by hand; mail waits when Claude cannot be woken; the pilot depends on pinned versions of Claude Code.

### 1.11 Prior clauses
*Stays* also for fetched mail. *Changes* needs the sentence in the last column. *Typed only* stays in force unchanged for typed delivery.

| Clause | Verdict | For a worker that fetches |
|---|---|---|
| ADR-001 D6 "every operation is a CLI command" (`:166`) | Changes | The three inbox operations are reached over MCP only. Boss commands stay CLI |
| ADR-001 D7 steps 3-4 (`:184-185`) | Changes | "drains into the new session" becomes "the new session claims" |
| ADR-001 D7 step 5, D11 `worker retire` (`:186`, `:228`) | Changes | The binding ends; the pane is left open and the boss is told (also A33:93) |
| ADR-001 D8 test (`:199`) | Stays | Three messages, one receipt each, when the handoff left no claim uncertain |
| ADR-001 D11 "under Agentisan", D12, I8 (`:221-237`, `:288`) | Changes | The bundle becomes optional for every worker, typed ones too (3.2, package 7). The tdaddy rule stays |
| ADR-001 I3 (`:283`) | Changes | Not "exactly once", but at most one active claim, a recorded outcome, no silent repeat |
| A2:7, A2:8 sending, states | Changes | Stored as today, claimed instead of typed. `delivered` records a worker receipt on the pull path and a post on the return path (2.6) |
| A2:9 rebind | Changes | It says one transaction rebinds *and* drains; the code lifts the hold and claims one by one after it (`handoffs.go:126-134`, FACT). Here the commit also raises the revision and requires that no claim is open |
| A2:10-12 crash, timeout; A30:5-13, 15-20, 22-23 names, prompts, cleaning, retries | Typed only | The reason for A2 is kept in 1.7 |
| A2:13 `herdr agent prompt` as fallback | Changes | Not for this worker's mail |
| A23:14, A23:17 clean-up after a failed spawn, retire | Changes | No pane is closed by the daemon |
| A30:14 holds | Stays | The same holds in the pull claim |
| A30:21 return to the boss | Changes | Also covers an open claim, and never by typing |
| A30:28 sender, "no authentication" | Stays for sending | Never the rule for reading. The sender shown with a message is an attribution |
| A33:70-92 retire while a handoff is pending | Changes in one point | The refusal and the abort stay. The abandoned replacement's pane is left open (A33:88) |
| A33:104-105 who may acknowledge | Changes | The boss may complete a handoff. That alone gives the new session no mail; the binding of 1.5 does |
| A33:117-121 names move first | Changes | An open claim is refused before any name moves |
| A35 binding and lost rows | Changes | Terminal still binds display and typing. Mail needs process and revision. `lost` stays a hold |
| A35:48 close, "a window of milliseconds … is accepted" | Changes | Not accepted here (M13) |
| A44 notices joined into one queued notice | Changes | A notice marked "never typed" is never joined with another |
| A44:12 a worker loses its name (#393, HA `97d886c`) and the name warnings in `send` and `team status` | Changes | For a fetching worker the notice and both commands may report the binding, but none says mail waits for a name or advises renaming to release it (1.5). Actual waiting mail is reported under 1.8 |
| A30:12,19 and A44:13-21 check before typing, its hold and its warning (#401; HA `97d886c`) | Typed only | No check, no hold, no warning, and the waiting row is not touched (2.5) |
| A71:63-69, 286-297, 497 resume and new binding after a restart, messages delivered by name (planned) | Changes | A resumed process gets no mail, whatever its name. Retire and spawn |
| A74:5-12 board for bosses, typed otherwise | Changes | Marked mail is posted on its own project's board while that boss reads it, and otherwise held and shown |
| ADR-001 I1, I2, I5 (`:281-285`); A33:112-114 item and stage; A60:30 "Policy, not a boundary"; A71:134 no `--session-id`; A80:6-10 reserved IDs; A60:12 no worker reads a post; A79 chosen IDs and status; A90 hook for bosses | Stays | A wake starts no agent; waiting mail is in `messages`, and a worker’s original message can become a post only on return to the boss, while the separate notice in 1.8 may post while that message still waits; the recipient's boss gets a status view of its own; A90's pattern is reused, its command is not; the launch ID is in our own MCP configuration |
| A1:9 message retention, A60:15 board retention and A74:14-21 posting | Changes | Keep the marked message, its linked claims and all its posts until the project's boss mark covers the last part. Use A81's existing read mark. They stay for 30 days after that. Ordinary rows keep their limits. |

## Part 2. Design appendix (proposed)

### 2.1 Who is responsible for what

| Part | Owns | Must not |
|---|---|---|
| Mail domain (new `internal/mail`) | Claim, receipt, holds, overdue cases, resolving | Know Herdr, Claude or MCP |
| Store (`internal/store`) | The transactions and the fence in the database | Decide policy that is not in the row |
| Identity (in `internal/daemon`) | Launch record, helper, revision, the proof on each request | Trust names, IDs or the environment |
| Operation registry (new `internal/ops`) | Contracts, roles, previews, errors | Be bypassed by any frontend |
| MCP helper (new `internal/mcpserve`) | The three tools on stdio, one daemon call each | Hold state, decide access, log a body |
| Provider adapter, Claude | Launch flags, hook, readiness, resume, session reports | Decide who may read |
| Host connector, Herdr | Create a place, observe it, say what it can close | Deliver mail |
| Broker package (new `internal/bus`, third milestone) | Publish, consume, settle, trace headers | Choose a recipient, carry a body |
| Agentisan Skills | Skills and reviews of a single agent | Appear in this path. Both servers can run side by side under different names |

**How the daemon starts today, and where mail fits in** (FACT, HA `internal/`)
1. The Herdr socket's path chooses the state directory; the socket's own identity says which server it is (`daemon/paths.go:66-100`).
2. Lock file, ping, protocol check (22, or an override), then the database is opened and migrated, then `recoverDispatching` (`daemon/daemon.go:244-298`). *New:* recovery leaves fetched claims alone.
3. The socket opens, the focus subscription starts, then the team poll with the dispatcher beside it (`daemon.go:306-340`, `focus.go:79`, `team.go:115-133`). *New:* the overdue look starts here, also when the poll cannot.
4. Every Herdr connection first checks that it is still the same server, and the daemon ends when it is not (`focus.go:153-179`, `daemon.go:418-434`). The workforce commands wait for the first reconcile (`bind.go:69-89`). *New:* claims wait for it too; the boss's list of waiting mail does not.
5. The dispatcher returns ended queues to the boss, holds a doubtful target, then claims, then calls `PromptAgent` (`daemon/messages.go:263-357, 425, 444`). *New:* it never claims a marked message.

### 2.2 Hosts
Separate questions, answered per host. The mailbox needs only *observe*.

| | Host the process | Observe it | Restore and resume | Close safely |
|---|---|---|---|---|
| **Herdr 0.9.5** (protocol 22) | Yes, today | Terminal, shell, foreground processes with arguments (HA `internal/herdr/herdr.go:404-420`, FACT) | The host restores panes as new shells after a server restart; its own agent resume is on by default (REPORTED). Either way a **new** process, so not bound | **No.** Close takes a pane ID only. 60/60 stale closes went through |
| **Rex 1.1.0-preview.4** | Technically yes. Using it needs a licence decision by the owner | Processes yes; start time must come from `/proc`; events about 110 ms late, no replay (REPORTED) | Restore is on by default and puts a new shell under the old ID. Run with restore off. Agent resume: not looked at | **No.** 60/60 stale closes went through; unknown guard fields had no effect |
| **A third host** | Must start one command in a new terminal | Must give a stable terminal ID and the processes in it | Optional | "Unsupported" is a valid answer |

Restoring a *terminal* is the host's matter. Resuming a *conversation* is the provider adapter's (`claude --resume`), and it always makes a new process and so a new binding. The interface, cut into small pieces so that a host can lack one:

```go
type Observer interface { // needed for mail
    ServerID(ctx context.Context) (string, error)
    Terminal(ctx context.Context, id string) (Observation, error) // place, shell, processes
}
type Launcher interface{ Start(ctx context.Context, l Launch) (terminal string, err error) }
type Resumer interface{ Resume(ctx context.Context, r Resume) (terminal string, err error) }
type Closer interface { // Outcome: closed, changed, unsupported
    CloseIf(ctx context.Context, terminal string, expect Process) (Outcome, error)
}
```

- A third connector implements `Observer` and `Launcher` and registers under a name in the settings. Nothing in the mailbox changes. Connectors are compiled in; there are no dynamic plugins.
- `CloseIf` may answer *closed* only if the host itself checks the expected process in the same step. Neither host does, so both answer *unsupported*.
- **So the daemon closes no pilot pane.** Today four paths close one: retirement, the clean-up after a failed spawn, the abandoned replacement of a handoff, and the old pane after a handoff, which no row binds any more (HA `internal/workforce/retire.go:128-187, 290-312`, `spawn.go:449-505`, FACT). For the pilot all four end the binding first, write "terminal left open: worker, place" to the boss, and stop there, on every retry too.
- **And it closes no pane that might be one.** Spawn stores a launch record *before* it asks Herdr for a place, and adds terminal and shell once it learns them. A list of terminals alone would not do: Herdr can renew a terminal, while the shell's PID and start time stay (A35:8-12, FACT), and an answer to "create" can be lost. So the shell identifies the pane, also when no row binds it any more. As long as one launch record of a project has no known place, or a shell cannot be read, the daemon closes no pane in that project by itself, typed workers' panes included, and says why.
- **What that means for seats.** An open pane whose agent still runs keeps its seat (HA `internal/workforce/status.go:250-266`, `spawn.go:149-152`, FACT). At the limit a replacement is refused until somebody closes the old pane by hand. The refusal names that pane. The demonstration needs one spare seat.
- Rex is eligible again as a host for fetching workers, because no text would go through its terminal. What it lacks is a licence decision, a connector and the tests of 4.1.
- 46 program files import the Herdr client today (counted, FACT), and the daemon builds the concrete client itself in several places: `internal/daemon/focus.go:175-178`, `team.go:171`, `workforce.go:335` (FACT); the board and the dispatcher assert that concrete type (`boardops.go:466`, `messages.go:239`, FACT). Changing one interface would miss those. The pilot does not pull them apart. It uses `Observer` for mail only.

### 2.3 The three tools and the operations
The pattern comes from Agentisan Skills: three tools whatever the number of operations, a preview by default, one error envelope, and a fixed order of look up, check the arguments, check the policy, run (FACT). We take the idea and no code. Two rules of ours:

- one place decides who may do what: the daemon, in front of every operation;
- a preview never runs an operation that takes or shows mail.

| Tool | Input | Answer |
|---|---|---|
| `search` | `query`, optional `limit` | Matching operations this caller may use: ID, one line, required arguments |
| `describe` | `operation_id`, `detail`: `concise` or `full` | *concise:* purpose, effect, permission, argument schema, preview rule. *full:* also result schema, errors, retry rule, an example |
| `execute` | `operation_id`, `arguments` (object), `dry_run` (default true) | The envelope of an answer or an error, below |

**Operations.** The worker never names itself, and an inbox operation never names a recipient. An unknown argument is an error, not ignored.

| Operation | In the pilot | Arguments | Effect | Who | Safe to repeat |
|---|---|---|---|---|---|
| `inbox.status` | yes | optional `claim_id` | none; gives counts, the reason of a hold, open and last claim, and the current key as `next_key`. No text | the bound worker | yes |
| `inbox.claim` | yes | `key` | opens a claim and shows one message | the bound worker | yes, with the same `key` (1.9) |
| `inbox.ack` | yes | `claim_id`, `message_id` | records the receipt | the binding that claimed | yes: the stored receipt again |
| `inbox.wait` | later; the hook does its job | `timeout_s`, 1 to 100 | none; answers with a count | the bound worker | yes |
| `message.send` | later; `herdr-agentisan send` already works, with chosen IDs and a status (A79) | `to`, `body`, `message_id` | queues a message | worker or boss | by `message_id`: a repeat is refused as a conflict even if it is identical (A79:8), then read the status |

**Preview.** With `dry_run=true` the daemon proves the caller, checks the arguments and answers with the declared effect. For claim and ack it stops there: it opens nothing, consumes nothing and shows no text, no sender and no message ID. `inbox.status` has no effect and simply runs; it is offered on stdio only (2.4).

**Descriptions, as the worker sees them.** Concise, for `inbox.claim`:

```json
{"operation_id":"inbox.claim","description":"Take the oldest message waiting for you. Shows its text. Copy 'key' from next_key in inbox.status or in your last answer. On wrong_key, stop. Only a separate decision to fetch mail may start a new attempt. Confirm a claimed message with inbox.ack at once. Start the work only when the receipt is confirmed.",
 "effect":"discloses_and_claims","permission":"own_mailbox","preview":"No text and no claim until dry_run=false.",
 "args_schema":{"type":"object","required":["key"],"additionalProperties":false,"properties":{"key":{"type":"string","pattern":"^[0-9A-HJKMNP-TV-Z]{26}$"}}}}
```

**Schemas.** All closed. Below, `ulid` is the pattern of 26 characters above, and every object has `"additionalProperties":false`.

```json
{"claim_ref":{"type":"object","required":["claim_id","message_id","state"],"properties":{"claim_id":{"$ref":"ulid"},"message_id":{"$ref":"ulid"},"state":{"enum":["open","received","uncertain","resolved"]},"settled_at":{"type":"string","format":"date-time"}}},
 "inbox.status":{"args":{"properties":{"claim_id":{"$ref":"ulid"}}},
  "result":{"required":["waiting","next_key"],"properties":{"waiting":{"type":"integer","minimum":0},"held":{"enum":["project_hold","handoff","starting","lost","uncertain_claim"]},"open":{"$ref":"claim_ref"},"last":{"$ref":"claim_ref"},"asked":{"$ref":"claim_ref"},"next_key":{"$ref":"ulid"}}}},
 "inbox.claim":{"result":{"oneOf":[
  {"required":["state","claim_id","message_id","replayed","shown_before","from","queued_at","body"],"properties":{"state":{"const":"claimed"},"claim_id":{"$ref":"ulid"},"message_id":{"$ref":"ulid"},"replayed":{"type":"boolean"},"shown_before":{"type":"boolean","description":"An earlier session may have seen it. Check before you repeat work."},"from":{"type":"string","description":"Attribution by the daemon, not proof."},"queued_at":{"type":"string","format":"date-time"},"body":{"type":"string","maxLength":8192}}},
  {"required":["state","next_key"],"properties":{"state":{"const":"empty"},"next_key":{"$ref":"ulid"}}},
  {"required":["state","claim","next_key"],"properties":{"state":{"const":"settled"},"claim":{"$ref":"claim_ref"},"next_key":{"$ref":"ulid"}}}]}},
 "inbox.ack":{"args":{"required":["claim_id","message_id"],"properties":{"claim_id":{"$ref":"ulid"},"message_id":{"$ref":"ulid"}}},
  "result":{"required":["state","received_at","waiting","next_key"],"properties":{"state":{"const":"received"},"received_at":{"type":"string","format":"date-time"},"waiting":{"type":"integer","minimum":0},"next_key":{"$ref":"ulid"}}}},
 "preview":{"required":["is_preview","effect"],"properties":{"is_preview":{"const":true},"effect":{"type":"string"}}},
 "error":{"required":["code","message","retry"],"properties":{"code":{"type":"string"},"message":{"type":"string"},"retry":{"enum":["no","later","same_call"]}}}}
```

The store counts 8,192 *bytes* (HA `internal/store/messages.go:39-41`, FACT) and JSON Schema counts characters, so the byte limit is checked by the daemon and the schema is only an upper bound. Today a failure notice carries the whole original text and can be longer (`messages.go:377-406`, FACT). A notice to a worker that fetches therefore names the message, its recipient and the reason, and not the text; the sender has it in its own conversation.

The calls in their order are drawn in 2.9. A claim without arguments would be simpler; ours needs `key`, so that a late copy takes nothing.

**Answers.** A success is `{"status":"ok","operation_id":…,"dry_run":…,"result":{…}}`. **Errors** have one shape, `{"status":"error","operation_id":…,"error":{…}}`, and set MCP's `isError`. Skipping discovery changes nothing: `execute` makes all checks itself.

| Code | Meaning | Retry |
|---|---|---|
| `unknown_operation`, `validation_failed` | The call is wrong | no |
| `wrong_key` | `key` is used up or unknown in this mailbox. The attempt ends here | no |
| `caller_unproven` | Not the stored helper of a bound agent. Says nothing about any mailbox | no |
| `mail_not_pull` | This worker's mail is typed | no |
| `not_ready` | The daemon has not yet reconciled its workers | later |
| `mailbox_held` | Project hold, starting, lost, or a handoff is pending | later |
| `stale_claim` | The claim belongs to an older binding, or is settled otherwise | no; call `inbox.status` |
| `claim_uncertain` | The boss must resolve the last claim first | later |
| `daemon_unavailable` | Not reached; nothing happened | same_call |
| `outcome_unknown` | Sent, no answer. It may have happened | same_call |

### 2.4 Transports

| | stdio (pilot) | Streamable HTTP (second) |
|---|---|---|
| Proof of the caller | The helper's Unix connection: kernel, stored helper, stored agent | None per request. Loopback TCP has no peer credentials, and a bearer token proves only that somebody has it |
| What it may carry | Everything | `search`, `describe` and the declared effect of an operation. **No text, no receipt, no number from any mailbox,** so no `inbox.status` |
| Reconnect | One new connection per call, one new proof | Proves nothing about who asks |
| Daemon restart | The helper stays and dials again | The client tries again by itself ([docs](https://code.claude.com/docs/en/mcp#automatic-reconnection), DOC) |
| Helper dies | In an interactive session Claude marks the server failed; a person selects Reconnect ([docs](https://code.claude.com/docs/en/mcp#stdio-servers-that-exit-or-fail-to-start), DOC). Mail waits, the boss is told | no helper |

- **SDK.** The official Go SDK, v1.9.1, needs Go 1.25 ([go.mod](https://github.com/modelcontextprotocol/go-sdk/blob/v1.9.1/go.mod), FACT). It serves the current revision over HTTP only in stateless mode ([protocol guide](https://github.com/modelcontextprotocol/go-sdk/blob/v1.9.1/docs/protocol.md), DOC).
- **What would open HTTP for mail:** an equal proof for each request, for example a small local program that Claude starts and the daemon knows, which is the stdio helper again. Claude's `headersHelper` runs only when it connects (DOC), so it cannot give that.
- **What HTTP needs in any case:** the server must check the `Origin` header, and a closed answer stream means the call is cancelled ([transport](https://modelcontextprotocol.io/specification/2026-07-28/basic/transports/streamable-http), DOC). In the SDK, tying an ordinary call to its connection is an option that is off by default ([`PropagateRequestCancellation`](https://github.com/modelcontextprotocol/go-sdk/blob/v1.9.1/mcp/streamable.go), FACT). The registry is the same, so no operation changes.

### 2.5 The database
One migration, only new columns, tables, indexes and triggers. No table is rebuilt.

```sql
ALTER TABLE workers ADD COLUMN mail_mode TEXT NOT NULL DEFAULT 'typed' CHECK (mail_mode IN ('typed','pull'));
ALTER TABLE workers ADD COLUMN binding_revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE workers ADD COLUMN next_key TEXT NOT NULL DEFAULT '';   -- the one key a new claim may bring; made by the daemon
-- also the launch record of 1.5: boot, herdr server, agent and helper (pid, start, program), provider session
-- a new generation starts all of these anew; a completed handoff raises the revision and replaces the key
ALTER TABLE messages ADD COLUMN never_typed  INTEGER NOT NULL DEFAULT 0 CHECK (never_typed IN (0,1));
ALTER TABLE messages ADD COLUMN shown_before INTEGER NOT NULL DEFAULT 0 CHECK (shown_before IN (0,1));
CREATE TABLE mail_holds (project TEXT PRIMARY KEY, reason TEXT NOT NULL, held_by TEXT NOT NULL, since INTEGER NOT NULL) STRICT;
CREATE TABLE mail_cases (project TEXT NOT NULL, kind TEXT NOT NULL, subject TEXT NOT NULL, notice TEXT NOT NULL, told_at INTEGER NOT NULL, PRIMARY KEY (project, kind, subject)) STRICT; -- what ends a case: 3.6
CREATE TABLE mail_board_parts (
  message_id TEXT NOT NULL REFERENCES messages (id) ON DELETE CASCADE,
  project TEXT NOT NULL, post_seq INTEGER PRIMARY KEY, read_at INTEGER) STRICT;
CREATE INDEX mail_parts_by_message ON mail_board_parts (message_id, post_seq);
CREATE TABLE mail_launches (launch TEXT PRIMARY KEY, project TEXT NOT NULL, worker TEXT NOT NULL, asked_at INTEGER NOT NULL, boot TEXT, terminal TEXT, shell_pid INTEGER, shell_start INTEGER) STRICT;   -- written before Herdr is asked; empty = place unknown
CREATE TABLE mail_claims (
  claim_id   TEXT PRIMARY KEY, message_id TEXT NOT NULL REFERENCES messages (id) ON DELETE CASCADE,
  worker     TEXT NOT NULL, generation INTEGER NOT NULL, revision INTEGER NOT NULL,
  key        TEXT NOT NULL UNIQUE,                -- the key of the call that opened it
  state      TEXT NOT NULL CHECK (state IN ('open','received','uncertain','resolved')),
  shown      INTEGER NOT NULL,                    -- how often its text was released
  claimed_at INTEGER NOT NULL, settled_at INTEGER, settled_by TEXT, settled_why TEXT) STRICT;
CREATE UNIQUE INDEX mail_one_active_worker  ON mail_claims (worker)     WHERE state IN ('open','uncertain');
CREATE UNIQUE INDEX mail_one_active_message ON mail_claims (message_id) WHERE state IN ('open','uncertain');
CREATE TRIGGER mail_stamp AFTER INSERT ON messages          -- every program that queues, old or new
WHEN NEW.never_typed = 0 AND (
     EXISTS (SELECT 1 FROM workers w WHERE w.mail_mode = 'pull' AND (
          (NEW.recipient_kind = 'worker' AND w.logical_id = NEW.recipient AND w.generation = NEW.generation)
       OR (NEW.recipient_kind = 'pane' AND w.terminal_id = NEW.recipient)))
  OR EXISTS (SELECT 1 FROM messages m WHERE m.id = NEW.notice_of AND m.never_typed = 1))
BEGIN UPDATE messages SET never_typed = 1, project = CASE WHEN project <> '' THEN project
    ELSE coalesce((SELECT m.project FROM messages m WHERE m.id = NEW.notice_of), '') END WHERE seq = NEW.seq; END;
CREATE TRIGGER mail_keep_stamp BEFORE UPDATE OF never_typed ON messages WHEN OLD.never_typed = 1 AND NEW.never_typed = 0 BEGIN SELECT RAISE(ABORT, 'this message is never typed'); END;
CREATE TRIGGER mail_fixed_mode BEFORE UPDATE OF mail_mode ON workers WHEN NEW.generation = OLD.generation AND NEW.mail_mode <> OLD.mail_mode BEGIN SELECT RAISE(ABORT, 'a worker keeps its mail mode'); END;
CREATE TRIGGER mail_fence_claim BEFORE UPDATE OF state ON messages
WHEN NEW.state = 'dispatching' AND OLD.never_typed = 1 AND NOT EXISTS (SELECT 1 FROM mail_claims c JOIN workers w ON w.logical_id = c.worker
   WHERE c.message_id = NEW.id AND c.state = 'open' AND w.retired_at IS NULL AND w.mail_mode = 'pull' AND w.generation = c.generation AND w.binding_revision = c.revision
     AND NEW.recipient_kind = 'worker' AND NEW.recipient = c.worker AND NEW.generation = c.generation)
BEGIN SELECT RAISE(ABORT, 'this message is never typed'); END;
CREATE TRIGGER mail_fence_settle BEFORE UPDATE OF state ON messages
WHEN OLD.state = 'dispatching' AND EXISTS (SELECT 1 FROM mail_claims c WHERE c.message_id = OLD.id AND c.state IN ('open','uncertain'))
BEGIN SELECT RAISE(ABORT, 'a fetched claim is still active'); END;
CREATE TRIGGER mail_fence_hold BEFORE UPDATE OF reason ON messages
WHEN OLD.never_typed = 1 AND OLD.recipient_kind = 'worker' AND NEW.recipient_kind = 'worker' AND OLD.state = 'queued' AND NEW.state = 'queued' AND NEW.reason IS NOT OLD.reason
BEGIN SELECT RAISE(ABORT, 'this message is never typed'); END;
```

The SQL sketch ran against a reduced in-memory SQLite fixture during review. It also ran, as it stands here, as a scratch migration under the real store and dispatcher of HA `97d886c` with a stand-in Herdr. The real migration, the full daemon and older builds still need the tests in 4.1.

- **"Never typed" sits on the message.** The worker row cannot carry it: a returned message is addressed to the boss (HA `internal/store/messages.go:414-419`, FACT). For a boss who is not Claude, or whose name two teams share, today's dispatcher would then type it, even where the setting is `board` (A74:5-11; `internal/notice/delivery.go:41-51`, FACT).
- **A marked message belongs to its project.** The row keeps the project, but today's posting picks a boss's rows by the boss's name alone (HA `internal/store/boardqueue.go:40-43, 108`, FACT). If that name serves another project after a restart, the text would land on the wrong board. Find and drain marked boss queues by nonempty stored project, independently of the old recipient name, even when no other row wakes that project's current boss. Apply the same selection as for held counts before ordering and limiting. Hold a projectless marked row outside all project reports and show it only in the operator's unscoped `mail list`.
- **Held counts and ages follow the same rule.** Today `BoardPending` passes only the boss name and ceiling marker to `pendingHeld` (HA `internal/store/board.go:507-511, 529-533`, FACT). Pass the project too. For held boss rows, use `((never_typed = 0 AND recipient = ?1) OR (never_typed = 1 AND project <> '' AND project = ?3))` before counting or taking any minimum or maximum. Use the same project check for marked returns in `team status` and `mail list`, locating them by project even when the boss name changes. Unmarked rows keep today's routing. A reused boss name alone can never put another project's marked mail in these reports.
- **Four places obey the mark.** For worker recipients the typed dispatcher selects only queues with unmarked mail for the current live typed generation. Older mail for that ID cannot qualify the queue. Boss and pane routes still run. Its claim skips marked rows. The database refuses the change to `dispatching` without a matching claim, and a hold written on a waiting marked row. And where no boss of its project reads the board just now, the row is held, and `team status` and `mail list` show it by ID, worker and age.
- **The check before typing is for typed mail only.** Since #401 the dispatcher compares a worker's name and terminal before it types. It does so even while the poll holds the queue, before any claim (HA `97d886c` `internal/daemon/messages.go:302-305, 437-465`, FACT). For an active worker outside handoff with a configured boss, a timely lookup finding its name on another terminal or ambiguous can trigger a hold. Before claim, the store changes the reason and `updated_at` of the oldest waiting row and inserts a fresh boss warning in one transaction only if that row matches the live generation and lacks that reason (`internal/store/notify.go:36-47,65-83,105-116`, FACT). The warning has no project or `notice_of` (`internal/store/notify.go:113`, `internal/store/messages.go:119-122`, `internal/store/migrations/0002_messages.sql:36`). The hold never puts the queued row into `dispatching`, and `mail_stamp` leaves the warning unmarked, so the fence allows its later typed claim. In the first trial on `97d886c`, the SQL above lacked `mail_fence_hold`. The waiting message stayed queued and marked, but the warning was typed to a typed boss and in one case to another project's boss of the same name. The rule: marked mail never enters this check, and the store refuses to hold a marked row, so a caller that forgets creates no warning and changes no row. With `mail_fence_hold` in place, the database rejects the change of reason before the store inserts the warning. In the second trial even the unchanged code of `97d886c` left all 19 columns untouched and made no such warning. For a typed worker whose name was taken, the boss still got one warning.
- **Marking that warning instead is not enough.** In a separate trial without `mail_fence_hold`, writing the mark and project in the hold transaction stopped the warning from being typed. The hold still changed the reason and `updated_at`. When another project alone took over the boss name on poller restart, its board got the warning because posting still selects by name (`internal/store/boardqueue.go:42-43,108`). A separate warning could duplicate the proposed notice of 1.8. The experiment had no overdue scanner. What the rule gives up: the boss is not told at once that a stranger has a fetching worker's name. That name gives no mail (1.5), and mail that really waits is told after 5 minutes (1.8).
- **Whoever writes a notice about marked mail marks it.** `mail_stamp` knows such a notice only by its `notice_of`, which a failure notice has. The notice of 1.8 is about a mailbox, not one message. Its writer sets the mark and the project itself, in the transaction that stores the case. It does not use the ordinary notice path (A44), which sets neither and adds lines to a queued notice.
- **A claim, write by write, in one transaction:** insert the claim with the current key, `shown` = 1; set the message to `dispatching` where it is still the oldest waiting one. A replay adds 1 to `shown` where the claim is still open at this revision. If nothing waits, only the key is replaced, where it is still the one the call brought.
- **A receipt:** set the claim to `received` where claim, message, worker, generation and revision match and it is open; then the message to `delivered`; then a new key. The boss's resolution takes the same order: claim, message, key. The claim goes first because `mail_fence_settle` demands it. Each write must change exactly one row, or all is rolled back.
- **A fetched claim uses the same slot as a typed one,** which today's unique index allows once per recipient (HA `internal/store/migrations/0002_messages.sql:44`, FACT).
- **How long a late retry is recognised.** Today finished messages expire 14 days after their last update (`messages.go:42-44, 529-535`, FACT). Keep that rule for messages and linked claims except while protected below. An older key is then simply unknown: `wrong_key`, and nothing is taken. The proof of an older receipt is gone too; ask the boss.
- **A return keeps its history.** The generation leaves the message, as today; the claim row keeps it. `returned_from` names the worker, and `shown_before` goes along to the board, whose post says "shown to the worker, not confirmed". Today a post knows only `returned_from` (`internal/store/boardqueue.go:165-187`, FACT).
- **Posting and reading are separate.** When posting a marked row, record every resulting board sequence in `mail_board_parts` in the same transaction as the posts and the change to `delivered`. A post can take another ID or be split into parts (`internal/store/boardqueue.go:162-203`). Only the boss's `board.seen` mark for that project, through the last part, counts as read (A81). The user's mark has no effect. Before advancing a boss mark across protected mail, require `board.seen` to name the matching `boss_project` and place the caller again. Reject a bare mark across such mail, including after a dashboard changes place. Test that refusal and both printing paths, `board read` and `board wait --skip`. A read says nothing about task completion.
- **Keep unread mail.** `rowPosts` copies the original send time. Today `PruneBoard` removes posts older than 30 days or past 2,000 per project, even when unread (`internal/store/boardqueue.go:166`, `internal/store/board.go:33-37, 451-462`, FACT). A 31-day-old return can disappear at the next prune. Keep the original time for display. In each prune transaction, protect the message, its claims and all its parts while the project's boss mark is below the highest linked sequence. A missing mark counts as zero. Exclude protected posts from both age deletion and the ranking for the size limit. When the boss mark first covers the last part, set `read_at` on all its links in the same transaction. Protect the message, claims, links and every part from both limits for 30 more days. Repeated marks never restart that clock. Then resume normal pruning. Keep the links until the message is pruned. Unread posts can therefore grow past both limits. Show their count and oldest age to the boss.
- **Joined notices.** Today an ordinary notice can join a compatible queued batch for the boss. A #401 warning always starts a fresh row (HA `97d886c`, `internal/store/notify.go:15-22,44-45,89-113`, `internal/notice/inbox.go:29-39`, FACT). Marked ones are left out of that, so neither kind drags the other along.

**An older daemon on this database.** Three different cases:

| Case | What happens |
|---|---|
| It opens the real, newer schema | It refuses before it writes anything, and before its crash recovery (HA `internal/daemon/daemon.go:287-298`, `internal/store/store.go:171-180`, `migrate.go:97-124`). FACT for `a1b18b41` and, read in the history, for `7711727` (the first dispatcher), `cd92dc3` and `d1992d9`; other builds were not read |
| Somebody lowered the version number by hand | The daemon starts. Its recovery is one transaction, so one open fetched row makes all of it fail; it logs that and goes on serving other queues (`internal/daemon/messages.go:641-652`, FACT). Its typed claim of a marked message is refused, also after a return to the boss. A boss with such a message at the head of the queue then gets nothing typed at all: the safe side. A forced downgrade is unsupported. Old code can close panes, post by name to a different project without recording links, or prune unread mail and its links. A build with #401 cannot warn about a waiting marked row there, because `mail_fence_hold` refuses the hold. Its notice of a session without a name (A44:12) reads no mail, so nothing in the database stops it, and its text can say that mail waits |
| It is still running | A second daemon with the same state directory is shut out by the lock (`daemon.go:436-447`, FACT). This says nothing about a program that ignores the lock or uses a copy |

- What no trigger can catch is a prompt an old daemon had already claimed when it was stopped. So the first switch to fetching needs a quiet dispatcher: no row in `dispatching`, each earlier one accounted for.
- **Mixed versions of helper, hook and daemon.** Helper and hook carry a protocol version and no policy. The daemon refuses a version it does not know. Then mail waits.

### 2.6 The mailbox, state by state
`messages.state` keeps its four values. The claim identifies a fetched dispatch or receipt. For a delivered marked return, compare the highest linked sequence with the project's boss mark in one snapshot, even if a read post has expired.

| From | To | Trigger | Condition, in the same transaction | Message row |
|---|---|---|---|---|
| none | waiting | send | live recipient row; generation and mark recorded | `queued` |
| waiting | claimed | `inbox.claim` | all of 1.5 step 5, with the current key; oldest first | `dispatching`, claim `open` |
| nothing waits | the same | `inbox.claim` | the current key, which is replaced | none; the answer is `empty` |
| claimed | claimed | the same call again | the same key and binding, no project hold; a pending handoff does not matter | unchanged, `shown` + 1 |
| claimed | received | `inbox.ack` | claim, message, generation and revision match; allowed under a hold and during a handoff; new key | `delivered`, claim `received` |
| received | received | the same ack again | the same binding; a successor sees it in `inbox.status` | unchanged |
| claimed | uncertain | revision rises, the agent process ends, step 6 fails, or the boss says so | answer under way ended or given up | `dispatching`, claim `uncertain`; mailbox pauses |
| uncertain | waiting | boss: queue again | boss of the recipient's project, proven (1.7); new key | `queued`, `shown_before`, claim `resolved` |
| uncertain | closed | boss: close | the same | `failed` with the reason, no notice with the text |
| waiting | with the boss | the generation has ended | today's rule | recipient becomes the boss; the mark stays |
| claimed or uncertain | with the boss | retirement, or a lost ID bound again | generation ended in the same transaction | `queued` for the boss, `shown_before`, claim `resolved` |
| with the boss | posted | the project's board accepts the message | the project matches and delivery is by board, otherwise held and shown | `delivered`, all post sequences recorded |
| posted | read | the boss's board mark reaches the last part | same project and reader `boss` | stays `delivered`, read state derived from the mark |

- **Order.** Strictly by database order within one generation. An uncertain message is not skipped, so a later one never overtakes it.
- **The pilot's project** must have a boss who reads the board when fetching is switched on. If that changes later, returned mail is held as in 2.5.
- **What the boss sees:** `queued`, `held`, `claimed`, `received`, `uncertain`, `returned` (held), `posted` (unread) or `read`, in `team status` and `mail list`, for every worker of the project. `message status` keeps today's readers. "Received" is shown as "received, completion unknown", never as "done". Done is what the worker reports itself.
- **How to tell whether the boss must act (#405).** Both an open claim and an uncertain one leave the message in `dispatching`. Today `WaitingMail` can report either as “attempt in progress” or hide it behind “handoff pending” (HA `e66640c`, `internal/store/messages.go:619-642`, `internal/workforce/status.go:186`, FACT). For fetched mail, read the message and its active claim in one database snapshot. Match by message ID, worker and generation within the stored project. Ignore settled claims. A revision change must leave an uncertain claim visible.
- **Show the active claim immediately** in both `team status` and `mail list`, with worker, message ID and claim ID. Show `open` as `claimed` (“awaiting receipt”) and `uncertain` as `uncertain` (“boss must resolve”). A pending handoff or hold is separate context. Neither hides the claim. For an uncertain claim, direct the boss to the resolution choices in 1.7. Reading status changes nothing and reveals no message text.
- **Keep the one-minute summary separate.** Preserve #405's `data.waiting_mail` cutoff, counts, oldest ID and time. When that oldest message has an active pull claim, use “awaiting receipt” or “boss must resolve” as its reason. Never attach that reason to a different message. Keep typed reasons unchanged. The summary does not delay the claim view or change when 1.8 sends a notice.
- **`item:` lines.** Today the opening item is read from a typed order. A fetched order is no prompt, so the worker states its item itself at the end of its turn, as the reporting rule already asks.

### 2.7 The event (third milestone)
```proto
syntax = "proto3";
package aworkforce.mail.v1;
message MailReady {        // a hint: read the database again
  string event_id   = 1;   // stable across retries, also the Nats-Msg-Id
  string project_id = 2;
  string worker_id  = 3;
  int64  generation = 4;
  string message_id = 5;
  string trace_id   = 6;
}
```

- **No binding revision in it.** The event belongs to a message that must survive a rotation. The revision belongs to one waiting hook: the daemon keeps it with the wait and checks it again before it answers. The answer itself carries the count alone.
- **No text, sender, reason or credential,** in the event, its headers, logs, traces or the dead-letter record. Traces may hold only: operation, result code, project, worker, generation, revision, message ID, claim ID, event ID and times. A test puts a marked text and a marked credential through every path and fails if either turns up.
- **Subject:** `aw.mail.v1.ready.<project>.<worker>.<generation>`, each part encoded by the daemon. One durable consumer, inside the daemon. No worker connects to the broker.
- **Queue groups** are for pooled work, where any member may take a job. Direct mail never uses one. The recipient is in the database before the event exists.
- **Publishing.** The relay reads due outbox rows at start, on reconnect and on a timer. It marks a row published only after the broker's ACK. Five tries with growing pauses, then the row is parked and reported. An operator can start parked rows again; they do not drain by themselves.
- **Consuming.** Ten tries, with pauses from 1 second up to 1 minute, then the failure is stored and the event ended. "Nobody is waiting" is a normal result and is acknowledged.
- **Repair.** Every 5 minutes, with or without a hook, the daemon compares waiting mail with the outbox and adds missing rows. That also covers messages queued before the third milestone.
- **Duplicates.** The broker drops the same ID for 2 minutes by default ([`StreamDefaultDuplicatesWindow`](https://github.com/nats-io/nats-server/blob/v2.15.3/server/stream.go), FACT). After that a duplicate causes one more read. Nothing depends on the window.
- **Settling.** Acknowledge after the database was read and the waiting hook was signalled. Every settlement error is checked and counted. An unknown result is retried after a pause, never acknowledged.
- **Setup.** In the daemon's process, no listening port (`DontListen` with [`InProcessConn`](https://github.com/nats-io/nats-server/blob/v2.15.3/server/server.go), FACT), files beside `state.db`, limits on age and size.
- **Watch:** age of the oldest waiting message, open and uncertain claims, refusals by code, wakes sent, time from commit to claim, oldest due and parked outbox rows, settlement errors.
- Checked by `buf lint` and `buf breaking`. Buf checks the shape, never a changed meaning; that needs a new package version.

### 2.8 What we take from an earlier private Go project
Ideas only (fact 4). Written fresh against our module.

| Piece | Take | Change |
|---|---|---|
| Trace header carrier, small publisher and consumer interfaces, start and stop of the embedded server | The shape and the order of steps | Require an event ID; the caller sees the broker's answer; trace headers are written and read explicitly (that project has no automatic use, REPORTED); no port; a limit on every wait; the relay stops before the client |
| Read again from the store by ID and sequence | Yes | Read SQLite, never the event |
| Gap repair | The paged scan | That project logs a failed walk as a warning and still ends as "completed" (FACT). Ours names the failed mailbox and reports the failure |
| **ACK errors thrown away** (FACT) | No | Check each one |
| **Unknown result is acknowledged** (FACT) | No | Retry, then store the failure |
| Pool with one shared consumer (FACT) | Later, for pooled work | It picks *any* worker, so never for direct mail |
| Its storage, search, issue-tracker policy and agents | No | Out of scope; the project is not revived |

### 2.9 Two sequences
**Normal delivery, with discovery**

```mermaid
sequenceDiagram
    participant B as Boss
    participant D as Daemon
    participant S as SQLite
    participant H as Wait hook
    participant C as Claude (worker)
    participant M as MCP helper
    H->>D: wait (its process proven)
    B->>D: send to worker
    D->>S: commit message, marked never typed
    D-->>H: count 1, nothing else
    H-->>C: exit 2, one line
    C->>M: search "inbox", then describe inbox.claim
    M-->>C: contracts, no mail
    C->>M: execute inbox.status
    D-->>C: 1 waiting, next key K1
    C->>M: execute inbox.claim, key K1, dry_run=false
    M->>D: new connection
    D->>S: prove helper and agent, check binding, open claim, commit
    Note over D,S: the read is authorized here
    D->>D: prove both again
    D-->>C: text, claim ID (through the helper)
    C->>D: inbox.ack (through the helper, proven again)
    D->>S: check claim and revision, commit receipt
    D-->>C: received, 0 waiting, next key K2
    Note over C: the work starts, the turn ends, a new hook waits
    C-->>B: later, its own report: done. Without it: completion unknown
```

**Handoff with a lost claim reply, a daemon crash and a lost receipt reply**

```mermaid
sequenceDiagram
    participant B as Boss
    participant D as Daemon
    participant S as SQLite
    participant O as Old process (rev 1)
    participant N as New process
    O->>D: claim, key K1
    D->>S: commit claim A on M1, key K1, rev 1, shown 1
    D--xO: reply lost
    Note over D: daemon crashes and restarts
    D->>S: claim A stays open, not failed
    B->>D: begin handoff
    D->>S: pending: no new claims
    O->>D: the same call, key K1
    D->>S: same checks, shown 2
    D-->>O: same claim A, replayed
    B->>D: complete handoff
    D-->>B: refused: claim_open, no name moved
    alt old process confirms
        O->>D: ack A
        D->>S: A received, key K2
        D--xO: reply lost
        Note over S: the receipt stands without the reply, completion unknown
    else old process is gone
        D->>S: claim A uncertain
        D-->>B: one notice: resolve A
        B->>D: queue again, or close
        D->>S: claim A resolved, new key
    end
    B->>D: complete handoff, saying who finishes what was received
    D->>S: one commit: new process, rev 2, key K3, same generation
    O->>D: late copy: claim, key K1
    D-->>O: refused: caller_unproven
    N->>D: status
    D-->>N: last claim A and its state, next key K3
    N->>D: claim, key K3
    D->>S: commit claim B, rev 2
    D-->>N: next message, in order
```

## Part 3. Implementation appendix (proposed)

**How the sizes are meant.** Program lines include comments and blanks. Test lines and test files are given apart. Generated files, `go.sum` and documents are not counted. They are estimates from reading, with no code behind them. The basis is the boss's wake-up, reported at about 260 program lines and 1,470 lines of tests, and a half sketch of worker fetching at about 240 lines that has no wake, claim ID, process binding or MCP. Effort is given in lines and pull requests, not in days, because nothing we have measures days.

### 3.1 The three milestones of the Claude pilot

| | Proves | Program files | Program lines | Test files | Test lines | Pull requests | Confidence |
|---|---|---:|---:|---:|---:|---:|---|
| **1. One worker fetches its mail** | Rule, proof, claim, receipt, wake, fence, return to the boss | 33 (12 new) | 2,100 to 3,650, package 8 included | 18 to 26 | 5,800 to 11,500 | 8 to 10 | low to medium |
| **2. Handoff can be started** | A real successor receives the waiting mail | 6 to 10 | 250 to 500 | 4 to 7 | 900 to 1,900 | 1 to 2 | medium |
| **3. The broker slice** | Outbox, event, embedded JetStream, repair | 12 to 18 | 650 to 1,200 | 8 to 12 | 1,900 to 4,200 | 3 to 4 | low |

**What milestone 1 needs from NATS: nothing.** One daemon, one process and one database: an in-process signal and the timed read are enough. What NATS adds later is a stored, replayable stream for more than one consumer, pooled work and other event types. It brings a broker, a schema toolchain and new failure modes. The decision to embed it stands, inside the pilot.

### 3.2 Work packages, in order

| # | Package | Depends on | Packages and likely files | New or reused | Tests | Effort: program lines, pull requests |
|---|---|---|---|---|---|---|
| 0 | **Live facts first** (4.2) | a go for step 0; rows 1 and 3 run first | none in the repository; a stand-in, a verifier, an observer and a short report | A90's proof recipe | The table in 4.2 | 0; about 300 to 600 throwaway lines; about 295 tries, several in one Claude session |
| | *Everything below waits for a further decision* | | | | | |
| 1 | **Store:** columns, claims, mark, fence, guards, recovery only for typed rows | 0 | `internal/store` | Reuses order, holds and slot | Real SQLite: races, old statements against the triggers, every row of 2.6, active claim lookup for #405, project counts, unread retention and a refused hold | 660 to 1,090, 2 |
| 2 | **Identity:** launch record, helper, proof | 0, 1 | `internal/daemon`, `internal/report` | Reuses peer and lineage | Forced changes with stand-in processes | 235 to 400, 1 |
| 3 | **Registry and daemon operations** | 1, 2 | `internal/ops`, `internal/mail`, `internal/daemon` | New | Contracts, roles, previews, direct calls | 465 to 790, 1 to 2 |
| 4 | **MCP helper** | 3 | `internal/mcpserve`, `internal/cli`, `go.mod` | Go MCP SDK | A plain client; daemon restart in the middle of a call | 160 to 270, 1 |
| 5 | **Claude adapter: launch and wake** | 2, 3 | `internal/workforce`, `internal/daemon`, `internal/settings` | Reuses A90's pattern | Lost signals, restart, two hooks, late reports | 210 to 355, 1 |
| 6 | **Boss side:** overdue look, list, resolve, hold, held mail, panes left open | 1, 3 | `internal/daemon`, `internal/workforce`, `internal/cli` | Reuses the board | Both commands distinguish claimed from uncertain across restart. One notice per case, no text in it, marked; no typed check or name-based mail warning for fetched mail; no post on another project's board; no pane closed on any path | 370 to 670, 1 to 2 |
| 7 | **Work without Skills** (not needed for milestone 1) | none | `internal/settings/load.go`, `resolve.go`, `agent.go`, `settings.go`; the sample configuration | The tdaddy check and the other launch checks stay | Claude and Codex, each with and without the bundle | 40 to 100, 1; 4 files, 150 to 350 test lines |
| 8 | **The way back, and the live proof** | 1 to 6 | One tested build with packages 1, 2, 3 and 6, in which fetching and starting a fetching worker are switched off; documents | Packages 1, 2, 3 and 6 | 4.1 and 4.3, on a project of its own first | 20 to 60, 1; the live rows of 4.1, about 500 tries, most of them by script |
| 9 | **Start a handoff** (milestone 2): `worker spawn --replaces`, named by ADR-001 D7 and A33 | 8, and an untyped first order (1.7) | `internal/workforce/spawn.go`, `ack.go`, `retire.go`, `internal/store/handoffs.go`, `internal/daemon/mailcaller.go`, `internal/cli/workforce.go` | `BeginHandoff` exists | Lost replies across a handoff, live | 250 to 500, 1 to 2 |
| 10 | **Broker slice** (milestone 3) | 8 | `proto/`, `buf.yaml`, `internal/bus`, `internal/store/outbox.go`, a migration, `internal/daemon` | Ideas of 2.8 | Faults at each settlement; broker off | 650 to 1,200, 3 to 4 |

Nothing merges here without a caller in the program. So packages 1 to 3 are reviewed one by one on a branch and merge together with package 4. The cost of the full plan is unknown. Time and usage were measured for rows 1 and 3 only.

### 3.3 Milestone 1, file by file
All under `internal/`; # is the package of 3.2.

| # | File and what for | Program lines | # | File and what for | Program lines |
|---|---|---:|---|---|---:|
| 1 | `store/migrations/00NN_worker_mail.sql` (new): columns, tables, triggers | 115 to 170 | 3 | `daemon/daemon.go`: wiring | 15 to 30 |
| 1 | `store/mail.go` (new): claim, replay, receipt, key, uncertain, resolve, hold, cases | 340 to 520 | 4 | `mcpserve/server.go` (new): the helper | 140 to 230 |
| 1 | `store/messages.go`: skip marked rows in typed delivery, recover and return mail, protect unread mail and derive `WaitingMail` reasons from active claims | 45 to 90 | 4 | `cli/mcp.go` (new): its command | 20 to 40 |
| 1 | `store/handoffs.go`: no completion over an open claim | 20 to 40 | 5 | `daemon/mailwake.go` (new): the wait | 90 to 150 |
| 1 | `store/workers.go`: mode, launch record, revision | 30 to 50 | 5 | `workforce/spawn.go`: launch, hook, allowed tools, panes left open | 90 to 150 |
| 1 | `store/boardqueue.go`: project check, "shown before" and linked post sequences | 35 to 70 | 5 | `settings/notices.go`: the setting per project | 25 to 45 |
| 1 | `store/notify.go`: marked notices are not joined, a marked row is not held | 10 to 20 | 5 | `cli/cli.go`: wiring | 5 to 10 |
| 1 | `store/messagestatus.go`: the claim state in the answer | 15 to 30 | 6 | `daemon/mailoverdue.go` (new): the look every minute | 80 to 130 |
| 2 | `daemon/mailcaller.go` (new): launch record, helper, proof | 180 to 300 | 6 | `daemon/messages.go`: dispatcher holds marked mail | 20 to 40 |
| 2 | `daemon/bind.go`: hold and revision when a process ends | 15 to 30 | 6 | `daemon/boarddelivery.go`: the same for a boss | 15 to 30 |
| 2 | `report/lineage.go`: boot, parent, program file | 40 to 70 | 6 | `workforce/retire.go`: end the binding, leave the pane and any that might be one | 75 to 140 |
| 3 | `mail/mail.go` (new): rules that are not SQL | 80 to 140 | 6 | `workforce/status.go`: show active claims separately from the one-minute summary, held mail and seats | 20 to 40 |
| 3 | `ops/registry.go` (new): search, describe, execute, errors | 120 to 200 | 6 | `workforce/ack.go`: refusal before a name moves | 10 to 25 |
| 3 | `ops/inbox.go` (new): the three contracts | 90 to 140 | 6 | `cli/mail.go` (new): wait, list, resolve, hold, release | 130 to 220 |
| 3 | `daemon/mailops.go` (new): the operations on the socket | 160 to 280 | 1 | `store/board.go` for project counts, read marks and pruning | 50 to 100 |
| 6 | `daemon/boardops.go`: a boss mark across protected mail must name its project | 10 to 25 | 6 | `workforce/namegone.go`: no word about mail for a fetching worker | 5 to 10 |
| 6 | `workforce/send.go`: skip the name-based mail warning for fetching workers in both commands | 5 to 10 |  |  |  |

Together 2,100 to 3,575, and 2,120 to 3,635 with package 8, rounded in 3.1. `go.mod` gets one new dependency. These are estimates; each pull request reports its real difference at review.

### 3.4 Later work, not part of the pilot

| Work | Program files | Program lines | Confidence | Needs |
|---|---:|---:|---|---|
| `message.send` and `inbox.wait` over MCP | 3 to 5 | 80 to 200 | medium | milestone 1 |
| A proven conversation per call, if step 0 finds the way | 3 to 5 | 80 to 150 | low | step 0, a further decision |
| Streamable HTTP without mail | 3 to 6 | 250 to 500 | low | milestone 1 |
| Taking the Herdr client out of its importers | about 46 | 800 to 2,000 | low | a design of its own |
| Codex workers fetch | 8 to 20 | 1,000 to 3,000, an earlier guess | very low | a supervisor around Codex's app server, or a waiting Stop hook |
| Rex connector | too uncertain | too uncertain | none | a licence decision and the step above. To bound it: one read-only study of its start, observe and process calls against the four interfaces of 2.2 |
| Pooled assignments | too uncertain | too uncertain | none | To bound it: one design page for the assignment itself, its states and its owner |

### 3.5 What stays, moves, changes, retires

| | |
|---|---|
| **Stays** | Board and its hook, sending, typed dispatch for Codex, for workers not switched and for typed bosses, team model, dashboard, tdaddy check. #388 names two things, the GitHub issue with the Rex experiment and the check of name and terminal before each typed worker prompt. That check came with #401, after `a1b18b41`, belongs to typed delivery and never sees marked mail (2.5) |
| **Changes** | Crash recovery (typed rows only), the dispatcher's choice of queues and its claim, return to the boss, handoff completion, spawn arguments, clean-up and retirement of pilot workers, automatic closing in a project whose pilot panes are not all known, joined notices, name warnings in `send` and `team status`, the bundle check |
| **Moves, retires** | Nothing now. Typed worker delivery can go only when Codex workers fetch too, and typed boss delivery only when every boss reads the board. Then the dispatcher's prompt path, the text cleaning, the typed crash rule and #388 go together |

### 3.6 Settled before milestone 1 is built, not decided here
Each is for the builder at the desk, with its test. None changes the rule.
- **What a case is.** Its key, its end, whether it can come again, whether open turning uncertain is the same case, and where its notice stays when no board can take it; that notice is not itself counted as waiting mail. Risk: a second incident is silent, or one is told twice.
- **A hold set in the same moment** as a start, a handoff, an abort or a retirement. Risk: a worker starts or takes over just after the hold, or a half-moved name stays.
- **A start that fails half-way,** after the worker was entered as fetching, or a helper that registers too early. Risk: the row stays "starting" and its mail waits, until the notice of 1.8.
- **How a person clears a start whose place is unknown.** Risk: until then the project closes no pane by itself and seats stay taken.
- **A failure notice for a sender whose ID was given out again, or for the terminal of a former pilot worker.** No row fits it any more, so the mark could be missing. Risk: a notice with a text is typed. The sender's delivery mode and project must be stored when it sends.
- **A receipt and the boss's resolution in the same moment, and the same resolution twice.** The first commit wins, and a receipt stays. Risk: the boss queues again what was just received.
- **What a late receipt from an old binding is told,** as against a successor that asks for its predecessor's state. Risk: a worker reads "stale" as "do it again".

## Part 4. Verification and rollback (proposed)

### 4.1 Acceptance matrix
Not to be run now. **Fake:** test host, test client, real SQLite. **Live:** needs a real Claude session or a real host. Every message text carries a unique marker, and all logs, traces, hints, events and notices are searched for it; one hit fails the run. The terminal input of fetching workers is recorded in every run; one byte of mail or wake in it fails the run. So does one byte of a notice about fetched mail in a boss's terminal. Typed workers are typed to, as today. Zero failures in 20 forced tries shows that a refusal works in that case; it is not an error rate. Switching on a project for real needs the whole matrix of its milestone, not only the live demonstration.

| Scenario | Fixture | Evidence | Fails when | Where |
|---|---|---|---|---|
| **Normal mail** | Two workers with 20 messages each, and a decoy | 40 distinct receipts out of 40, in order; texts by hash; the calls search, describe, execute on record; "done" seen apart from the receipt | one wrong reader, one text to the decoy, one text changed, missing or out of order, "received" shown as "done" | Fake, then live with 2 Claude workers |
| **Forced changes** | The six cases of 1.2, close after change, stale process; 20 forced tries each on each available host | Refusal code per try, claims table | one text to an unproven caller, one stale claim or receipt accepted | Fake; live on Herdr. Rex only after a licence decision |
| **The rightful worker** | Beside each case, 20 controls: undisturbed, or freshly bound where the change leaves no rightful process. With a dialog or a child shell in front the agent still lives, so its own helper must still read | 20 successes each | fewer than 20. A system that refuses everybody fails | the same |
| **Restore on** | Each available host restarted with restore, old IDs reused | No access until a new binding; the boss told | one access by an old ID | Live |
| **Same-pane strangers** | Shell after exit, nested `claude -p`, a Claude started by hand, a copied launch command, copied environment, an inherited descriptor, a second helper, the hook asking for a claim; each with the helper alive, before its first registration and after its end | `caller_unproven` each time | one success | Fake, then live |
| **Conversation** | `/clear`, fork, resume in the same process and in a new one; report on time, late, lost | The outcome 1.5 and 1.7 state for each, the lost report included | any other outcome | Fake, then live |
| **Reconnect** | Helper ended and reconnected by a person; daemon restarted under a living helper | Mail goes on after a new proof | a lost claim, or access without proof | Fake and live |
| **Handoff** | One open claim and three waiting messages; claims tried while pending; completion tried too early; abort with the old agent alive and gone; a stop between rename and commit | Four receipts in order; or three, and the open one closed by the boss, on record; same generation, new revision | cutover over an open claim, a claim granted while pending, a text to both without `shown_before` | Milestone 1: fake; live, retire and spawn prove only the return to the boss. Milestone 2: live |
| **Retire and new worker** | Waiting and open mail; the same ID at the next generation (store fixture, since spawn reserves IDs); a new ID; the boss's name taken over by another project | All old mail with its own project's boss, or held; the open one marked; new mailbox empty | the new worker sees one old message, one post on another project's board | Fake; live with a new ID |
| **Held mail by project** | A has a marked return and a marked held daemon ceiling notice. B takes A's boss name. Give B ordinary mail and include a projectless marked row. Give A a new board boss with no new mail | B's counts, oldest age, both held ceiling times, warnings and lists match the ordinary control alone. Ordinary delivery is unchanged. A lists and drains its rows to A alone. The unscoped list shows the projectless row | a foreign row affects any count, age, list or post | Fake |
| **A fetching worker's name is lost or taken** | Queue marked mail six minutes old. Keep the same session under another name with its old name taken or free. Also try an unnamed session with the old name free and A44 enabled. Use a typed boss and a board boss. Run without restart, then restart on the same database before takeover, after a dispatch pass with the boss absent, and at both points. Try two projects sharing the boss name with both bosses live or only the other one live. Between passes also try board to typed and sole takeover of the boss name by the other project on restart. With a board boss also put an older generation's typed mail first | Until fetch, the worker is absent from `QueuedRecipients` before and after the sweep. No `checkWorker` for it and no #401 warning or prompt attempt about its mail. The marked row keeps its ID, project, state, mark, reason, both timestamps and attempts. The older mail returns and posts as today. For the marked mail, exactly one notice under 1.8, marked with its project, posted there or held. No mail warning or advice to rename to get mail from A44, `send` or `team status`. The bound worker then fetches | any typed check, #401 alert, warning about the mail in a terminal, duplicate or foreign notice, changed waiting row or failed fetch | Fake with real store, dispatcher and restart |
| **Hold and typed controls** | Call `HoldWorker` directly with empty ID and the marked head's live generation, then try the boss claim. Separately use a typed worker with the old name taken, then free, with each boss route and both restarts | The direct hold returns `ErrNoMessage` without a change or claimable warning. With the store's own filter taken out, the database refuses it and no warning stays. The taken name gives one #401 warning, typed or posted once. A free name on a renamed session gives none | a write or alert from the direct hold, a missing, repeated or unexpected typed control warning | Fake |
| **Unread return** | Post a 31-day-old return and prune immediately with no boss mark. Advance only the user mark, add 2,001 newer posts, restart and prune both tables 15 days later. Also try a split post with only the first part marked by the boss | The return stays posted, unread and retrievable with all parts and claim history until the project's boss marks the last part. After a successful mark and lost output, recover every part with `board peek --after` through day 30 despite the newer posts. Then ordinary pruning applies | posting counts as read, any protected row disappears, or expired rows remain protected past the recovery window | Fake with real SQLite |
| **Crash points** | Kill before and after each commit: send, claim, receipt, resolve, return; from milestone 3 also publish, broker ACK, marking the outbox | State of every message after restart | a message without a state or visible outcome, two active claims, a silent repeat | Fake with a real process kill |
| **Lost replies** | Claim and receipt answers dropped before and after the bytes are written; a retry that arrives after the receipt; an empty answer lost, then new mail, then the late copy, also across a restart; a replacement between commit and retry | Same claim, same receipt, status only; the new mail still queued | a message taken by a late copy, a receipt lost | Fake; live across a daemon restart |
| **Client retries** | A client follows `error.retry` automatically. Lose an empty reply, queue B, then resend the old call, also across restart | `wrong_key` with `retry: no` and no replacement key. B waits until the worker separately chooses to fetch, requests status and claims with the fresh key | the retry loop asks for another key, opens a claim or consumes B | Fake |
| **Claim status before and after restart (#405)** | Open a pull claim, read both commands before one minute, then start a handoff. Change the binding revision as in 1.7 so the claim becomes uncertain. Restart with the handoff pending and read again. In separate runs confirm an open claim, close an uncertain one, and requeue then reclaim it | Both commands show the same worker, message and claim IDs. `claimed` awaits a receipt. `uncertain` requires boss resolution, even after restart. Settlement clears the active entry. Reclaim shows only the new claim ID | either command hides the claim, gives the wrong action, shows a settled claim as active, reveals text or changes state | Fake with real SQLite and daemon restart |
| **Waiting mail summary (#405)** | Check both claim states just before, at and just after one minute. Include a pending handoff, another queued message, a typed worker and another project | Only messages older than one minute enter `data.waiting_mail`. Counts, oldest ID and time match #405. An oldest open claim says “awaiting receipt” and an uncertain one says “boss must resolve”. Typed reasons and 1.8 notice timing stay unchanged | a generic dispatch or handoff reason masks an active pull claim, a reason refers to the wrong message, a row is counted twice or another project's mail appears | Fake with real SQLite |
| **Overdue** | Each case of 1.8, also with the helper dead and across a restart | One notice per case, in time, marked, with its project, joined to no other | silence, a second notice, an unmarked one, a state changed by time | Fake |
| **Broker** (milestone 3) | Broker restarted alone; daemon restarted with stored broker state; duplicates after the 2 minutes; reordered events; parked rows | Mail still flows; the backlog drains or is reported | mail depends on the broker | Fake with real embedded JetStream |
| **All wakes lost** | Signals switched off, conditions of 1.8 met, one message for each idle trial, 50 trials | Commit to hook answer, and answer to start of turn, apart | either over 15 s; after a restart over 45 s | Fake for the first part, live for both |
| **No hook** | Esc, API error, killed hook, expired hook, permission denied, 8 wakes in a row. Also suppress fetching across a restart just before and just after notice creation | Message stays queued, one notice after 5 min | typed, silent, or more than one notice | Live |
| **Contracts** | Exactly three tools; both forms of `describe`; direct `execute` without discovery, `dry_run` missing and false, foreign roles, unknown arguments, previews | Refusals; database unchanged after a preview; the rightful direct call succeeds | a preview shows or consumes something | Fake |
| **Everyone else** | Claude boss on the board, typed boss, Codex worker, also a Codex worker inside the pilot's project, against the same runs on today's version | Same results; existing tests unchanged | any change in behaviour, except that in the pilot's project a pane may be left open (2.2) | Fake and live |
| **Close** | Replacement placed before the close; failed spawn; abandoned replacement; old pane after handoff; a lost answer to "create"; each retried, after the row ended, after Herdr renewed the terminal, after a restart | Terminal still there, one manual clean-up notice, the seat shown as taken while its agent runs | any pilot pane closed, the successor's row ended while its predecessor is cleaned up, or no notice | Fake and live |
| **Rollback** | Real older programs on the real new schema; version number lowered on a throwaway copy, with an open claim, with queued mail only (include a #401 build, a renamed fetching worker whose name is taken and a typed boss), with returned mail and a boss who changed to typed or to another project; the prepared build of package 8 | An old release refuses the intact schema. Package 8 preserves the project, message, links, claims and all parts of marked returns and notices across restart and both prunes, first unread and then for 30 days after the first complete boss mark. On the disposable downgraded copy record the limits in 2.5 separately. Also try an unnamed session with its old name free, a typed boss and A44 enabled, with and without queued mail. Record the independent A44:12 advisory under 4.4 | an old release opens the intact schema, any tested build types marked mail or a warning made from a marked row, or package 8 loses mail, misroutes it, changes a receipt or hides a hold | Fake with the real older programs |

### 4.2 Step 0: the live facts, and the versions
**What is fixed for it.** Claude Code **2.1.358**; the boss's wake was seen on 2.1.356, so it is tried again. One named Linux kernel, recorded with the results, x86_64, daemon and panes in one PID namespace. Herdr **0.9.5**, protocol 22. Another Claude build or kernel means step 0 again.

**The recipe, the same for every row**
1. **Place.** A Herdr server of its own with its own state; one empty folder `<dir>` as the repository; a separate, empty Claude configuration, signed in by the operator; the two environment settings that spawn gives, `CLAUDE_CODE_DISABLE_AGENT_VIEW=1` and `CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION=0` (HA `internal/workforce/spawn.go:577-578, 740`). No real project, no real mail.
2. **Launch.** A driver makes a tab, notes its shell, writes down what it will ask, and calls Herdr's `agent.start` with kind `claude`, as spawn does. It never starts Claude itself. Herdr takes `claude` from the shell's path, so the observer checks that the program file seen is the pinned build. The arguments, with a new `<launch>` for each start: `--name step0 --model <model> --strict-mcp-config --mcp-config <A> --settings <B> --allowedTools mcp__aworkforce__search,mcp__aworkforce__describe,mcp__aworkforce__execute` ([CLI reference](https://code.claude.com/docs/en/cli-reference), DOC). `<model>` is the cheapest Claude model that gives a fair result, named with the results.
3. **Configuration.** `<A>` and `<B>` as below. The `PreToolUse` entry is there in row 6 only. Row 3 also allows `Bash`, and row 11 `Write`, so that no permission dialog spoils the try.
4. **The stand-in**, one program `step0`: `helper` has the three tools, invented messages, and the keys, claims and receipts of 1.9 in a file; `report` passes on what `SessionStart` says; `wait` ends with code 2 when told to; `ticket` fetches a ticket and puts it into the call; a verifier, apart from them, accepts or refuses tickets.
5. **The observer** is another program, started from another terminal before the launch. It believes nobody. On each connection it takes the PID from the kernel, and reads parent, start time, program file, a hash of the arguments and the connections from `/proc`. It takes the conversation from the transcript that Claude writes in its configuration folder, never from the hook under test. If a call cannot be found there with its session, row 6 cannot pass.
6. **Records.** One line for each try, failed ones too: row, number, launch, the observer's facts for shell, agent and caller, the session, question, answer, verdict. Times are milliseconds since boot, from one clock. No raw arguments. The owner gets the lines with the summary.

```json
{"mcpServers":{"aworkforce":{"command":"<dir>/step0","args":["helper","<launch>"]}}}
{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"<dir>/step0","args":["report"],"timeout":10},{"type":"command","command":"<dir>/step0","args":["wait"],"timeout":604800,"asyncRewake":true}]}],
 "Stop":[{"hooks":[{"type":"command","command":"<dir>/step0","args":["wait"],"timeout":604800,"asyncRewake":true}]}],
 "PreToolUse":[{"matcher":"mcp__aworkforce__execute","hooks":[{"type":"command","command":"<dir>/step0","args":["ticket"],"timeout":10,"onFailure":"block"}]}]}}
```

| # | Tried | Pass | If it fails |
|---|---|---|---|
| 1 | **Which Claude was started, and who starts the helper.** 10 starts; 10 more where the first Claude is ended before it is seen and the same line is run again by hand in that shell; 5 Reconnects. A sign to try: `cminflt` of the shell, the memory faults of its children that have ended ([proc](https://man7.org/linux/man-pages/man5/proc_pid_stat.5.html), DOC); a rise means that a child has come and gone | Asked and seen arguments and program agree, and the start is tied to our request, 10 of 10; the second Claude is taken for the first 0 of 10; the helper's parent is Claude itself, no shell between, 15 of 15 | **Stop.** The proof needs a new design |
| 2 | Who starts the exec-form hook: 10 times | Claude itself, 10 of 10 | **Stop** for the wake as designed |
| 3 | **Helper or stranger.** Four strangers: the wake hook, a shell command, a copy that takes the tool shell's process over with the helper's own arguments, a nested `claude -p`. Three moments: helper alive; place empty before the first registration, which the stand-in holds back; place empty after the helper ended. 5 each, 60. Beside them the rightful helper, 5 in each moment, 15 | Strangers accepted 0 of 60, by a rule written down before; rightful helper accepted 15 of 15 | **Stop.** A stranger that looks like the helper in an empty place is not a risk to accept |
| 4 | Launch record against the process before and after `/clear`, compaction, resume, fork and restart, 5 each, 25 | Each gives always the same process or always a new one, 5 of 5 | A false match, or a rightful start not recognised: **stop**. Unclear ones count as a new binding |
| 5 | In the same 25: does `SessionStart` report the change, with which ID, and how long before or after the next request | 25 of 25, the ID as in the transcript | Written down; it weighs in the question on the conversation |
| 6 | **A ticket for each call.** Let through: 20 calls with the hook working, 5 each undisturbed and after `/clear`, fork, resume. Held back: 20 with the hook killed or failing. Refused: 40 at the verifier, 10 each missing, used before, late, from another session or call | The verifier matches 20 of 20, each once, to session, binding, operation and request; 0 of 20 calls arrive without their hook; 0 of 40 accepted | The conversation cannot be proven on this build. Tickets that merely arrive prove nothing about it |
| 7 | Wake of a session that was never prompted, 5 times | A turn starts within 15 s of the hook's exit, 5 of 5 | **Stop** for the first message. A first prompt in the launch would be typed, so the question goes back to the owner |
| 8 | Wake when idle, after Esc, after an API error (network cut), with a permission dialog open, with a question form open, 5 each, 25 | Idle: within 15 s of the hook's exit, 5 of 5. No dialog is ever answered | Idle fails, or one dialog is answered: **stop**. The others are written down, and whether an older wait still ran or no new one had started |
| 9 | A running wait at Esc, `/clear`, compaction and resume, 5 each, 20: whether it survives and whether the next one takes over; how long it lives is written down beside it | Survival and takeover the same way 5 of 5 | The renewal in 1.8 is changed to fit |
| 10 | From the hook's line alone, in a fresh conversation each time, does the model search, describe, ask the status, claim and confirm, with no permission dialog; 10 | 10 of 10 | New wording, twice at most, each with all 10 again; then **stop** |
| 11 | The stand-in commits the claim, or the receipt, and drops its own answer; the helper says `outcome_unknown` within 30 s. The invented order is to write one file, which the observer watches. 10 each, 20 | The same call again, one claim, one receipt, no file before the confirmed receipt, and the file there after it, 20 of 20 | As row 10. A helper that repeats by itself would be a change of design and goes back to the owner |

Rows 1 and 3 come first; a stop ends step 0. Together 295 tries, 40 of them at the verifier without a model. Step 0 tests Claude, Herdr and Linux with stand-ins. Part 5 separates that evidence from the checks on the built daemon in 4.1.

**Results of rows 1 and 3** (28 December 2026). Both passed: 100 tries, none failed, none void. Claude Code 2.1.358 with the model claude-haiku-5-5, Linux 7.2.15-76070215-generic on x86_64, Herdr 0.9.5 on a test server of its own. An observer outside Claude took its facts from the kernel and from Herdr, and a stand-in took the place of our helper and hooks. What counts as a pass was written down before the first try and not changed. An earlier run stopped after five passes on a fault of the test rig. It is not counted; the rig was repaired and looked at again before the 100.

| Row | Tried | Result |
|---|---|---|
| 1, plain start | Claude started on request | 10 of 10 bound to the request |
| 1, swapped start | the first Claude ended and the same line run again by hand | the second taken for the first: 0 of 10. Only the shell's count of page faults from ended children told them apart |
| 1, reconnect | the MCP server reconnected | the new helper was Claude's own child and was accepted, 5 of 5 |
| 3, strangers | wake hook, shell command, a copy that replaces the tool shell, a nested Claude; each with the helper alive, before it registered and after it ended | accepted: 0 of 60 |
| 3, rightful helper | the helper Claude starts, at the same three moments | accepted: 15 of 15 |

With no helper registered, the copy had the right parent, program and arguments. Only its lack of the two Unix socket connections to Claude and its different kernel session and terminal gave it away.

**What this does not show.** The same user is no boundary: a program of that user can debug Claude or the daemon. A process that Claude itself starts directly, with both connections to Claude, in its session and with the helper's exact line, is not told from the helper; a hook or a second MCP entry set up that way would do it. Nothing here is about the conversation (row 6), our daemon (4.1) or other versions.

**The rest of the versions.** `SO_PEERCRED` and a readable `/proc` are enough; `SO_PEERPIDFD` needs a newer kernel (REPORTED) and is not required. Go 1.26.12; SDK v1.9.1; for milestone 3 nats-server v2.15.3. No build with these together was tried. The daemon accepts protocol 22 only, unless somebody overrides it (HA `internal/daemon/daemon.go:26, 281-285`, FACT). **Open after step 0:** the 15, 30 and 45 seconds, and Herdr with restore on (both live, matrix); the triggers as SQL, and the old programs against them (no live session, package 1); Rex with this design, which needs a licence decision (later).

### 4.3 Switching off, and going back
**Hold a project, at once.** `mail hold` writes the switch into the database. Every claim and every replay reads it in its own transaction, so none can slip past. Receipts and status go on for a worker that still passes the proof. Starting a fetching worker and completing a handoff are refused while the hold is on. A handoff's or a lost worker's own hold stays beside it. A restart keeps it, and so does the way back. Only `mail release` by the boss or the user ends it, never a changed setting.

**Switch off, safely**
1. Hold the project.
2. Read the list: waiting, held, claimed, uncertain, by ID and worker, without text. `mail list` reads the database alone, so it answers even when the workers cannot be reconciled.
3. Confirm or resolve the open and uncertain claims, and abort a pending handoff: the store ends no worker under one (HA `internal/store/workers.go:337-340`, FACT).
4. Retire the fetching workers, and close their panes by hand. Their mail goes to the boss's board, or is held and shown.
5. Set the project to `typed` and start new workers. Nothing typed is ever restored for a worker that fetched, and none of its old messages is ever typed to anybody.

**Go back to an older program.** Only to the build of package 8. It reads every migration in use, milestone 3's too, keeps the mark, the hold, the list, resolving, the return to the boss, the full protection in 2.5 for all marked messages, claims, links and posts while unread and for 30 days after the first complete boss mark, project filters and the open panes, and cannot fetch or start a fetching worker. It must be built and rehearsed *before* the first worker is switched, with an open claim and a pending handoff. An older release refuses the database. Do not lower the version number, and do not put an old copy of the database back: mail accepted since then would be lost.

- **If separation cannot be shown,** the project is put on hold and the boss sees the backlog. That is the default in every unclear case.
- **Mail already under way when a project is switched on:** nothing is converted. Running workers stay typed until they are retired. Only workers started afterwards fetch, and the first of them starts only when no typed send is in flight.

### 4.4 What blocks the rollout
Any one of these: a wrong reader; a byte of fetched mail, of its wake or of a notice about it in a terminal; an accepted stale receipt; a lost message; a text in a log; a rightful worker refused; mail that waits unseen; a post on another project's board; a pilot pane closed; a stop in step 0; no rehearsed way back; a project whose boss does not read the board. On the disposable copy with the version lowered by hand, record the old program's pane closures, misdirected posts and pruning losses separately under 2.5. Record there too that program's notice of a session without a name, which it makes without reading mail (A44:12). Only those four outcomes on that copy are exempt. Typing marked mail, or a warning made from a marked row, still blocks rollout on every build.

## Part 5. Decisions

**What is decided** (28 December 2026)

| # | Decided | What it means |
|---|---|---|
| 1 | The rule on the first page, as a proposal | That no pilot mail is typed already stands (1.2). This would make it the rule; the ADR stays "Proposed" and changes nothing until milestone 1 is allowed |
| 2 | The two deciding live checks run first: rows 1 and 3 of step 0 (4.2) | Done: both passed, 100 of 100 tries. The other rows wait for a further go. Step 0 writes none of our program |

**What is asked later, with the results, and what we lean to**

| Question | We lean to |
|---|---|
| May a new conversation in the same running Claude read and confirm the mail of the one before? | Yes, for the pilot: it is still this worker's own agent. If the conversation must be proven, milestone 1 waits until row 6 passes |
| May the broker, NATS, follow the first demonstration, still inside the pilot? | Yes. Mail has to work without it in any case |
| Milestone 1, at 2,100 to 3,650 program lines, although reuse of the board's way is a requirement? | Yes. Three parts are reused; the rest is what the requirements add: proof, claims, three tools, and no silence |
| May a message to a *busy* worker wait until its next receipt or the end of its turn? Today it lands in the middle of the turn | Yes, for the pilot. A person can still press Esc and write |
| When must aworkforce work without Skills: before the pilot, or after it? | After. The pilot's workers have the bundle; the gap is named in 1.4 |
| Which project goes first? Its boss must read the board, with the boss's wake hook installed. The setting and the hook are the owner's | One whose boss already does |

**Results wanted with the question on the first milestone**, in the owner's words:

> When you ask about the first milestone, show me the live check results for:
> 1. A stranger's session with the worker's name asks for its mail and is refused.
> 2. An idle worker notices a new message without anything typed. If it doesn't fetch, the message is kept and the boss is told.
> 3. What Codex workers do, and whether the same rule can work for them later.

**Evidence for the two decisions (proposed)**

| Owner's question | Before deciding whether to build milestone 1 | Before enabling a project |
|---|---|---|
| Can a stranger with the same name read? | Report rows 1 and 3. Separately run a decoy session with the same worker name. Report which processes the observer could distinguish and the stand-in's verdicts, including rightful controls | Have a live same-name decoy in a different pane call `inbox.claim` against the built daemon. Require `caller_unproven`, no text and no claim. Record the same-pane refusals and successful rightful controls from 4.1 as well |
| What if an idle worker never fetches? | Record the real wake and discovery results from rows 7 to 10. Withhold the fetch in a separate demonstration and label any queue or notice result as simulated | With the built daemon and a live idle worker, show an untyped wake, fetch and receipt for one message. Suppress fetching and queue a second message. Verify the second row stays queued, no mail or wake enters terminal input, and exactly one notice is created at the first scan after five minutes, including across restart. Show its posting and the boss's read separately |
| What happens to Codex? | Record a live typed send on the current release separately from Claude step 0. Attribute wake limits to 1.8 unless tested separately on a named Codex build. The two options in 3.4 remain unverified at both decisions | Repeat the baseline with an unmigrated Codex worker beside a fetching Claude worker. Compare delivery and boss behavior under “Everyone else” in 4.1 |

The decision to build needs the owner's explicit go after reviewing the evidence and its limits. Record missing results as unverified. If the owner requires live daemon evidence before that decision, request approval for a limited prototype and keep milestone 1 on hold. No stand-in result authorizes rollout. Enabling a project requires all applicable checks in 4.1, a rehearsed rollback and none of the blockers in 4.4.

That panes of ended pilot workers are closed by hand is not a question: it is a requirement, and neither host can close safely. It keeps their seats taken until somebody does it.

**Milestone 1, the smallest that can be tested alone**

| It proves | It leaves for later |
|---|---|
| A real idle Claude worker is woken, finds the tools, and fetches exactly its own messages, in order | A handoff started by a command (milestone 2), and its untyped first order |
| Nothing of the message or the wake is typed | Mail to Codex workers |
| Strangers, replaced processes and nested agents are refused, and the rightful worker is not | A proven conversation; a hostile program of the same user |
| A lost claim or receipt reply is repeated safely, also over a daemon restart | A broker (milestone 3) |
| A replaced worker's mail reaches the boss, and the new worker inherits none | Rex, HTTP, pooled work |
| The older programs checked cannot type this mail even after return. On the supported schema it reaches only its own project's board, including on rollback to package 8 | Work without Skills; deleting typed delivery |

Nothing is built.
