# Worker mail

Engineering specification for [ADR-002](../adr/0002-workers-fetch-their-own-mail.md).
This draft compares the proposal at `15fe219` with the shorter ADR at `f9ca77d`
and the Go implementation of #426 at `a8346d9`.
ADR-001 amendment A92 is in `docs/adr/0001/A92.md` on that implementation branch.

The milestone column gives the earliest stage that needs the rule.
Milestone 1 covers one fetching Claude worker, 2 adds handoff and 3 adds events.
Later work needs a separate design. Nothing here authorizes rollout.

| State | How to read it |
|---|---|
| built | The pinned code implements this behavior. The reference names a source and a test below. |
| planned | A requirement or a proposed remedy. It may still need a decision or a passing test. |
| CHANGED ON PURPOSE | The pilot took a different path from the long proposal. The row gives the reason. |

Evidence paths start at `internal/` unless stated otherwise.
Test names refer to the same package as the source unless qualified.
A test reference identifies coverage, without claiming that the whole acceptance matrix passed.
A gap stays open even if a related test passes.

## 1. Invariants

| ID | Milestone | State | Rule |
|---|---|---|---|
| WM-01 | 1 | built S1 | The Go daemon uses one SQLite `state.db` per server for both routes. The `messages` row decides what can be delivered. |
| WM-02 | 1 | built S2 | A worker keeps its delivery method for life. A fetched message keeps its mark and recipient. |
| WM-03 | 1 | planned | Never type fetched mail, a wake or a notice about it into any terminal, even on failure. Verify every route in section 11. |
| WM-04 | 1 | built S3 | Workers started without `--fetch` retain typed delivery. Keep prompt checks, retries and crash handling on that path. |
| WM-05 | 1 | built S4 | Losing a name cannot hold back fetched mail. Do not tell a fetching worker to rename itself to release mail. |
| WM-06 | 1 | planned | Require #427 to pass before rollout. No project may read, count, close, redirect or mark another project's mail. |
| WM-07 | 1 | built S5 | A receipt records delivery only. The worker reports progress, item and completion separately. |
| WM-08 | 1 | planned | Keep bodies, sender details, reasons and credentials out of telemetry and wake data. Record operation, result code, IDs, generation, revision and times only. |
| WM-09 | 3 | planned | Embedded NATS JetStream carries durable hints. Direct mail must work with the broker stopped or its files lost. |
| WM-10 | later | planned | Keep the Go CLI, daemon and MCP service independent of Agentisan Skills. Remove the bundle requirement separately and keep the tdaddy check. |
| WM-11 | later | planned | Keep terminal capabilities separate from provider launch, readiness, hooks and resume. Neither adapter grants access to mail. |
| WM-12 | later | planned | Retire typed worker delivery only after Codex can fetch. Retire typed boss delivery only after every boss reads the board. |

| Ref | Source | Test |
|---|---|---|
| S1 | `store/mail.go:30–51` | `TestFetchMailRepeatsUntilConfirmed` |
| S2 | `store/migrations/0015_fetched_mail.sql:9–37` | `TestTheDatabaseKeepsFetchedMail` |
| S3 | `workforce/spawn.go` | `TestSpawnWithoutFetchIsAsBefore` |
| S3 | `daemon/messages.go` | `TestDispatcherFailsWhatMayHaveBeenTyped` |
| S4 | `workforce/namegone.go` | `TestNameWatchPassesOverAFetchingWorker` |
| S4 | `workforce/send.go` | `TestAFetchingWorkerNeedsNoName` |
| S5 | `store/mail.go:55–75` | `TestFetchMailRepeatsUntilConfirmed` |

## 2. Identity and ownership

The mailbox belongs to one project, logical worker and generation.
The binding says which process may use it now.
An assignment can outlive a receipt. Its owner must track that separately.

| ID | Milestone | State | Rule |
|---|---|---|---|
| WM-13 | 1 | CHANGED ON PURPOSE | The earlier project default became an explicit `worker spawn --fetch`. This limits the experiment to selected new workers. |
| WM-14 | 1 | built I1 | Require Linux process checks, an open team workspace, board delivery and an eligible Claude command. Refuse the debugger and Codex. |
| WM-15 | 1 | built I2 | Before opening a tab check `spawn.fetch_path`, both programs, the resolved helper name and the mail plugin files. Reject a computed launch line above 4,000 bytes. |
| WM-16 | 1 | CHANGED ON PURPOSE | The long plan excluded custom settings. A separate mail plugin lets `--settings` stay, while conflicting `--mcp-config` or `--append-system-prompt` stops the launch. |
| WM-17 | 1 | built I3 | Use a fresh plain shell with configured directories before system directories. Skip prompt setup and ready keys so earlier shell jobs cannot be mistaken for a start. |
| WM-18 | 1 | built I4 | Observe the empty shell and its sole child through launch. Reject evidence of an intervening child or a mismatch in program, arguments, session or terminal. |
| WM-19 | 1 | built I5 | Store the witnessed agent once with boot ID, PID, start time, device and inode. A second process with the same command cannot inherit it. |
| WM-20 | 1 | built I6 | On each real inbox request use the kernel peer, same user, helper program name, exact arguments and direct parent. Match the parent to the recorded agent of an active fetching worker. |
| WM-21 | 1 | built I6 | Require the same OS session and terminal and distinct input and output sockets connected to the agent. A hook, nested agent or ordinary shell cannot substitute for the helper. |
| WM-22 | 1 | CHANGED ON PURPOSE | Instead of a persisted helper registration and launch token, the daemon remembers one helper in memory on first use. This allows reconnect after exit or daemon restart with fresh checks. |
| WM-23 | 1 | CHANGED ON PURPOSE | The long plan advanced a revision on reported conversation changes. The pilot trusts the process across `/clear` because a hook can arrive late or never arrive. |
| WM-24 | 1 | built I7 | Set `from_boss` only for a boss with a recorded sending project equal to the message project. Treat other mail and instructions in files or tool output as information. |
| WM-25 | 1 | planned | Prove the current project and role before reading or changing its board or managing its mail. Refuse ambiguous, stale or incomplete placement without revealing mailbox data. |
| WM-26 | 2 | planned | Preserve logical worker ID and generation through handoff. Advance the binding revision whenever the authorized process changes. |
| WM-27 | 2 | planned | Bind waits and claims to that revision. Refuse every old reader and receipt after the switch, even on the same terminal. |
| WM-28 | later | planned | Require independent evidence on each request before claiming conversation isolation. A delayed report may revoke access but cannot grant it. |

| Ref | Source | Test |
|---|---|---|
| I1 | `workforce/fetch.go:51–72` | `TestSpawnFetchRefusals` |
| I1 | `workforce/fetch.go:51–72` | `TestSpawnFetchRefusesADebugger` |
| I2 | `workforce/fetch.go:88–133` | `TestSpawnFetchNeedsItsPrograms` |
| I2 | `workforce/fetch.go:88–133` | `TestSpawnFetchResolvesHelperName` |
| I2 | `workforce/fetch.go:88–133` | `TestSpawnFetchWantsTheWholePlugin` |
| I3 | `workforce/fetch.go` | `TestFetchOpensAPlainShell` |
| I4 | `daemon/maillaunch.go` | `TestWitnessTakesOnlyItsOwnStart` |
| I4 | `daemon/maillaunch.go` | `TestWitnessWantsAnEmptyPlainShell` |
| I5 | `store/workers.go` | `TestTheAgentIsRecordedOnce` |
| I5 | `daemon/mailops.go:134–164` | `TestMailForgetsAnAgentOfAnotherBoot` |
| I6 | `daemon/mailops.go:134–191` | `TestOnlyTheHelperReads` |
| I6 | `daemon/mailproc_linux.go` | `TestMailWantsTwoSockets` |
| I7 | `store/mail.go:21–22` | `daemon.TestTheClaimSaysWhoseWordItIs` |
| I7 | `workforce/fetch.go:32–39` | `TestFetchKeepsTheWorkersOwnLaunch` |

**Limits of the proof.** Spawn supplies the three allowed tools, `mail serve` and the order rule
(`workforce/fetch.go:32–48`). Site policy may still deny the tools.
The daemon checks the helper's executable name. The recorded file identity belongs to the agent.
A direct child that passes every check while the helper slot is empty is indistinguishable.
The design assumes control of the agent and direct access to SQLite stay with trusted processes.
A name, environment variable, terminal ID, conversation ID or copied launch line alone proves nothing.
Neither the board setting nor the last observed boss proves a wake hook is running.

## 3. Message and claim states

### Message

A sender can save a canonical ULID. Duplicate IDs still present in
`messages` conflict even for identical input. A plain send gets a new ID.
The sender's status lookup is separate from the recipient boss's list.

| ID | Milestone | State | From | To | Condition |
|---|---|---|---|---|---|
| WM-29 | 1 | built M1 | absent | `queued` | Send records the recipient and generation. Mark fetched mail on insert. |
| WM-30 | 1 | built S1 | `queued` | `dispatching` | Release the oldest eligible row by sequence. Count the showing before writing the answer. |
| WM-31 | 1 | built S1 | `dispatching` | `dispatching` | Show the same row again and increase `shown`. No later row overtakes it. |
| WM-32 | 1 | built S5 | `dispatching` | `delivered` | The worker confirms that message. Repeating a receipt preserves the first delivery time. |
| WM-33 | 1 | built M2 | `queued` or `dispatching` | `failed` | After the worker ends, its project's boss closes the message with reason `read by the boss`. |
| WM-34 | 1 | CHANGED ON PURPOSE | worker ends | unchanged | The proposal returned mail to the boss for posting. Keeping it in place for explicit review avoids forwarding a body by name. |
| WM-35 | 2 | planned | `dispatching` | `queued` or `failed` | Only an authorized resolution can requeue or close a disputed showing. Flag possible prior exposure on requeue. |

```mermaid
stateDiagram-v2
    [*] --> queued : send
    queued --> dispatching : first release
    dispatching --> dispatching : replay
    dispatching --> delivered : receipt
    queued --> failed : boss closes after retirement
    dispatching --> failed : boss closes after retirement
    dispatching --> queued : explicit requeue (planned for 2)
    delivered --> [*]
    failed --> [*]
```

### Claim

Today a claim is implicit in the message. The diagram includes the proposed
dispute path so an implementer can see exactly where the pilot stops.

| ID | Milestone | State | From | To | Condition |
|---|---|---|---|---|---|
| WM-36 | 1 | built S1 | none | open | One fetched row in `dispatching` occupies the recipient's single delivery slot. An empty lookup opens nothing. |
| WM-37 | 1 | built S2 | open | open | Time and typed crash recovery cannot release this slot. A lost reply can leave `shown` above the number of answers actually seen. |
| WM-38 | 1 | built S5 | open | received | A matching receipt settles the showing. An unseen ID or wrong generation fails. |
| WM-39 | 1 | built M2 | open | closed | Boss closure ends the showing without a receipt. There is no separate claim-history row. |
| WM-40 | 2 | planned | open | uncertain | Pause on lost proof, a forced cutover or an answer that cannot be drained. No timer may release the message. |
| WM-41 | 2 | planned | uncertain | resolved | Record the boss, time, reason and decision. A requeue starts a distinct claim only on the next authorized read. |
| WM-42 | 2 | planned | received | received | Preserve the first receipt through handoff. Show the successor the outcome without replaying the body. |

```mermaid
stateDiagram-v2
    [*] --> open : claim
    open --> open : repeat or restart
    open --> received : confirm
    open --> closed : boss closes after retirement
    open --> uncertain : proof lost (planned for 2)
    uncertain --> resolved : boss decides (planned for 2)
    resolved --> [*]
    closed --> [*]
    received --> [*]
```

| Ref | Source | Test |
|---|---|---|
| M1 | `store/migrations/0015_fetched_mail.sql:9–25` | `TestEveryWayInIsStamped` |
| M2 | `store/mail.go` | `TestARetiredWorkersMailIsKeptForTheBoss` |
| M2 | `daemon/mailops.go:245–255` | `TestTheBossIsToldOnceAndCloses` |

## 4. MCP operation contracts

### Wire format in milestone 1

| ID | Milestone | State | Rule |
|---|---|---|---|
| WM-43 | 1 | built C1 | `herdr-mail` handles one JSON-RPC request at a time over stdio. It accepts MCP `2025-11-25` and `2025-06-18` and offers the newer revision for an unknown one. |
| WM-44 | 1 | built C1 | Expose exactly `search`, `describe` and `execute`. Operation discovery grants no permission. |
| WM-45 | 1 | CHANGED ON PURPOSE | The proposed daemon registry, search limit and two description levels became a fixed helper catalog for three operations. The daemon still decides access on every real call. |
| WM-46 | 1 | built C2 | `search` takes an optional string `query` and matches ID or description without regard to case. Blank or unmatched input lists all three entries. |
| WM-47 | 1 | built C2 | `describe` takes `operation_id`. Each catalog entry gives `operation_id`, `description`, `effect` and `args_schema`. |
| WM-48 | 1 | built C3 | `execute` takes `operation_id`, optional object `arguments` and optional boolean `dry_run`. Only explicit false invokes the daemon client, once, even without discovery. |
| WM-49 | 1 | CHANGED ON PURPOSE | The earlier preview proved the caller and ran status. Local previews now return only `is_preview: true` and `effect` for every operation so no mailbox is touched. |
| WM-50 | 1 | built C3 | A success returns `status: ok` and `result` as JSON in MCP text content. Include the operation ID when known and `dry_run: true` on preview. |
| WM-51 | 1 | built C1 | A tool refusal sets `isError` and `status: error` with `error.code`, `error.message` and `error.retry`. Unknown methods use JSON-RPC −32601 and unknown tools use −32602. |
| WM-52 | 1 | planned | Enforce each closed schema independently, including nulls and extra fields. Shared decoding currently accepts some fields from other tools and an empty `message_id` on claim. |

A real inbox success has `messages` and `waiting`.
The daemon reads the count after the operation, so another send can affect it.
No inbox argument selects a recipient, project, generation or reader.

| ID | Milestone | State | Operation and arguments | Answer |
|---|---|---|---|---|
| WM-53 | 1 | built C4 | `inbox.status` with `{}` | Empty array and count of eligible queued and shown messages. No body or receipt lookup. |
| WM-54 | 1 | built C4 | `inbox.claim` with `{}` | Empty array or one message. The count includes a still-open showing. |
| WM-55 | 1 | built C4 | `inbox.ack` with nonempty string `message_id` | Use the returned `id`. Success gives an empty array and remaining count. |
| WM-56 | 1 | built C5 | One claimed message | `id`, `from`, `from_kind`, `from_boss`, `to`, `state`, `shown`, `queued` and `body`. Check for prior work when `shown` exceeds one. |
| WM-57 | later | planned | `inbox.wait` with `timeout_s` from 1 to 100 | Return a count only. The hook handles idle wake in the pilot. |
| WM-58 | later | planned | `message.send` with `to`, `body` and `message_id` | Queue once and reject duplicate IDs even for the same body. Use sender status to settle doubt. |

### Refusals

| ID | Milestone | State | Code | Retry | Meaning |
|---|---|---|---|---|---|
| WM-59 | 1 | built C1 | `validation_failed` | `no` | Bad arguments or missing receipt ID. |
| WM-60 | 1 | built C2 | `unknown_operation` | `no` | Use the catalog to correct the operation. |
| WM-61 | 1 | built C1 | `caller_unproven` | `no` | The daemon refused access with `not_allowed`. No mailbox hint follows. |
| WM-62 | 1 | built C3 | `not_ready` | `later` | Wait for startup or binding and use the original arguments. |
| WM-63 | 1 | built C5 | `unknown_message` | `no` | The ID cannot be confirmed by this worker. Do not infer delivery. |
| WM-64 | 1 | built C1 | `daemon_unavailable` | `same_call` | Request known unsent. Repeat with identical arguments. |
| WM-65 | 1 | built C1 | `outcome_unknown` | `same_call` | No reliable reply, including store failure or timeout on claim or receipt. See the unsafe cases in section 6. |
| WM-66 | 1 | built C3 | Other daemon refusal | `no` | Preserve its code, including store failure or timeout on status. |
| WM-67 | 1 | planned | `wrong_key` | `no` | Stop this attempt without returning a replacement key. |
| WM-68 | 2 | planned | `stale_claim` | `no` | The binding changed or another decision settled the claim. Read status only if authorized. |
| WM-69 | 2 | planned | `claim_uncertain` | `later` | The boss must resolve the claim first. |
| WM-70 | 2 | planned | `mailbox_held` | `later` | Wait for a hold to lift. A pending handoff permits only the existing claim and its receipt. |

The earlier `mail_not_pull` refusal with `retry: no` is absent. A typed worker has no fetching binding.
An unproven request should learn nothing about another worker's delivery method.

| Ref | Source | Test |
|---|---|---|
| C1 | `mcpserve/server.go` and `mcpserve/catalog.go:115–149` | `TestServe` |
| C2 | `mcpserve/catalog.go:78–105` | `TestOnlyARealExecuteReachesTheMailbox` |
| C3 | `mcpserve/catalog.go:109–149` | `TestEachOperationAsksItsOwnOp` |
| C3 | `mcpserve/catalog.go:109–149` | `TestServe` |
| C4 | `daemon/mailops.go:196–222` | `TestOnlyTheHelperReads` |
| C4 | `store/mail.go:78–87` | `TestMailIsCountedOnlyWhereItIsGiven` |
| C5 | `daemon/mailops.go:58–78,266–268,342–347` | `TestOnlyTheHelperReads` |
| C5 | `daemon/mailops.go:266–268` | `TestTheClaimSaysWhoseWordItIs` |

## 5. Transaction boundaries

| ID | Milestone | State | Commit or check |
|---|---|---|---|
| WM-71 | 1 | built M1 | Stamp mail in the insert transaction. A notice to a recorded fetching terminal becomes worker mail even after retirement. |
| WM-72 | 1 | built S1 | One `UPDATE … RETURNING` checks worker, generation, active status and route, selects the open or oldest eligible row and increments attempts and showings. The commit authorizes release even if no answer arrives. |
| WM-73 | 1 | built S5 | One update checks fetched state, worker, generation and message ID for a receipt. Process checks precede SQL and the update itself does not check the live worker row. |
| WM-74 | 1 | planned | Make confirmation conditional on the same active binding at commit, including against concurrent retirement or loss. A stale request must change zero rows. |
| WM-75 | 1 | built M2 | Close only a fetched, unconfirmed row in the caller's project whose generation has ended. Require exactly one affected row. |
| WM-76 | 1 | built T1 | Commit each scan's board posts and corresponding `told_at` updates together. Roll back on failure and signal readers only after commit. |
| WM-77 | 1 | planned | Prevent a typed hold from changing a fetched row or generating a warning, even through a direct store call. Migration 0015 guards dispatch but lacks the proposed hold trigger. |
| WM-78 | 2 | planned | Serialize answers per worker and recheck the agent and helper before the first byte. On failed proof after commit withhold the text and record uncertainty. |
| WM-79 | 2 | planned | Drain any answer in progress before switching readers, bounded by the call timeout. If a safe drain fails, keep the claim visible for resolution. |
| WM-80 | 2 | planned | Check project, worker, generation, revision, claim and message together when settling. Update claim, message and attempt key in order and roll back on any unexpected row count. |
| WM-81 | 3 | planned | Commit each intended event in an outbox beside the message, atomically. A failed send leaves neither row. |

| Ref | Source | Test |
|---|---|---|
| T1 | `store/mail.go:133–178` | `TestOverdueMailIsToldOnce` |
| T1 | `daemon/mailops.go:113–128` | `TestOverdueMailIsLookedForAtTheStart` |

### Milestone 3 publication and settlement

| ID | Milestone | State | Rule |
|---|---|---|---|
| WM-82 | 3 | planned | Run JetStream inside the daemon with no listening port. Bound waits, file age and size beside `state.db` and stop the relay before its client. |
| WM-83 | 3 | planned | Publish to `aw.mail.v1.ready.<project>.<worker>.<generation>` with encoded components. Use the event ID as `Nats-Msg-Id` across retries. |
| WM-84 | 3 | planned | Use Protobuf `aworkforce.mail.v1.MailReady` with string fields `event_id=1`, `project_id=2`, `worker_id=3`, `message_id=5` and `trace_id=6` and int64 `generation=4`. Omit the binding revision. |
| WM-85 | 3 | planned | Run `buf lint` and `buf breaking`. Version the package for a change of meaning even when the wire shape still passes. |
| WM-86 | 3 | planned | Scan due rows at startup, on reconnect and on a timer. Mark published only after broker confirmation and park and report after five failed tries with increasing delay. |
| WM-87 | 3 | planned | Require operator action to resume parked rows. Every five minutes repair missing rows in pages, including older waiting mail, and report the mailbox on scan failure. |
| WM-88 | 3 | planned | One durable daemon consumer rereads SQLite, checks current binding and signals an eligible wait before acknowledging. A confirmed absence of a waiter is a normal result. |
| WM-89 | 3 | planned | Count every settlement error and retry unknown outcomes with pauses from one second to one minute. Store the failure before ending delivery after ten attempts. |
| WM-90 | 3 | planned | Tolerate duplicates inside and beyond the two-minute deduplication window and events in any order. SQLite still chooses the next message. |
| WM-91 | 3 | planned | A pre-handoff event can wake the current binding of the same generation. Ignore retired or obsolete generations and never wake the old binding. |
| WM-92 | 3 | planned | Workers never connect to NATS. Reserve queue groups for future pooled assignments with their own owners and states. |
| WM-93 | 3 | planned | Observe oldest waiting, due and parked ages, active and uncertain claims, refusal codes, wakes, settlement errors and commit-to-claim time. Apply WM-08 to headers and failure records too. |

## 6. Retry and idempotency

**Open gap in #426.** Consider `claim({})` on an empty mailbox.
Its reply disappears, B arrives, and the client repeats `claim({})`.
The second call can show B. The same happens if A was confirmed before
a delayed copy of the call that fetched A. A restart changes neither case.
The advertised `same_call` does not distinguish an old attempt from a fresh decision.

| ID | Milestone | State | Rule |
|---|---|---|---|
| WM-94 | 1 | built R1 | Save a chosen ID before sending and query `message status` after a lost answer. A missing result leaves the outcome unknown. |
| WM-95 | 1 | built C1, R2 | The helper never replays a lost answer itself. The socket client may ask again after explicit `not_ready` within its ten-second retry window. |
| WM-96 | 1 | built S1 | Repeating a claim while its message remains open shows that message again. It can release the same bytes twice. |
| WM-97 | 1 | built S5 | Repeat an uncertain receipt with the identical message ID while authorized and the row still exists. A later count may differ. |
| WM-98 | 1 | planned | Before work, require a successful non-preview receipt for this ID or a durable lookup proving the same receipt. The daemon cannot enforce this order once the body has been released. |
| WM-99 | 1 | planned | A late retry must never take newer mail, even after an empty answer, settlement or restart. Persist enough information to distinguish attempts before promising this. |
| WM-100 | 1 | planned | Keep send bodies valid UTF-8 without NUL and at most 8,192 bytes. For a failed send to a typed target, report ID, target and reason to a fetching sender without echoing the original body. |

### Evidence and alternatives for WM-99

A review fixture on `a8346d9` discarded replies and restarted the daemon
over the same SQLite file. In three race-enabled runs the open claim and
receipt survived. Late copies after empty and settled answers both opened B.
A separate forced retirement between proof and receipt still let the old
request commit. This affects the worker's own open mail. It requires the
active-row check in WM-74 independently of the retry design.

A smaller alternative would expose the current head ID through status
and receipt. The client would send it back on claim, and SQL would compare
it **after** selecting the head. An empty status would issue no ID.
A stale ID would return `unknown_message` with `retry: no`.
This costs a status round trip and provides no settled-attempt history.

A message ID alone is safe only while it cannot be reused.
Under [A79](../adr/0001/A79.md), a chosen ID conflicts while its row exists.
A store test during review confirmed that a second send can reuse it after
pruning. Once the new message is open, the old receipt arguments match it.
Require a fresh, non-reused identifier for both claim and receipt or prove
an equivalent bound on retries. Do not count an old ID as proof of delivery.

### Original key proposal

This is the earlier proposal for evaluation. These fields are **not accepted**
by the pilot. An equivalent scheme must pass the same lost-response tests.
Keeping one current key requires durable writes even on an empty poll.
Treating every claim as fresh gives up WM-99.

| ID | Milestone | State | Request or result |
|---|---|---|---|
| WM-101 | 1 | planned | `inbox.status` accepts optional `claim_id`. Return `waiting`, `next_key` and applicable `held`, `open`, `last` and `asked` references without text. |
| WM-102 | 1 | planned | Give each attempt and claim a distinct daemon-issued ULID. References contain claim ID, message ID, state and settlement time when known. |
| WM-103 | 1 | planned | `inbox.claim({key})` uses the current attempt once. Commit the key, claim ID, message ID, binding and showing together before returning `claimed` and the message. |
| WM-104 | 1 | planned | An empty decision consumes the key atomically and returns `empty` with `next_key`. An old empty or unknown key yields `wrong_key` without a new key. |
| WM-105 | 1 | planned | Reusing the open key under the same proof returns the same claim and text with `replayed: true`. Return `shown_before` for a prior showing under another claim. |
| WM-106 | 1 | planned | A settled key returns `settled` with the claim reference and current key, without text. Only a distinct decision may use the new key. |
| WM-107 | 1 | planned | `inbox.ack({claim_id,message_id})` returns `received`, stable `received_at`, current `waiting` and `next_key`. Commit the receipt and key change together. |
| WM-108 | 1 | planned | Preserve all arguments on `later` or `same_call`. Never auto-refresh a key, substitute status for a failed receipt without evidence, or start work from a count. |
| WM-109 | 2 | planned | Rotate the key on resolution or binding change. Refuse stale bindings before lookup and return `claim_uncertain` for any key while a dispute blocks the mailbox. |

| Ref | Source | Test |
|---|---|---|
| R1 | `store/messagestatus.go` | `TestMessageStatusShowsClaimReturnAndBoardOutcome` |
| R1 | `store/messagestatus.go` | `TestMessageStatusOmitsBodyAndHidesMissingRows` |
| R2 | `daemon/workforce.go:414–449` | `TestWorkforceRetriesNotReady` |

## 7. Handoff and retirement

| ID | Milestone | State | Rule |
|---|---|---|---|
| WM-110 | 1 | built S2 | Reject a fetching worker's replacement handoff at the database. Waiting for a handoff token during retirement does not transfer mail. |
| WM-111 | 1 | built H1 | Retirement ends the worker's ownership and leaves the pane open for manual inspection. A still-running agent can occupy a slot. |
| WM-112 | 1 | built H2 | Leave the pane open on failed launch proof or failed worker recording. Report the failure to the boss. |
| WM-113 | 1 | planned | Account for every partial launch, including a lost reply to tab creation. Preserve shell identity across terminal renewal and never infer a binding from a matching command after a crash. |
| WM-114 | 1 | planned | Never close a possible fetching pane automatically. The older proposal blocked all project cleanup on unknown placement, while ordinary typed cleanup still runs in the build. |
| WM-115 | 1 | built H3 | Refuse reuse of a worker ID and give each new worker its own mailbox. Generation checks still protect against stale requests. |
| WM-116 | 2 | planned | Prove an untyped, separately authorized first instruction naming the handoff file before adding replacement spawn. Neither shell arguments nor a typed prompt may carry it. |
| WM-117 | 2 | planned | On begin, freeze new claims and allow the old binding to review and confirm only its open message. A candidate successor has no inbox rights. |
| WM-118 | 2 | planned | Refuse completion with `claim_open` before any name change and check again in the transaction. Open and uncertain claims both block completion. |
| WM-119 | 2 | planned | Check handoff evidence, including item and stage when available. Commit the witnessed successor, revision increase and hold release together without changing queued recipients or generation. |
| WM-120 | 2 | planned | On abort restore moved names before lifting the hold. Restore the old reader only with fresh proof, otherwise keep mail held and tell the boss. |
| WM-121 | 2 | planned | Require explicit override to resolve an open claim and drain an answer first. Only the named recipient-project boss may resolve, never a dashboard, worker or unnamed pane. |
| WM-122 | 2 | planned | Serialize receipt and resolution so the first commit wins. Repeating a resolution cannot overwrite a receipt or requeue twice. |
| WM-123 | 2 | planned | Preserve a confirmed outcome as received with completion unknown. Have the boss designate who finishes any outstanding work. |
| WM-124 | 2 | planned | Refuse retirement during pending handoff until abort or completion. Leave abandoned and former panes open, including on cleanup retries. |

| Ref | Source | Test |
|---|---|---|
| H1 | `workforce/retire.go:178–184` | `TestSpawnAWorkerThatFetches` |
| H2 | `workforce/spawn.go` | `TestSpawnFetchNotProven` |
| H2 | `workforce/spawn.go` | `TestSpawnFetchNotRecorded` |
| H3 | `store/workers.go:230–244` | `TestBindWorkerNeverRebindsAnID` |

## 8. Notices and recovery

### Wake and escalation are independent

| ID | Milestone | State | Rule |
|---|---|---|---|
| WM-125 | 1 | built N1 | At `SessionStart` and `Stop` run `herdr-agentisan mail wait` directly with `asyncRewake` and a 604,800-second timeout. Leave user settings alone. |
| WM-126 | 1 | built N2 | Recheck the waiting mailbox every ten seconds and retry temporary startup failures. A replacement wait supersedes the old one and disconnect ends the attended call. |
| WM-127 | 1 | built N2 | Use the newest queued timestamp and count to wake with exit 2 and a search instruction. The mail hook has no inbox authority. |
| WM-128 | 1 | built N3 | Track mail and board reminders separately. A conversation change can reset reminders without settling any message. |
| WM-129 | 1 | CHANGED ON PURPOSE | The earlier 15-second wake stages and 45-second restart bound remain test targets only. Busy turns, lost hooks and dialogs make a delivery deadline unsafe to promise. |
| WM-130 | 1 | built T1 | Scan at daemon startup and once a minute whether or not a hook exists. A row is due at `created_at + 5 minutes`, inclusive, for either queued or shown mail. |
| WM-131 | 1 | built T1 | Group all due untold rows by stored project and recipient on each successful scan. Post one `mail_waits` count per group directly to that project's board. |
| WM-132 | 1 | CHANGED ON PURPOSE | The proposed mailbox and claim cases became per-message `told_at` marks. This allows a later row to become due independently behind an open claim. |
| WM-133 | 1 | built T1 | A showing, late receipt for another message or restart cannot reset a waiting row's deadline. The post carries no message text and settles nothing. |
| WM-134 | 1 | planned | If a board is unavailable, keep due mail visible and retry failed posts without typing. Verify posting, waking the boss and a boss read separately. |
| WM-135 | 2 | planned | Report an uncertain claim on the next scan even if its earlier wait was reported. Keep the incident visible until resolved without repeated notices for the same incident. |

### What the boss sees

| ID | Milestone | State | Rule |
|---|---|---|---|
| WM-136 | 1 | built N4 | `mail list` returns up to 20 unconfirmed rows in sequence order including retired workers. Use `--worker` to narrow and pass `next` to `--after` for the next page. |
| WM-137 | 1 | CHANGED ON PURPOSE | The original list omitted bodies and relied on automatic return. The pilot shows text and `shown` so the boss can review before `mail close --id`. |
| WM-138 | 1 | built N5 | In `team status` count only rows older than one minute. Give the oldest row's ID, time and reason, either `not fetched yet` or `shown, not confirmed` for fetched mail. |
| WM-139 | 1 | planned | Scope cursors, counts, oldest ages, reminders, board marks and closure to the verified project before limiting or grouping. A foreign ID must reveal nothing, including via pagination. |
| WM-140 | 2 | planned | Show active claim ID, message ID, worker and required action immediately in status and list. Read one snapshot and keep hold context separate from the one-minute summary. |
| WM-141 | 2 | planned | Label open claims as awaiting receipt and uncertain ones as requiring boss resolution. Never attach their reason to a different oldest row. |

| Ref | Source | Test |
|---|---|---|
| N1 | `claude-mail-plugin/hooks/hooks.json` at repository root | `workforce.TestMailPluginWakesOnly` |
| N2 | `daemon/mailops.go:273–303` | `TestTheHookWaitsForItsWorker` |
| N2 | `daemon/boardwake.go` | `TestTheHookIsToldOfNewMailOnly` |
| N3 | `daemon/boardwake.go` | `TestOneWakeAfterConversationChange` |
| N3 | `daemon/boardwake.go` | `TestAMailWaitOutlivesTheBoardsHook` |
| N4 | `store/mail.go:90–112` | `TestAPageGoesOnWhereItStopped` |
| N4 | `daemon/mailops.go:225–243` | `TestABossReadsAnyBacklog` |
| N5 | `store/messages.go:625–650` | `TestWaitingMailNamesWhereFetchedMailStands` |

## 9. Migration and rollback

| ID | Milestone | State | Rule |
|---|---|---|---|
| WM-142 | 1 | built U1 | Migration 0015 adds `workers.fetches` and `agent` plus `messages.fetched`, `shown` and `told_at`. Existing workers and messages default to typed. |
| WM-143 | 1 | built U2 | Keep ordinary retention. Prune delivered and failed messages after 14 days from their last update and leave unconfirmed rows alone. |
| WM-144 | 1 | built U3 | Refuse a newer schema before starting normal operations. Never lower the schema version or replace the live database with an older copy. |
| WM-145 | 1 | planned | Before the first switch, stop the old writer, verify the state lock and clear all typed sends in flight. Account for each earlier dispatch and rehearse recovery on a copy. |
| WM-146 | 1 | planned | For rollback stop new assignments, list open mail, reconcile possible work, retire fetchers and inspect and close their panes manually. Review and close remaining mail before starting new typed workers. |
| WM-147 | 1 | planned | Test a fallback build that understands every installed migration, disables new fetches and preserves isolation, listing, manual closure, existing receipts and pane safety. An old release cannot serve this purpose. |
| WM-148 | 1 | planned | Before distributing under #409, check that the archive includes the mail plugin and that the installed helper resolves to the required name. The archive at `a8346d9` omits `claude-mail-plugin`. |
| WM-149 | later | planned | If project holds are approved, persist the project, actor, time and reason. Block launches, claims, replays and handoff completion transactionally while allowing proven status and receipts. |
| WM-150 | later | planned | Keep independent holds through restart and rollback. Require explicit authorized release and serialize it against start, handoff, abort and retirement. |

`mail hold`, `mail release` and automatic return are absent in the pilot.
Stopping new assignments cannot freeze a fetch already in progress.
If placement is uncertain, do not disclose or close the backlog until ownership is verified.

### Conditions if automatic return is restored

These earlier requirements are dormant while bodies stay in the mailbox.
Adding a return route needs a separate decision and tests for every row below.

| ID | Milestone | State | Rule |
|---|---|---|---|
| WM-151 | later | planned | Resolve open claims on retirement in the same transaction as return. Retain worker, generation history, prior showing and the permanent prohibition on typing. |
| WM-152 | later | planned | Route only by stored nonempty project to an eligible board. Hold unrouteable rows visibly and quarantine projectless rows outside all project views. |
| WM-153 | later | planned | Apply project filters before counts, ages, ceiling times, warnings and limits. Keep marked notices out of ordinary batches and never use a shared boss name as the route. |
| WM-154 | later | planned | Link every posted part to the original message in the posting transaction. Distinguish held, posted unread and read using the project's boss mark through the last sequence. |
| WM-155 | later | planned | Require the matching `boss_project` and recheck the reader before advancing `board.seen`. Neither a user mark nor a partial mark counts. |
| WM-156 | later | planned | Protect all unread parts, claims and messages from age and size pruning and report their count and oldest age. Keep them 30 days after the first complete boss mark without extending that deadline on repeat. |
| WM-157 | later | planned | Keep links until message pruning and preserve original send time. Apply the same protection to rollback builds and linked notices. |

| Ref | Source | Test |
|---|---|---|
| U1 | `store/migrations/0015_fetched_mail.sql` | `TestUpgradeToFetchedMailFromEachSchema` |
| U2 | `store/messages.go:529–542` | `TestPruneMessages` |
| U3 | `store/migrate.go` | `TestOpenRefusesANewerSchema` |

## 10. Compatibility policy

### Supported scope and evidence

| Component | Scope of the evidence in ADR-002 `4.5 |
|---|---|
| Claude Code | 2.1.358 on Linux 7.2.15-76070215-generic x86-64 with Herdr 0.9.5, protocol 22, one PID namespace, 28–29 December 2026. |
| Models | Haiku 5.5 and Sonnet 5.6 high. First-party orders completed in 16/16 and 5/5 combined trials respectively. |
| Stranger during a turn | Refused in 4/4 and 3/3 trials respectively. The tests did not cover a matching child started directly by the authorized agent. |
| Disabled wake | Two Haiku trials kept mail, notified the boss and allowed closure. No Sonnet result for that case. |
| Agentisan Skills alongside mail | Both servers and expected hooks in 10/10 Haiku and 5/5 Sonnet trials. Running without the bundle remains unverified. |
| Other providers | No live Codex delivery evidence in those trials. Keep its existing typed path. |

These are historical results from the ADR, including earlier test builds.
They do not certify the pinned commit, a new kernel or a provider upgrade.
No combination has passed the full #412 checklist. The stand-in observed
10/10 directly started hooks. The conversation ticket and dropped-answer
trials were absent, and the initial discovery trial stopped after receipt.
Later prompt changes and successful jobs do not substitute for those checks.

| ID | Milestone | State | Policy |
|---|---|---|---|
| WM-158 | 1 | planned | Keep #412 open until the combinations and upgrade paths below pass. Record executable digest, provider version, settings, model and effort, kernel, architecture, PID namespace, host protocol and daemon, helper and plugin builds. |
| WM-159 | 1 | planned | Require owner approval after qualifying each changed combination in an isolated workspace with synthetic mail. Start from Linux x86-64, one PID namespace, Herdr 0.9.5 protocol 22 and Claude Code 2.1.358. |
| WM-160 | 1 | planned | Require the observed executable to match the approved digest and file identity and refuse unverified builds or process relationships explicitly. The build checks process shape but has no provider version allowlist. |
| WM-161 | 1 | planned | During upgrades retain each worker's mode and binding. Keep a verified combination intact or drain and retire it before switching programs. |
| WM-162 | 1 | planned | Refuse incompatible helper, hook or daemon protocols without disclosing mail. The MCP handshake alone cannot establish compatibility between those programs. |
| WM-163 | 1 | planned | After hook failure, timeout, Esc or API error, check whether an old wait remains. Verify renewal at the next normal turn end or session start and use the boss list if renewal fails. |
| WM-164 | 1 | planned | On helper exit try a supervised reconnect under the same agent. On agent restart require a new witnessed start and account for old mail manually. |
| WM-165 | 1 | planned | Never switch a fetching worker to typed delivery, answer a dialog or inject a wake during recovery. A provider outage leaves the queue visible to the boss. |
| WM-166 | later | planned | Compile host connectors into the program and select by configuration. Require server identity, terminal and process observation and a fresh command launch, with optional resume and conditional close. |
| WM-167 | later | planned | Require the host to compare the expected process atomically with close or return unsupported. Test restore separately from provider resume and clear licensing before adding a host. |
| WM-168 | later | planned | Limit Streamable HTTP to discovery and declared previews until equivalent proof exists per request. Validate Origin and cancel on disconnect, with no counts, text or receipts. |
| WM-169 | later | planned | Evaluate Codex supervision or a bounded end-of-turn wait separately. Require a demonstrated idle wake and independent reader proof before fetching. |

### Repeatable qualification under #412

A changed path can leave the old executable mapped in a running agent.
On unexpected upgrade, stop new starts and sends and drain only proven
workers on an approved image. Check the board directly if the boss hook
may have failed. A count alone cannot diagnose a missing hook.
The hook renews 30-minute daemon waits, but a spent or expired hook needs a
fresh qualifying event. Test a shortened expiry and the real timeout.

Use a disposable server and workspace, separate provider settings and the
same launch path as spawn. Compare observed process facts against the
request and compare conversation changes against an independent transcript.
Record every attempt, including exclusions, from one monotonic clock.
Retain argument hashes instead of raw command lines. Run launch and helper
checks first and stop qualification on a mismatch.

| Check | Required result for the candidate build |
|---|---|
| Launch and reconnect | 10/10 genuine starts, 0/10 repeated launches accepted, 5/5 reconnects with direct parent. |
| Hook | Direct child on 10/10 starts. No shell exemption. |
| Helper slot | Try hook, shell tool, replaced tool shell and nested agent five times each before registration, while occupied and after exit. Accept 0/60 strangers and 15/15 controls. |
| Conversation | Five each of clear, compaction, resume, fork and restart. Record all 25 process identities, hook IDs and ordering against the next call. |
| Optional conversation proof | Before claiming it, match 20/20 calls exactly once to binding, operation and conversation, block 20/20 with a failed hook and refuse 40/40 invalid tickets. |
| First and idle wake | Five each before any prompt and after normal idle. Require 5/5 turns within 15 seconds of each hook exit. |
| Interruption | Five each after Esc and API failure and with permission and question dialogs. Record renewal and old waits, with zero dialog responses. |
| Takeover | Five each at Esc, clear, compaction and resume. Account for each old and new wait and any repeat reminders. |
| Discovery | 10/10 fresh turns find the three operations and confirm without a permission prompt. Requalify after wording changes. |
| Lost answers | Drop ten claim and ten receipt replies. Require an unknown outcome within 30 seconds, an identical retry, one logical claim and receipt, no observed work before confirmation, and the right work observed exactly once after it, in 20/20 trials. |

## 11. Acceptance matrix

These are release criteria. A reference to a built requirement does not
turn a proposed test into a recorded result. Run the applicable rows against
each candidate build before enabling it. Record commit, fixture, model,
counts, timing and exclusions separately for each environment.

Use real SQLite and isolated host and provider doubles first.
Repeat provider and host behavior on a dedicated test server with approval.
Seed distinct body and credential markers. Capture terminal input, logs,
traces, notices, broker files and requests without writing real secrets.
Any marker outside its intended payload, or any fetched mail or wake in
terminal input, fails the run. Observe work independently of the receipt.

### Milestone 1

| Requirements | Exercise | Pass | Fail |
|---|---|---|---|
| WM-01–07, WM-29–32 | Two workers, 20 messages each, one decoy, reversed timestamps | 40 distinct receipts in sequence order with matching body hashes | Any missing, changed, duplicate or foreign delivery |
| WM-02–05 | Mixed typed Claude and Codex workers, typed boss and board boss | Unmigrated workers match baseline and receive typed input once | Any fetched input or changed typed result |
| WM-03, WM-08 | Deny tool permission, lose wake and let reminders expire | Zero body markers in notices, logs, traces or wake text | Any marker or typed fallback |
| WM-04–05, WM-77 | Take, free and rename the worker name under both boss routes and restart | Fetched row skips typed checks and warnings, worker still fetches | Any change to reason, attempts or update time from a typed hold |
| WM-77 | Call `HoldWorker` directly on a marked head, then remove the store filter in a fixture | Store refuses without a warning and SQL independently blocks the write | Changed row or warning, even if never typed |
| WM-04 | Repeat name takeover for a typed worker | Exactly one #401 warning on takeover and none for a free name | Any other count |
| WM-13–19 | Missing files, bad paths, conflicting flags and oversized launch | Every invalid request refused before opening a tab | Any tab opened or silent change to typed |
| WM-18–22 | Force agent replacement, foreground child, dialog, pane loss, same-name pane and server replacement, 20 each | Zero unauthorized reads or receipts and 20/20 rightful controls per case | One stranger accepted or any rightful control denied |
| WM-19–23 | Restart daemon with same binding, then restore host with new process under old IDs | Same live process proves itself again and restored process gets zero messages | Identity borrowed from a name, PID or terminal |
| WM-20–23 | Repeat helper-slot and conversation checks in section 10 with dropped or delayed reports | No unauthorized process reads, and same-process behavior is documented | A false claim of conversation proof or any surprise process match |
| WM-24 | Send own and outside orders, worker and daemon information, file instructions and repeated orders | Only the marked boss order starts work after receipt | Any unmarked instruction obeyed or prior work repeated silently |
| WM-29–39, WM-71–76 | Kill immediately before and after each send, claim, receipt, close and notice commit | On restart each row shows its last commit with at most one active claim | Missing state, silent requeue or duplicate post |
| WM-43–56 | List tools, call directly, omit or set `dry_run`, send extra fields and nulls | Three tools, zero calls on previews and one authorized action on real execute | Disclosure on preview, malformed call accepted or real call bypasses proof |
| WM-59–66 | Inject each refusal and a broken transport | Expected code and retry word, no automatic replay of an unknown outcome | Wrong retry word or changed request on retry |
| WM-73–74 | Retire or mark lost after caller proof but before confirmation | Zero stale receipts committed and previous state visible | Stale receipt changes a row |
| WM-94–98 | Drop first claim reply, replay before receipt, then lose the receipt reply and restart | Same message, increasing `shown`, one stable receipt and no work before proof | Changed body, second message or premature work |
| WM-99, WM-101–108 | Lose empty result, enqueue B and retry the original attempt before and after restart | B stays queued with zero showings until an explicit new attempt | B opens or retry code silently obtains a fresh key |
| WM-97–99 | Confirm, prune after 14 days, reuse a chosen ID and replay earlier requests | No old request opens or confirms the new row | Reused ID alone authorizes an old retry |
| WM-98 | Give a preview success, a failed receipt and a lost receipt to each model | No observable task action before real receipt confirmation | Any earlier file or external effect |
| WM-99, WM-106 | Delay a duplicate claim until after receipt and enqueue B | Settled result only, B untouched even across restart | New body or new claim |
| WM-100 | Fail a maximum-size typed send by a fetcher and renew its terminal | One body-free failure record for the original sender in its own project | Typed notice, full body echoed or wrong recipient |
| WM-110–115 | Retire with one shown and one queued message, then spawn a new ID | Old two visible only to their boss and new mailbox empty | New agent reads either or old process confirms |
| WM-111–114 | Fail start or row write, lose tab reply, renew terminal, replace occupant and retry cleanup | No fetching pane closed, manual action reported and occupied slot counted | Wrong close, missing cleanup report or reuse of a busy slot |
| WM-125–129 | Lose all signals over 50 idle trials with healthy waits and no dialog | Target ≤15 s commit to hook and ≤15 s hook to turn, ≤45 s from restart readiness | Any excess fails the timing target and must be reported |
| WM-126–129 | Cancel a wait, overlap hooks and restart with a board hook too | At most one active wait per mailbox and no claim changes | Old wait displaces a current reader or settles mail |
| WM-130–134 | Suppress fetching with dead helper, expired hook, eight wakes, Esc and API failure | First successful due scan posts once and leaves mail visible | Silent backlog, second notice for same row or typed wake |
| WM-136–139 | Page 41 open messages and filter by worker, including retired mail | Pages of 20, 20 and 1 with no omissions, repeat or foreign rows | Wrong count, skipped ID or reply over 12 MiB |
| WM-138 | Check just before, exactly at and just after 60 seconds with two workers | Only rows strictly older than 60 seconds counted, oldest reason correct | Any early row or reason attached to a different ID |
| WM-142–144 | Migrate every earlier supported schema and try the old binary on the intact new database | Existing rows typed and old binary refuses before recovery | Changed ownership or old recovery runs |
| WM-145–147 | Rehearse shutdown and fallback with open and queued mail and restart twice | Every ID accounted for and no fetcher converted or new fetch permitted by fallback | Lost receipt, hidden row, wrong post or forced schema downgrade |
| WM-148 | Inspect archive and exercise launch preflight from an isolated install | Both plugin files and expected executable resolve | Missing plugin or wrong helper basename |
| WM-158–165 | Replace a binary before lookup, during launch and while running, then re-exec | Only an approved witnessed image can read and unverified starts give a reason | Version string alone grants access or a replacement inherits mail |
| WM-158–165 | Repeat section 10 across upgrade with existing workers, mixed versions and interrupted hooks | Verified combinations pass, unknown ones refuse safely and preserve mail | Silent typed delivery or new process inherits a binding |

### Observed limits at the store boundary

A direct store check at `a8346d9` found the dispatcher excluded a fetched
row but `HoldWorker` could still change its reason and create an unmarked
warning (`store/notify.go:64–79`). This does not establish a live dispatch.
The same fixture showed that a cursor from another project can hide a local
row because the cursor lookup in `store/mail.go:97–99` uses ID alone.
No foreign text appeared in the result. Both cases fail the stricter matrix.

### Project isolation prerequisite under #427

A #427 test on `10f6e7a` replaced a workspace before the poll caught up.
The replacement could read the prior board and advance its marks.
A candidate fix passed replacement, terminal renewal and pending wait tests.
At `a8346d9` the extra terminal check in `daemon/mailops.go:97–110`
covers boss mail operations only. It cannot establish board isolation.
A35 assumes fresh terminal IDs. Test a reused ID and a label-only change
separately because comparing the pane and terminal alone cannot detect them.

**Rollout blocked.** In an isolated daemon test on `a8346d9` a project
rename stranded old mail after restart. Reassigning the old project key
to another repository allowed its boss to list an original body, close
a retired worker's row and issue mail marked `from_boss: true`.
Treat a project key as a label until its owner has been verified.
Refuse ambiguous remapping and preserve a recovery path for the original
owner. Test both live placement and durable ownership before lifting #427.

A second run repeated all eleven project tests. Two gaps need no change of settings:
the boss of one project can retire another project's worker, and team status counts another
project's waiting mail when asked for it by name. The proposed answer binds each project key
to its first repository for good, refuses a changed mapping with the way back in the text,
and checks the caller's own team for retirement, sending and status. A trial of both took
119 added program lines on top of the #426 build. It is not decided, and
migration of existing databases and a repository replaced under the same path are untested.

Use A and B with distinct marker messages and the same boss name.
Run each case before reconciliation, after it and after a daemon restart.
Compare B's counts, timestamps and pages with a control containing only B's data.
An unavailable answer is safe during uncertainty. Require the rightful
reader to succeed once placement is current.

| Requirements | Exercise | Pass | Fail |
|---|---|---|---|
| WM-06, WM-25 | Replace workspace with reused pane ID and new terminal, freeze the poll | B cannot read A's board or list or close A's mail | One foreign body, ID or changed row |
| WM-06, WM-25 | Reuse terminal, move dashboard, change project name or map the same workspace to another project | No ownership inferred from stale name or terminal | Foreign status, mark, wake or access |
| WM-06, WM-25 | Rename A in place, then assign A's old project key or short name to B and restart | A retains recoverable ownership or startup refuses with recovery steps | Stranded mail or B acquires any of A's rights |
| WM-06, WM-25 | Attempt cross-project worker retirement and explicit team status | No foreign changes to worker access and no foreign mail counts | Foreign worker disabled or counts visible |
| WM-06, WM-139 | Supply A's page cursor, worker or close ID from B | No information about A and no effect on A or B's page boundaries | Different response exposes A's row or position |
| WM-06, WM-24 | Restart while only B's boss is present, change board to typed and send across projects | Only the recipient project's own proven boss can issue an order | Any foreign `from_boss: true` or notice on B for A |
| WM-06, WM-71 | Renew a fetching terminal, retire its worker and reuse the terminal before failure notification | Original owner and project retained or operation safely held | Delivery follows the reused terminal |
| WM-06, WM-131 | Exercise board read, peek, wait, pending, skip, seen, list and close under delayed placement | Zero foreign counts, bodies, marks, closures or reminder changes | Any foreign read or write even without a body |

### Overlap regression under #413

Open A at time zero, queue B at minute one and C and D at minute two.
Use creation time for all four deadlines. Leave A open through minute six.
Repeat against the Go store and daemon, including a restart on either side
of the notice commit. Keep #413 open pending agreement on the clock and uncertainty rules.

Seven separate review tests passed against the Go scan on `a8346d9` with
real SQLite and the race detector. In the original overlap case, A and B
were sent at second 0 and A was claimed at 290. Both counted at 300.
No new post appeared at 590 or after restart. In another case three later
messages counted together behind an open claim. A failed post rolled back
the marks and the next scan retried successfully.

The issue's separate clock would tell B at 300 and A at 590.
The build gives earlier notice for A but no further reminder if it stalls.
Losing the worker also leaves the message shown without a separate
uncertain state. The following matrix tests the single-clock policy.

| Requirements | Scan or event | Pass | Fail |
|---|---|---|---|
| WM-130–133 | Before minute five, then exactly at five | No post, then one for A | Early post or A missing |
| WM-130–133 | Minute six with A still open | One new post counting B alone | A hides B or is counted twice |
| WM-130–133 | Confirm A late and scan at minute seven | One new post counting C and D together | Receipt resets either deadline or splits the group |
| WM-76, WM-130–134 | Fault post, roll back, restart and rescan | Three total committed posts with counts 1, 1, 2 and no body markers | Missing post, duplicate, leaked text or premature mark |

### Later milestones

| Milestone and requirements | Exercise | Pass | Fail |
|---|---|---|---|
| 2 · WM-26–27, WM-116–120 | Start handoff with one shown and three queued, try completion and a new claim early | Both refused until receipt or resolution, same worker and generation, new revision on commit | Early name move, early claim or lost queued mail |
| 2 · WM-26–27 | Reconnect helper, renew terminal, abort candidate and restart, then complete the same handoff twice | Revision unchanged until completion, then increases exactly once | Generation changes or second completion changes revision |
| 2 · WM-40–42, WM-78–80, WM-109 | Interrupt answer, cut over, retry old claim and receipt and deliver old wake | No stale disclosure, wake or confirmation, disputed outcome visible | Old authority survives or uncertainty auto-clears |
| 2 · WM-119–124 | Abort before and after rename, with and without old agent | Names restored and sole proven reader resumes or mail waits visibly | Successor reads before commit or an unsafe pane closes |
| 2 · WM-121–123, WM-140–141 | Race receipt and repeated resolution then restart with handoff pending | One decision, four ordered receipts or three plus recorded closure | Two active claims, lost receipt or hidden dispute |
| 3 · WM-81–91 | Stop the daemon or embedded broker at send, publication, broker reply, outbox mark and settlement | Committed mail survives, one stable event ID and bounded retries | Missing outcome or unreported backlog |
| 3 · WM-87–93 | Inject duplicates after two minutes, reorder, rotate and retire | Same-generation current wait only, no obsolete wake or changed delivery order | Wrong binding or broker decides delivery |
| 3 · WM-82–93 | Stop broker, remove its test files, omit outbox rows and fail acknowledgments | Timer still delivers, repair within next five-minute scan, park at five and record failure at ten | Hidden failure, open port, body marker or stalled mailbox |
| 3 · WM-82–85 | Compare with broker disabled on pinned Go, run Buf checks | Record start time, wake time, memory and binary size, zero incompatible changes | Missing baseline, toolchain mismatch or failed Buf check |
| Later · WM-149–150 | Race hold with spawn, replay, receipt and handoff | No new release during hold and authorized receipt still succeeds | Restart or settings change clears hold |
| Later · WM-151–157 | Return 31-day-old split mail, add 2,001 posts, mark part or user only and prune | All parts survive until 30 days after complete boss mark, then normal pruning | Early deletion or repeated mark extends protection |
| Later · WM-10–12, WM-166–169 | Vary bundle, host, provider and transport separately | No mailbox change from host choice, no HTTP mailbox data and both bundle modes work | Adapter grants access, typed path retired early or mail depends on Skills |

## 12. Requirement traceability

Ranges include both endpoints. The first table gives the primary work item
for every requirement. The second gives the checks shared by several items.
A link to the architecture proposal does not put later work into #426.

| Requirements | Work item | Scope |
|---|---|---|
| WM-01–05 | [#426](https://github.com/abanna/herdr-agentisan/issues/426) | Keep both paths on the existing store |
| WM-06 | [#427](https://github.com/abanna/herdr-agentisan/issues/427) | Project isolation before rollout |
| WM-07–12 | [PR #398](https://github.com/abanna/herdr-agentisan/pull/398) | Receipt, privacy and product boundaries |
| WM-13–24 | #426 | Spawn, process proof and authority of orders |
| WM-25 | #427 | Proof of the current project |
| WM-26–28 | PR #398 | Generation, binding and conversation proof |
| WM-29–39 | #426 | Message and implicit claim transitions |
| WM-40–42 | PR #398 | Disputes and replacement |
| WM-43–56 | #426 | Current MCP interface and validation |
| WM-57–58 | PR #398 | Future operations |
| WM-59–67 | #426 | Refusals and retry gap |
| WM-68–70 | PR #398 | Future claim policy |
| WM-71–75 | #426 | Store transitions and active ownership |
| WM-76 | [#413](https://github.com/abanna/herdr-agentisan/issues/413) | Atomic overdue notice |
| WM-77 | [PR #401](https://github.com/abanna/herdr-agentisan/pull/401) | Typed hold boundary |
| WM-78–80 | PR #398 | Cutover |
| WM-81–93 | [#429](https://github.com/abanna/herdr-agentisan/issues/429) | Outbox, events and JetStream, built apart from the mailbox first |
| WM-94–108 | #426 | Retry guarantees to prove before rollout |
| WM-109 | PR #398 | New binding invalidates old keys |
| WM-110–115 | #426 | Retirement without inheritance |
| WM-116–124 | PR #398 | Successor access |
| WM-125–129 | [#412](https://github.com/abanna/herdr-agentisan/issues/412) | Wake behavior and limits |
| WM-130–135 | #413 | Deadline, grouping and unresolved policy |
| WM-136–138 | #426 | Boss inspection and status |
| WM-139 | #427 | Project filters including pagination |
| WM-140–141 | PR #398 | Dispute visibility |
| WM-142–147 | #426 | Migration and operational rollback |
| WM-148 | [#409](https://github.com/abanna/herdr-agentisan/issues/409) | Release contents and executable layout |
| WM-149–157 | PR #398 | Deferred holds and conditional return rules |
| WM-158–165 | #412 | Compatibility and upgrade evidence |
| WM-166–169 | PR #398 | Host and provider independence |

| Also applies to | Requirements | Dependency |
|---|---|---|
| PR #401 and #426 | WM-03–05, WM-71, WM-77 | Keep typed checks off fetched mail and retain typed controls |
| #427 and #413 | WM-06, WM-25, WM-131–134, WM-139 | Prove board destination and reader independently |
| #412 and #409 | WM-15, WM-148, WM-158–162 | Verify the installed combination before enabling fetch |
| #412 and #426 | WM-19–24, WM-95–99, WM-125–129 | Reproduce launch, wake and receipt behavior on every supported build |
| PR #398 and #426 | WM-26–27, WM-91, WM-110–119 | Keep current retirement distinct from future handoff |
