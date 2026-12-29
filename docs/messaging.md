# Messaging

`herdr-agentisan send` is how the boss and its workers message each other
(ADR-001 D8, A2, A30). The daemon queues each message in its `state.db` and
types it into the recipient's agent once. Unlike `herdr agent prompt`, a
message survives a handoff: a worker's messages wait while its handoff is
pending, then go to the session that replaces it.

## Sending

```bash
herdr-agentisan send boss "PR #72 open, CI green"
herdr-agentisan send ha-coder-2 --file "/shared/brief one.md"
herdr-agentisan send ha-coder-2 - <<'BODY'
Two lines
of body, from stdin.
BODY
```

| Recipient | Who it is |
| --- | --- |
| `boss` | Your own team's `<short>-boss` |
| `<short>-boss` | That team's boss |
| A logical id, such as `ha-coder-2` | A worker that `worker spawn` started |

The command prints one JSON object, such as
`{"ok":true,"data":{"id":"<ulid>","state":"queued","to":{"kind":"boss","id":"ha-boss"},"from":{"kind":"worker","id":"ha-coder-1"}}}`.
`to` and `from` say whom the daemon took the message to be to and from.

If the agent on an active worker's current pane loses the worker's name,
`send` still queues the message.
Both `send` to that worker and `team status` explain the delay in `warnings`.
During a handoff, let the acknowledgement transfer the name. Check status
again if the handoff just finished. After a move or restart, check again
that the session is still unnamed.
If the agent is unnamed and the name is free, you may see
`herdr agent rename <pane> <id>` with the worker's ID filled in. Check
that the current session belongs to that worker and the name is still
free before replacing `<pane>` with its current pane ID. Renaming the
wrong session can give it the worker's mail.

For an active worker outside a handoff, if herdr finds the name on
another terminal or says it is ambiguous, the daemon queues one alert
for the boss configured under the worker's recorded project. The same
waiting message does not trigger another alert after a restart.
Run `herdr-agentisan team status` and inspect the sessions. Resolve the
name conflict before using the rename command above. Mail retries
automatically. Do not resend it. See [Limits](#limits) for cases where
mail can wait silently.

When the daemon warns that mail is waiting for the boss, `warnings` includes
the count (#216). If only a worker's pane in the boss tab bears the
boss's name, the warning names the pane and worker, even for posted mail
(see [Which pane is the boss](#which-pane-is-the-boss)).
If the boss tab has an unbound agent but no pane there bears the name,
the warning gives `herdr agent rename <the boss's pane> <boss>` and leaves
the choice to you. If herdr sees no agent on a held board boss's named pane, the
warning gives no command. A shell alone or workers without the boss's name
draw no boss warning. A refusal exits 1:

| Code | Why |
| --- | --- |
| `unknown_recipient` | No live worker has the id and no team's boss has the name, or `boss` came from a pane in no team |
| `unknown_sender` | For a plain send, no pane is confirmed and `HERDR_AGENTISAN_WORKER` names no live worker. For `send --message-id` or `message status`, the daemon cannot prove the caller's pane. For all three, a pane sharing the boss's place lacks the boss's name |
| `caller_unverified` | The command runs under Codex, but not in its pane's own Codex, so its pane and `HERDR_AGENTISAN_WORKER` may be another session's: start Codex with `--no-daemon`, and run `send` outside its sandbox (A64). Nothing was queued, and the daemon was never asked |
| `too_large` | The body is over 8 KiB. Save the original in a shared file and run `herdr-agentisan send <to> --file <path>`. If you chose a message ID, [keep it](#sending-a-file-by-reference). The command reads only the first 8,193 bytes of oversized stdin |
| `bad_request` | No body, an empty one, one with a NUL, or one that is not UTF-8. Quote a body with spaces, put one starting with `-` after `--`, or pass `-` |
| `config_invalid`, `bypasses_agentisan` | The daemon could not read the shared config, or it starts an agent that skips the Agentisan bundle. Nothing was queued: fix the config, then send again |
| `herdr_failed` | A herdr call failed, finding the sender or reading the layout. Nothing was queued: send again |
| `herdr_gone` | The daemon's herdr server is gone or was replaced. Nothing was queued: run the daemon-restart action, then send again |
| `store_failed` | The daemon could not read or write `state.db`. Check the saved ID and report the uncertainty |
| `timeout` | The operation exceeded its budget. Check the saved ID and report the uncertainty |
| `unknown_op` | The daemon is a build without `send`. Nothing was queued: run the daemon-restart action, or fall back to `herdr agent prompt`, which is not durable. To a boss whose team is on the board (A74), don't fall back: wait for the daemon, since `herdr agent prompt` types into the input box the board keeps clear |
| `unsupported_version` | The daemon is another build of the plugin. Nothing was queued: run the daemon-restart action, then send again |
| `daemon_no_answer` | The command connected but got no answer (A52). This can happen when a deadline or cancellation interrupts a retry after `not_ready`. The message may be queued, and a queued message is delivered once the daemon runs again, so don't resend it with `herdr agent prompt`. If the daemon isn't running, run the daemon-restart action: a message still queued is delivered then, and one the daemon was typing when it stopped is failed at the next start, and its sender told |
| `failed` | An answer no other code names, or one the command could not read. The message may be queued, as for `daemon_no_answer` |
| `not_ready` | The daemon refused the request during startup. The command retries for up to 10 s. If the caller stops, the last refusal stands only between attempts or if the next connection failed |
| `daemon_unavailable` | No daemon answers under `--state-dir`, `HERDR_PLUGIN_STATE_DIR`, or else herdr's state directory for the plugin, from `XDG_STATE_HOME` or `HOME` (A51). Fall back to `herdr agent prompt`, which is not durable. To a boss whose team is on the board (A74), don't fall back: wait for the daemon, since `herdr agent prompt` types into the input box the board keeps clear |

## Sending a file by reference

Use `--file` once with a regular file the recipient can read at the same
absolute path. Omit the body and stdin dash. After resolving symlinks,
the absolute path must be valid UTF-8 with no Unicode control characters.
The command streams the file locally and queues one ordinary message like
this one.

`File {"path":"/shared/brief one.md","bytes":8326,"sha256":"<64 lowercase hex digits>"}`

If a send with a saved ID gets `too_large`, keep that ID for the same
order. Save the original brief in a shared file and use both flags before
`--`. If the answer was lost, check status instead of sending again.

```bash
herdr-agentisan send --message-id "$id" --file "$path" -- ha-coder-2
```

Only the reference has the 8 KiB limit. A missing, unreadable or changing
file can cause `bad_request`. Use a shorter path if the reference is too long.
Anyone reading the message can see the path and digest. The receipt confirms
queueing only. Keep the file unchanged and accessible from before sending
through delivery, handoff or return. The daemon never copies it or checks
recipient access.

The sender checks identity, size, modification time and change time. If
another process writes during the read, no check proves the bytes came
from one version. A coarse clock can hide a rewrite, and the file can
change after the last check.

Verify the exact bytes you use. For a stable file, compare `wc -c < "$path"`
and `sha256sum < "$path"` with `bytes` and `sha256`. If the file might change,
make a private copy and verify and use that copy. If either value differs
or the file is inaccessible, stop and ask the sender for a fresh reference.

## Recover a lost answer

For an order you may need to check, run `herdr-agentisan message new-id`
locally. Check for success and save `data.id` in your handoff record with
the sender, recipient, order and time **before** sending. Use a fresh ID
for each order, even for identical text. This reserves nothing.

```bash
herdr-agentisan send --message-id "$id" -- ha-coder-2 'stop after this task'
# If the answer is lost, read on the same server and database.
herdr-agentisan message status "$id"
```

A read shows the committed row's `id`, `from`, current `to`, original worker
in `returned_from` if returned, `state`, `attempts` and last `reason`. Check
the parties against your record. A reason can survive successful delivery.
A row can be `queued`, `dispatching`, `delivered` or `failed`. A board post
can be delivered with zero prompt attempts. Delivery cannot prove action.

Both commands that use the saved ID require the daemon to place the socket
peer in a unique pane. Only the sender or the current boss of the original
sending project can read the row. Older rows lack that project, so only
the original terminal or worker generation can qualify. A malformed ID
is `bad_request`. An ID still present gives `message_id_conflict` even for
identical input. A collision or reused ID cannot prove the intended body.

**Never repeat a send after a lost answer.** A read can race the commit.
`message_unavailable` covers absent, pruned and unauthorized rows. Final
rows expire after 14 days. Without a saved ID, or if the read fails or
leaves any doubt, report the order, time and uncertainty to the user.
Matching text in a pane proves nothing. Never fall back to a prompt or
drop the flag on an older build. Report failures and returns too. Wait
for the user's decision before issuing a new order with a fresh ID.

## Who the sender is

The command names the pane it runs in, once its own process lineage
confirms it, and the daemon reads who that pane is from herdr and
`state.db`:
1. the worker a live row binds to the pane's terminal;
2. else that team's boss, for a pane in its `<short>-boss` tab;
3. else the pane itself, by its terminal.

Only a plain send can fall back to `HERDR_AGENTISAN_WORKER` when the
command's pane cannot be confirmed. The named worker must have a live row.
Both `send --message-id` and `message status` require the daemon to verify
the socket peer's pane, even when that variable names a live worker.

For any send with a known sending project, including a plain send, the
daemon records the message ID and that project in `send_origins` so its
current boss can read status. Pruning the message removes that row.

Under Codex, the pane and `HERDR_AGENTISAN_WORKER` count only from the pane's
own Codex, `codex --no-daemon` as spawned workers run. On the shared
app-server both are the session's that started the daemon, so `send` is
refused `caller_unverified` there (A64).

**Your plain shell beside a named boss is now refused.** When more than one
unbound pane shares the boss's place, only the pane named `<short>-boss`
can send as the boss or check sent messages. This includes splits and a
second tab of the same name. The refusal identifies the pane holding the
name. If none of those panes has it, all get `unknown_sender`. A lone
unbound pane still sends as the boss even without the name. The boss can
also `send boss` to itself.

There is no authentication, as with `herdr agent prompt`. The daemon takes
the pane the command names, so any process of yours that reaches the
daemon's socket can claim any pane, and `HERDR_AGENTISAN_WORKER` is a claim
too.

## What arrives

- `[msg <ulid> from <sender>] <body>`: reply with
  `herdr-agentisan send <sender> …`.
- A message the daemon sends starts with `[agentisan` and takes no reply.
  `[agentisan] notices:`, then a line each, is what your team's workers and
  GitHub did (ADR-001 A44): a boss that is away gets one such notice, which
  grows until it is typed, and past 8 KiB its first line counts the oldest
  lines cut, `[agentisan] notices (3 earlier dropped):`. It keeps its place
  in your inbox as it grows, so a line in it can be newer than a message
  typed after it.
  `[agentisan] Mail for <worker> waits.` is a separate alert. It names the
  worker and gives recovery steps without quoting the held message.
  After a claim, the first slow or unavailable check is normally quiet.
  A quiet requeue for a missing name or a handoff that began after the
  poll uses up that retry. One slow check can then trigger an alert
  even if the message arrives on the next pass.
  A missing name stays with the separate `name_missing` notice (#393).
  `[agentisan] message <ulid> to <recipient> may not have been delivered
  (<reason>); resend if needed: <body>` means its prompt timed out, failed
  after the text may have been typed, or the daemon stopped mid-prompt. Such
  a message is never retried. Report the uncertainty and wait for the
  user to authorize any new order.
- A retired worker's queue goes to its boss, as
  `[msg <ulid> from <sender>, originally to <worker>] <body>`, and a
  message the daemon sent it as `[agentisan] originally to <worker>: <body>`.
- The body is typed with CR and CRLF as LF, and with every other control
  character but LF and TAB left out.
- A text that ends on a word starting with `@` or `$` is typed with one
  space after it, so Codex opens no file or mention popup to take the
  Enter. Claude and Codex trim it.
- The header in front of a body, `[msg <ulid> from <sender>]` with or
  without `, originally to <worker>`, or `[agentisan] originally to
  <worker>:`, doesn't hide an `item:` line that opens the body: `report
  turn` reads it there, so a dispatch can send its item first (A42). A
  Codex steer (below) runs Codex's UserPromptSubmit hooks when the turn
  takes it, so `report turn` reads its `item:` then (Codex 0.163.0). One
  that opens a resend notice's quoted body is not: the notice's own words
  come first on that line.

**On the board (A74).** If your team's `notices.delivery` is `board` and
Claude is remembered, the daemon's notices and new
messages sent to you are posts on your board. A worker's, a pane's or
another boss's are on the `team` channel, kind `post`, the post's id the
message's; a `returned` one has, as its subject, the worker it was for. The
daemon's are on the `daemon` channel: `undelivered`, its subject the failed
message's id, a body over 8 KiB in parts. `send` returns a queued ID. The
post follows in the next pass, within a few seconds; a backlog goes in
batches of 100, in passes back to back. Run `herdr-agentisan
board wait` in the background, and `board read` when it ends.

A project's boss has one active wait across all its panes. Starting another
ends the earlier wait with `superseded`. Each dashboard pane and each
other project's boss keep their own waits.

A `board wait` places its caller again before it answers with counts or a
timeout. If its pane has moved to another project, or another pane has taken
the boss's name, it answers `not_allowed` and says the caller's place changed,
with the pane that holds the name. Once that pane waits too, the old wait ends
with `superseded` instead. If herdr cannot say in time where the caller is, the
wait answers as if nothing changed. Two cases differ: a `--skip` wait with
posts to check can answer `not_allowed` without that reason unless the
new pane waits, and a `--wake` wait that times out is not placed again.

With the wake hooks installed (README, "The team board"), `board wait --wake`
waits behind the boss's own wait. Neither ends the other. Each running Claude in the boss's place, with its mail on the board, gets one hook wait, identified by `CLAUDE_PID` and the process start time.
If either is unavailable, the hook uses the session ID. A new hook in the
same process replaces the old one across `/clear`, compaction and resume.
Any wait ends when its command is killed or its client closes its sending
side (`daemon_gone`).

A boss can skip CI passes and approvals while waiting for other posts.

```sh
herdr-agentisan board wait --skip ci_passed,approved --timeout 100m
```

Choose `ci_passed`, `approved` or both on each call. Leave out any signal
you need to act on. For example, use `--skip ci_passed` to wake on the
first thumbs-up. Only single posts by the daemon on its own channel
qualify. Every part of a split post wakes the boss. So does every
`turn_ended` or `ctx_soft` notice, since either can carry a worker's
only report. A duplicate or any kind besides `ci_passed` and `approved`
is refused before it can replace an active wait.

This wait starts at the boss's mark and refuses `--after`. It marks
routine-only pages read and keeps waiting. On the first page with matches
it prints those posts oldest first, then marks the page seen through
`through`, its last inspected sequence. The counts and mark describe the
page before that acknowledgement. `more` counts posts beyond the page.
Run the same wait again to pick them up. Use `board peek --after 0` to
review retained posts, paging with the last sequence returned.

Exit 3 means the timeout elapsed. Restart the wait. A lost reply or failed
output can leave matches unread. If marking seen fails after output, the
command exits 1 and the mark is uncertain. Check it with `board peek` and
deduplicate by post ID on retry.

Direct notices post in batches of 100, with long bodies split and one
`undelivered` post per refusal. A typed claim or undrained queue sends
the flush to a fresh inbox row for dispatch under A74.

## Which pane is the boss

The daemon looks for an agent named `<short>-boss` in the `<short>-boss`
tab. A pane labelled as a dashboard never counts, even under that name.
If the latest poll ties the pane to a worker, even one still starting, or
cannot rule a worker out, the daemon skips it for typed boss mail and for
remembering the boss's agent (#264, #370). After herdr renews its terminals,
in a live handoff or a restart, the daemon proves a worker's pane by the shell
it recorded earlier. While that check cannot finish, the pane is held. A worker
with no shell recorded and no listed terminal holds only its old pane ID, and
only if the last reconcile could not mark it lost or its handoff was pending.
Once it is lost, that worker holds no pane (see the limits).
Ordinary `board` commands there fail with `not_allowed`, `herdr_failed`
if a lookup fails, or `not_ready` if the poll has no model or cannot rule a
worker out.

A real boss in a worker's pane faces the same limits. Mail waits unless
the team uses the board and the daemon remembers Claude. Then mail still
posts. In the boss tab, `team status` and `send` to the boss name the pane,
and the worker if it is proven, with a count for waiting mail or an access
warning for posted mail. While a check keeps failing, the wait has no limit.
If a poll could not list the panes, workspaces or tabs, the warning about a
possible worker can be missing until the next good poll.
If the worker is in its own tab and the boss is unnamed, the boss warning
gives general rename advice for waiting mail and stays silent for posted
mail. A warning about the worker's own name is separate.

**Remove the boss's name from the old pane first.** Start the boss in its
own pane in the same boss tab and give that pane the name.

The daemon checks the latest poll before each typed boss message. If herdr
fails to list panes, workspaces or tabs, the rest wait for a good poll.

### Known limits

- After the name moves, mail can reach the wrong pane until the next poll,
  normally about three seconds. A slow poll stretches that window. A claim
  or prompt already in progress can still land. A brief socket error can
  stop polling while mail keeps going to the last known name.
- Any session in the boss tab without a worker binding can get mail under
  the boss's name, including a lost or retired worker's old session or a
  worker resumed without its mark.
- The daemon records a worker's shell in a poll after the start. If herdr
  renews its terminals before that, or the first look failed, the worker is
  normally marked lost, and mail under the boss's name can reach its pane with
  no warning.
- If that worker stays active instead, only its old pane ID is held. If the
  pane moved and has a new ID, before or during the hold, mail under the
  boss's name can reach the worker there with no warning.
- A real boss in a held pane can wait without end, for example behind a
  pending handoff. Give the name to a boss in its own pane, as above. A worker
  marked lost or retired, or a handoff that ended, only leads to a fresh check
  at the next reconcile. None of them guarantees delivery.
- If herdr's agent list fails right after it renews its terminals, before a
  pane is first held, a worker there can read the board as the boss until a
  reconcile succeeds.
- If another project takes over the short code, its boss gets waiting mail.
- If the model includes a boss pane in the tab, any session there can read
  through the foreground dashboard as the user. Once the poll sees both
  panes, only the named boss can read or wait as the boss. The other
  pane's wake hook ends. If someone renames that session while it is idle,
  it gets a new hook after its next turn. If the name is free, outside the
  boss's place or on a bound worker, all unbound panes there can read.
  The poll must rule out a worker in the reader's pane first. If the name
  lookup and a fresh agent list both fail, a pane can read unless the poll
  saw another unbound agent there. See [the board](../README.md#the-team-board).
  With a shared Codex app-server another session can open the dashboard
  and mark the boss's posts read.

## A recipient that is working

The daemon doesn't wait for the recipient's turn to end: herdr types a
message into a working agent at once (ADR-001 A30). `delivered` means the
agent's input took the text, not that the agent has acted on it.

- A Codex agent takes it into its running turn as a steer, and reads it
  at the turn's next step, once its current tool calls return, so the
  turn can change course before it ends. Codex may first list it under
  "Messages to be submitted after next tool call", then shows it in the
  transcript as your message. During a review or a compaction it holds
  it under "Messages to be submitted at end of turn" instead.
- In the live check (Codex 0.163.0) the two ended as one turn: the boss
  hears of one turn's end, and the stage comes from that turn's last
  message.
- A message meant for after the current task says so: "when you finish
  the current task, …".

## Pane senders

A pane outside the boss's place with no bound worker sends as its terminal.
Its messages arrive `from` the terminal's id, which `send` does not take as a recipient.
The daemon types its notices into that pane while an agent runs there. They fail, with
no further notice, when the pane has closed, or after an hour when no agent
runs in it. A herdr live handoff or restart gives every pane a new terminal,
so a pane sender's pending notices fail then.

## Limits

This is an interim improvement of typed delivery. It does not supersede ADR-002 (proposed, #398).

- Before each worker prompt the daemon looks up the name and checks its
  terminal against the active worker record. The check has 250 ms. If it
  cannot verify the binding, the message stays queued. A completed handoff
  or a move with the same terminal can pass before the next poll.
  A stranger keeping both name and terminal still passes. The name can
  also move between the check and the prompt, or a dialog can take the text.
- **Renamed project and a stranger.** A project rename can leave the old
  name on the worker record and message. If another terminal takes the
  worker's name and the old project has no configured boss, the mail
  waits silently. The new project's `team status` excludes mail sent
  under the old name. If the old name is no longer configured, you
  cannot query it either. The rename alone does not block delivery.
- **No lookup answers.** When the poll holds mail before a delivery
  attempt and every `agent.get` fails or times out, the message stays
  queued without a binding alert. Checks continue across restarts.
  Once herdr answers and the poll confirms the right worker, the daemon
  delivers the message. If herdr finds a stranger on another terminal,
  the daemon alerts the configured boss once and keeps the mail queued.
- **Unanswered alert.** If herdr does not answer the prompt that types
  the alert to the boss, the daemon cannot tell whether it arrived.
  It never repeats that write (A2). The original message stays queued
  and its marker prevents a second alert. Board delivery avoids this
  typed write. For either delivery mode, run `team status` to check
  `data.waiting_mail`. A successful reply lists mail sent under that
  project name over a minute ago that is still queued or being tried,
  even during a handoff or after a restart. Each worker has one entry
  with the count, oldest message ID, queue time in UTC and reason.
  A pending handoff takes precedence over the last attempt. The entry
  clears when no such messages remain. Checking status sends nothing
  and shows no message text. Do not resend waiting mail.
- **Slow herdr.** A lookup taking more than 250 ms counts as unanswered.
  While every lookup is late, even the right worker waits. Repeated
  failed checks after a claim trigger one alert. If the poll already
  holds mail for a stranger, no binding alert goes out until herdr
  answers in time.
- A worker `worker spawn` did not start has no logical id the daemon knows,
  so `send <worker>` is refused. Use `herdr agent prompt` for it.
- A Codex worker in a network sandbox cannot reach a Unix socket. A coder,
  qa or precheck worker starts with full access (`danger-full-access`) and
  is not in one, unless its command chooses another sandbox; a review worker
  starts `read-only` and any other type runs in Codex's own default
  (`workspace-write` for a trusted folder), so those are (ADR-001 A59).
  Such a worker receives messages but cannot send them: `send` answers
  `daemon_unavailable`, saying the sandbox is why and to ask the boss
  (ADR-001 A25), and the boss reads its turns from the daemon's notices.
- A delivered or failed message is kept 14 days.
