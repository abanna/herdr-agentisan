# Portable boss continuation and waiting

This reference applies to a boss using herdr-workforce. It defines decisions
and evidence for the plugin's native commands described in SKILL.md; it adds
no daemon operation or enforcement. The scenario traces are instruction
checks, not host/provider runtime acceptance tests.

## Reconcile before deciding

Keep a small checkpoint of assigned obligations, their acceptance evidence,
remaining authorization and next dependency. Include worker/QA/review work and
an explicitly assigned merge watch; a worker's last status is not acceptance.
Do not silently discard an obligation because one command or review finished.

1. Read the newest user direction and existing pause/cancel/approval state.
   Freeze the affected scope. Never submit or clear unsent input, approve a
   pending action, or infer resume from a worker completion. Other work is
   eligible only if it is independent and still authorized.
2. Apply configured context/ownership boundaries before starting another
   action or wait. Checkpoint and use the existing acknowledged handoff
   procedure when required. Project/session policy overrides default tables;
   a policy requiring rotation at 55% must not wait for a later default level.
3. Re-read authoritative task state and current identities. Consume newly
   available evidence, including completions that predate observer setup.
   Choose `act`, `wait`, `complete`, `blocked`, `user_pause` or `handoff` using
   SKILL.md's conditions. An agreed human-review boundary can complete the
   assignment only when no further watch or delivery obligation was assigned.
4. After an action or delivered event, repeat this decision using fresh state.
   When all remaining work is protected by a user/approval wait, say so. When
   a prerequisite or supported adapter is missing, report `blocked` with an
   exact reason, responsible owner and condition for the next eligible resume.

This does not require indefinite model activity. A truthful intentional stop,
handoff or explicit blocker is different from forgetting outstanding work.

## One owned observer

Use one logical observer for this boss generation's wait set, rather than
adding a watcher for each event or leaving a background shell unowned. Record:

- **Owner and work:** team, boss generation/session, task, worker generation,
  attempt and source head/revision where relevant. A reused logical worker ID
  alone cannot identify the replacement session.
- **Source and handle:** approved event/status source, exact handle kind and
  value returned by the host, output location/cursor and completion condition.
  A process session ID, executor cell ID, task ID and PID are not substitutes.
- **Bounds:** deadline, poll interval/window, remaining polls and rearm count,
  plus how to retire this observer with the host's supported lifecycle tool.
- **Consumption:** last accepted evidence/event key and acknowledged effects
  keyed by task/generation/attempt/head and intended transition.

These are checkpoint concepts, not a new runtime schema. If a required binding
or safe ownership check is unavailable, do not invent one or cancel by a broad
process match. Report the missing capability and preserve known handles.

### Register, consume and rearm

1. Read current state, bind the wait set and choose finite bounds allowed by
   the owner policy. For example: 120 s total, at most 12 polls of up to 10 s
   each, and one observer replacement. These are example budgets, not permission
   to extend a task deadline, approval wait or configured context ceiling.
2. If nothing needs waiting, act or complete without registering. Otherwise
   register one supported observer and retain its returned handle. Immediately
   re-read state after registration, or use a documented replay/cursor contract,
   so completion between the first read and registration is not lost.
3. On completion, timeout, nonzero exit, failure or a replacement notice,
   re-read the task and current bindings before any effect. Treat a notification
   as a reason to inspect evidence, not as authorization or success itself.
4. Dedupe by the bound evidence/transition, not just message text. Read back an
   effect's acknowledgement before marking it consumed. If an earlier effect
   has an unknown outcome, never retry it: report it as
   [SKILL.md](../SKILL.md#after-an-unknown-outcome) says; a duplicate event must
   not spawn another worker, resend a review request or repeat a transition.
5. A replacement session, new attempt or source head invalidates stale work
   bindings. Retire only your own superseded observer through its supported
   handle; bind fresh identities and re-read before deciding whether to rearm.
   Never terminate a worker or another boss's observer to repair your wait.
6. Rearm only while authorized outstanding work and remaining budget justify
   it. A timed-out poll can leave the same handle running; poll that handle,
   do not start a second observer. A terminal/failed observer is not proof its
   watched work ended. Confirm retirement before replacing it. Unknown ownership
   or inability to retire safely is a blocker, not a reason to leak a second one.
7. Count every poll/rearm against the original bounds. Empty reads, duplicate
   events and timeouts do not reset them. Use the supported blocking wait/window,
   not immediate status calls in a busy loop. At exhaustion, reconcile once and
   report the blocker/resume condition or take an already-authorized handoff.
   Do not silently restart the deadline or repeat a side-effecting command.

On pause/cancel/Esc, user/approval wait or handoff, quiesce this observer using
only its owned handle where the host permits; retain any uncertain outcome.
Stopping an observer is not cancellation of its worker/task. Checkpoint pending
events without acting on the protected scope. A later authorized resume reads
fresh state and creates fresh bindings; it never replays an old completion as
permission. During handoff, record observer retirement/uncertainty and consumed
effects so the acknowledged successor takes ownership without duplicate action.

## Host adapters: inspect the active contract first

Provider names do not establish tool availability, socket access or delivery.
Read the active tool schemas and permission policy. Record the host/tool
version if exposed, or explicitly say it is unknown. Documentation describes
capability; installed definitions and an actual runtime receipt are distinct.
Do not install tools, change permissions or switch providers to make a wait fit.

### Codex: exec and poll during an active turn

Where `exec_command` returns a running `session_id` and `write_stdin` documents
empty-input polling, retain that exact session and poll with empty `chars`.
Consume a direct exit result immediately; it needs no poll. This is supported
exec/poll capability, not a blanket claim that Codex cannot background work.

Illustrative calls, only for an already-authorized observation command and a
host exposing these exact fields (placeholders below are not shell commands):

```text
exec_command({cmd: APPROVED_OBSERVATION, yield_time_ms: 1000})
  direct exit -> reconcile result
  running session_id S -> retain S
write_stdin({session_id: S, chars: "", yield_time_ms: 1000})
  still running -> same S, remaining wait budget
  exit -> inspect output and fresh task state
```

Do not send keystrokes or control characters as an observation. Some hosts
also wrap calls in an executor that yields a `cell_id` and has a matching
`wait` tool. Wait on that cell only after the executor returned it; if its
result contains a process `session_id`, keep the two handle kinds separate.
Use the tool contract actually present, not guessed names from another host.

These calls let an active model turn observe a running process. Finishing a
shell command does **not** itself restart an ended Codex model turn. A final
response, `STATUS:` line, shell backgrounding or detached process is not an
idle-wake subscription. If active polling cannot be retained, choose a valid
intentional stop/blocker or a separately accepted external adapter; do not
claim that a watcher will bring the model back.

### Claude: completion delivery only where supported

Use background completion only when the active host exposes the task handle,
output retrieval and delivery into the owning context. Retain the exact task
ID and output location, inspect the delivered result, then reconcile. If
delivery is not established, use an available authorized bounded active poll
instead, or report the precise missing capability. Do not assume a final
response or persistent shell guarantees later model continuation.

Claude Code's documentation describes background task IDs and output files;
availability and lifetime depend on host mode/settings. The current tools
reference says `TaskOutput` was removed in v2.1.277 in favor of reading the
output file. Select the retrieval tool actually advertised in the session,
not a hardcoded legacy tool. This repository has not exercised Claude
completion delivery. The herdr-agentisan team reports that a `board wait` run
in the background woke a Claude boss (SKILL.md's "Board loop").

### External idle wake and hard Stop prevention are separate work

An idle-wake adapter needs its own approved transport, exact destination and
effects, current identity bindings, user-input/pause/approval protections and
independent runtime acceptance. Without reliable evidence of those protections,
it is ineligible. This reference supplies none and grants no activation.

Asynchronous reporting is also distinct from synchronous Stop prevention.
Skill instructions alone are not a hard Stop veto. Any future enforcing guard
needs separate reviewed scope, active boss/task checks, bounded recovery and
demonstrated user-control exceptions. Do not implement hooks or enforcement
under this contract. No composer typing, Enter, simulated user input, queue
calls, provider fallback, configuration/install changes or cross-team contact
is authorized by these examples. A pause or approval wait remains effective
even when an event arrives; there is no unsolicited automatic resume.

## Scenario matrix

Review these traces against the instructions above. They specify expected
semantics, not proof that a host delivered a notification or resumed a turn.

| ID | Given / event | Required decision or evidence |
| --- | --- | --- |
| S01 | Worker/QA/review pending, independent authorized action available | `act`, then fresh reconciliation; one finished action does not finish the assignment |
| S02 | Only a worker result is needed; supported adapter available | `wait` with one owner, exact handle and finite budget |
| S03 | Result completed before registration | First snapshot consumes it; no unnecessary observer or duplicate action |
| S04 | Completion between first read and observer registration | Post-registration read/replay finds it; retire unnecessary owned observer |
| S05 | Completion after registration | Inspect exact bound result and fresh task state, consume once, choose next outcome |
| S06 | Same completion delivered twice | Dedupe acknowledged transition; no duplicate spawn, review request or status change |
| S07 | Logical worker replaced or attempt/head changed | Recheck current identities and reject stale evidence for new work. Retire only the owned observer before replacing it |
| S08 | Poll times out but handle still running | Poll same handle within remaining bounds, never register a second observer |
| S09 | Observer exits nonzero or times out with unknown command outcome | No retry: report the unknown outcome as SKILL.md says; at most remaining rearm budget for the observer, otherwise named blocker |
| S10 | Empty/duplicate events exhaust budget | No busy loop/reset; reconcile once, explicit blocker/resume condition or authorized handoff |
| S11 | Adapter missing or exact handle cannot be verified/retired | Name precise unavailable capability/uncertainty; no fabricated success, broad kill or provider-wide assumption |
| S12 | User pauses while completion arrives | Preserve event, protect paused scope, no resumed action without user authorization |
| S13 | User cancels or interrupts with Esc | Honor affected scope and observer cleanup/uncertainty; do not recreate the wait automatically |
| S14 | Unsent input, user question or approval pending | Protect user control; no submission, acknowledgement or dependent action inferred from completion |
| S15 | Configured checkpoint/rotation at 55% with outstanding work | Checkpoint at that boundary. For your own boundary, report the automatic boss handoff unavailable (`blocked`), name the missing capability, and wait for the user to authorize the team's manual shift |
| S16 | Authorized boss handoff while results arrive | Checkpoint ownership/handles/dedupe; an acknowledged successor rebinds and reconciles outstanding work with each worker (nothing holds messages across the shift), one boss acts. A scenario invariant, not a shipped automatic command |
| S17 | Codex turn ended, then shell process completes | No claimed automatic restart; external idle wake remains separate unaccepted work |
| S18 | Claude background task exists, delivery unavailable | Active bounded retrieval only if supported/authorized; otherwise explicit missing-capability blocker |
| S19 | All assigned obligations evidenced complete/released | `complete`, report boundary, retire owned observer; no status-line-only proof |
| S20 | User later explicitly resumes protected work | Fresh policy, state and identities; consume evidence once under renewed authorization |

Example: a QA completion while a human approval is pending may update retained
evidence, but cannot approve or start the dependent deployment. An independent
authorized documentation action may still be eligible if the pause scope allows
it. Example: reaching an observer's deadline while QA still runs ends the wait
budget, not the worker; report that distinction and the resume condition.

## Sources and acceptance boundary

Checked 2026-10-23; recheck the installed contract at use time:

- [SKILL.md](../SKILL.md): the native commands, their deadlines and unknown
  outcomes. Command completion is not an event observer or idle-wake API.
- [herdr-agentisan ADR-001](https://github.com/abanna/herdr-agentisan/blob/main/docs/adr/0001-boss-led-workflow-plugin.md#decisions)
  D1/D7/D11/D12: boss ownership, configurable context,
  commands and handoff invariants; use the installed daemon's applicable ADRs.
  The Agentisan ADRs below are optional reading, never runtime imports.
- [ADR-016](https://github.com/nerds-run/agentisan-skills/blob/main/docs/adrs/016-canonical-agents-and-governed-runtime.md):
  host-native and governed execution differ; neither proves the other's behavior.
- [ADR-017](https://github.com/nerds-run/agentisan-skills/blob/main/docs/adrs/017-consolidated-workflow-implementation-and-skill-entrypoints.md):
  thin entrypoint with detailed references, no new permission from documentation.
- [Official OpenAI Codex guide](https://developers.openai.com/cookbook/examples/gpt-5/codex_prompting_guide#shell_command):
  exec sessions and polling. Concrete `session_id`/empty `chars` and executor
  `cell_id`/`wait` bindings were inspected in the authoring session's tool schemas;
  that host build/version was unspecified, and no runtime wake probe was run.
- [Claude background commands](https://code.claude.com/docs/en/interactive-mode#background-bash-commands)
  and [tools reference](https://code.claude.com/docs/en/tools-reference#background-commands):
  background identity/output, mode-dependent lifetime and current retrieval API.
  No installed Claude completion adapter was exercised for this documentation.

Source checks and scenario walkthroughs support this instruction contract only.
They do not establish published/installed parity, live completion delivery,
hard guards or external idle wake. Those claims require separate evidence and
authorization if requested; do not substitute semantic traces for acceptance.
