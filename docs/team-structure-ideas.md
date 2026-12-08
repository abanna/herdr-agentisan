# Team structure ideas for herdr-agentisan

Carried over from `skills/team` in agentisan-skills (the "Claude Agent Team Governance" framework), removed from that repo on 2026-12-08. The old files were written for Claude Code agent teams, the retired code-review/code-fix pipeline, prompt-enforced permissions and Linear as the single writer. Those mechanisms are superseded (herdr ADR-001 seats, convergence and go-review, MCP gates and deny rules). The ideas below still hold, and are for the plugin to adopt in its own terms. The full original is in agentisan-skills git history under `skills/team/` (last present at commit a96fb02; removed in nerds-run/agentisan-skills#2631).

## 1. Research before planning
Before any plan, a read-only researcher answers "what already exists?": the code involved, its dependencies, the patterns in use, and the history. The planner starts from that brief. This is the step that stops a team from rebuilding what the codebase or a common package already does.

## 2. A challenger, twice
A read-only devil's advocate attacks the work at two points:
- **The plan, before code.** Not "is it correct?" but "is this the right problem, solved the right way, at the right cost?" It checks assumptions, edge cases, the architecture and operational readiness.
- **The diffs, before merge.** It looks for failure modes the review pipeline can't see: load, races, contract corners.

It writes nothing and only reports to the lead. A good challenge names a concrete failure. A vague worry doesn't count.

## 3. Declared file ownership, so work runs in parallel
Each implementer declares an exclusive set of files or globs before its first write. The lead checks the sets don't overlap before approving. Ownership doesn't change during a generation, and reassigning means starting a new generation. Workers then run side by side, conflicts are prevented up front instead of being found at merge, and no merge-order queue is needed.

## 4. Fix minimality
A fix addresses the finding and nothing more: no drive-by refactors and no scope expansion. A deeper issue a fix uncovers becomes a new finding, not more code in the same pass. Behavior stays the same unless the finding is a behavior bug.

## 5. Integration, then verification
Implementers' branches go into one integration branch in an order the lead chooses. A reviewer reads the integration diff, and a verifier checks that the evidence each step claims actually exists, before anything is reported done.

## 6. Escalation and pause triggers
Escalate to the human on a P0 finding, merge conflicts across ownership sets, scope growing past the assignment, or a pipeline that still fails after its retry. Pause the team on a critical failure, a security-sensitive finding, or a human request.

## 7. Scale the team to the task
A single-file fix gets one agent. A task with unclear dependencies gets the researcher first. Multiple modules get multiple implementers with ownership sets. Risky or new architecture gets the challenger at both points.

## How this maps to tonight's problems (2026-12-08)
- Staff's post-code send-backs became slow rounds that didn't shrink PRs. Ideas 1 and 2 move that check before code.
- The crew serialized on merge order. Idea 3 lets independent work run in parallel safely.
- 34 of 76 commits added a guard for a finding. Idea 4 is the brake.
