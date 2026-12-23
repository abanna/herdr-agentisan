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
  or `team up` started.

Per herdr-agentisan's docs, the sender is taken from the pane the command runs
in: a worker's row, else the team's boss place, else the pane's terminal. A
message from a plain pane cannot be answered by name.

## Body

- **Size.** At most 8 KiB (8192 bytes). A longer body is refused with
  `too_large` and nothing is delivered. Use a shared file for long bodies.
  Use examples without IDs only for non-orders, including
  `herdr-agentisan send <to> --file <path>`. For every order sent by file,
  even after `too_large`, use the saved ID with `herdr-agentisan send --message-id <id> --file <path> -- <to>`.
  With `--file`, omit the body and `-`. The daemon sends a reference. Leave the
  file unchanged and readable at the same path. The recipient checks the
  absolute path, byte count and SHA-256 against the message.
- **Stdin.** A body of `-` is read from stdin, which suits multi-line text:
  `herdr-agentisan send ha-coder-2 - <<'EOF' ... EOF`.
- **A body that starts with `-`** goes after `--`.
- **Refused as `bad_request`** (per herdr-agentisan's docs): an empty body, a
  body with a NUL, a body that is not UTF-8.

## Keep an ID before sending

Run `herdr-agentisan message new-id` and record the successful `data.id`
with the order before `herdr-agentisan send --message-id <id> -- <to> <body|->`.
After a lost answer, use `herdr-agentisan message status <id>` on the same
server. The sender or its sending team's boss can check the parties, route,
state, prompt attempts and last reason. Check `returned_from` for a return.
A read can race the send. An unavailable row, conflict, missing ID or
uncertain ownership leaves the order unresolved. Report it to the user.
Never repeat the send. Give each separately authorized order a fresh ID.

## Delivery

`send` answers with a queue receipt, `{"ok":true,"data":{"id":…,"state":"queued",…}}`:
the daemon holds the message, which does not mean it arrived. Per
herdr-agentisan's docs, the daemon then types it once into the recipient's
agent pane through herdr's `agent.prompt`, prefixed `[msg <id> from <sender>]`.
That line, with the receipt's id, is the receiver's message. A retired
worker's undelivered messages return to you; nothing holds messages to a
boss across a manual shift.

- `delivered` means the recipient's input took the text. It does not mean the
  recipient acted on it.
- A recipient that is working receives the text as soon as its pane takes
  input, even in the middle of its turn.
- A boss in board mode (ADR-001 A74) receives its messages as posts on its
  team's board instead, read with `herdr-agentisan board read`. They are held,
  never typed, while the daemon has not seen that boss's agent.

## After sending to an idle worker

Look at the worker's pane (`herdr pane read <pane> --source visible`, read
only): it shows whether a turn is running, not which message started it.

## Failures

- After an unknown outcome (an interrupted command, a result that is not a
  JSON object, or a code not among send's refusals in
  [Read the result](../SKILL.md#read-the-result)), the message may be queued
  already, and no body you see shows which message it belongs to: follow
  [After an unknown outcome](../SKILL.md#after-an-unknown-outcome) and do not
  resend. Never use `herdr agent prompt`, which would type another copy.
- Do not message a role through `herdr agent prompt` at all; `send`, through
  the daemon, is the way to message.
- Which codes are send's refusals: [Read the result](../SKILL.md#read-the-result).

## From a script

From a script save the ID first and use `herdr-agentisan send --message-id "$id" -- <logical-id> '<body>'`, or pass `-`
and supply the body on stdin. On an unknown outcome follow the same rule: do not
resend.
