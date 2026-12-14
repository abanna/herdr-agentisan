# Messaging with `herdr-agentisan send`

How a boss messages its workers and other bosses. A worker uses the same
command for its replies, but this skill is the boss's, so everything below is
written for you. Facts marked "per herdr-agentisan's docs" come from this
plugin's `docs/messaging.md` (ADR-001 D8, A2, A30), the native contract; the
rest come from `herdr-agentisan send --help` and from observed runs.

```text
herdr-agentisan send <to> <body|->
```

## Recipients

- `boss`: your own team's boss.
- `<short>-boss`: another team's boss, by that team's short name.
- A worker's logical id, such as `ha-coder-2`: a worker that `worker spawn`
  started.

Per herdr-agentisan's docs, the sender is taken from the pane the command runs
in: a worker's row, else the team's boss place, else the pane's terminal. A
message from a plain pane cannot be answered by name.

## Body

- **Size.** At most 8 KiB (8192 bytes). A longer body is refused with
  `too_large` and nothing is delivered. Put a long report in a file and send
  its path.
- **Stdin.** A body of `-` is read from stdin, which suits multi-line text:
  `herdr-agentisan send ha-coder-2 - <<'EOF' ... EOF`.
- **A body that starts with `-`** goes after `--`.
- **Refused as `bad_request`** (per herdr-agentisan's docs): an empty body, a
  body with a NUL, a body that is not UTF-8.

## Delivery

`send` answers with a queue receipt, `{"ok":true,"data":{"id":…,"state":"queued",…}}`:
the daemon holds the message, which does not mean it arrived. Per
herdr-agentisan's docs, the daemon then types it once into the recipient's
agent pane through herdr's `agent.prompt`, prefixed `[msg <id> from <sender>]`.
That line, with the receipt's id, is the receiver's message. The queue
survives a handoff.

- `delivered` means the recipient's input took the text. It does not mean the
  recipient acted on it.
- A recipient that is working receives the text at once, in the middle of its
  turn.
- A boss in board mode (ADR-001 A74) receives its messages as posts on its
  team's board instead, read with `herdr-agentisan board read`. They are held,
  never typed, while the daemon has not seen that boss's agent.

## After sending to an idle worker

Look at the worker's pane (`herdr pane read <pane> --source visible`, read
only) to confirm the text was submitted and a turn started. `delivered` alone
does not show that.

## Failures

- After `daemon_no_answer`, or a result that is not a JSON object, the message
  may be queued already, and a second `send` is a second message: follow
  [After an unknown outcome](../SKILL.md#after-an-unknown-outcome) and the send
  rule in SKILL.md before any resend. Never resend with `herdr agent prompt`,
  which would type another copy.
- Do not message a role through `herdr agent prompt` at all; `send`, through
  the daemon, is the way to message.
- The refusal codes are listed in this plugin's `docs/messaging.md`.

## From a script

From a script use `herdr-agentisan send -- <logical-id> '<body>'`, or pass `-`
and supply the body on stdin. On an unknown outcome follow the same rule before
any resend.
