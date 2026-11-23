# Team workflow

Source of truth: docs/GUIDE.md (sections 3-5). This file is the short form.
Agents may not edit this file or team/roles/ (CODEOWNERS).

## Pipeline

```text
1 Discovery   Product Manager   research -> PRD
              CTO               feasibility check on the PRD
                                                           GATE: CEO agent decides on the PRD
2 Backlog     Product Owner     stories + acceptance criteria
3 Design      CTO               requirements, compliance rules, tech stack
                                scorecard, scale plan, standards, ADRs
              UX/UI + Team lead UI spec, architecture, API contract
              CTO               reviews architecture and API contract
                                                           GATE: CEO agent decides on design
4 Build       Dev team          backend and frontend in parallel worktrees
5 Verify      QA + Security     run in parallel on each finished branch
6 Accept      Product Owner     checks each story against its criteria
              Team lead         reviews the PR and merges it into develop
              CTO               technical sign-off (release-signoff.md)
                                                           GATE: CEO agent decides on release
7 Release     Team lead         merges develop -> main, tags, GitHub release
              DevOps            deploys the released tag, runbook, rollback plan
```

Bugs and security findings loop back to stage 4. A story is done only when
5 and 6 pass and the Team lead has merged it.

## Project specifics

- Branches: workers start from `develop` (`--base-branch develop`). PRs target
  `develop`. Only the Team lead merges; only after a release gate does
  `develop` go to `main`.
- `docs/` is not tracked in git (owner's choice). Every worktree links it from
  the main checkout: run `scripts/link-shared.sh` first. Deliverables written
  to `docs/` are therefore shared immediately, not via PRs.
- Builders follow AGENTS.md's Developer -> Team Lead -> Tester pipeline.
  Evidence of done is always `make lint` (0 issues) and `go test -race`.

## Who decides what

| Decision | Proposed by | Approved by |
|---|---|---|
| What to build (PRD, roadmap) | Product Manager | CEO agent (gate) |
| Story priority and acceptance criteria | Product Owner | Product Manager |
| UI design | UX/UI | Product Owner, then CEO agent (gate) |
| Stack, standards, new dependencies | CTO | CEO (gate) for the stack; CTO alone day-to-day |
| Compliance rules and controls | CTO with Security | CEO agent (gate) |
| Architecture and API contract | Team lead | CTO, then CEO agent (gate) |
| Technical disputes | CTO | CTO (ADR) |
| Story is done | Dev team | QA passes + Product Owner accepts |
| Merge PR into develop | Developer opens it | Team lead, under its merge rules |
| develop -> main, tag, release | Team lead | CEO agent (release gate) after CTO sign-off |
| Deploy, database migrations on shared data | DevOps | CEO agent (gate) + second opinion + safety checklist |
| Agent/model for a routine task | Token manager | Token manager |
| Cutting scope for quota | Token manager recommends | CEO agent (gate) |
| Anything on the hard-limits list | - | Nobody: stop and report to the owner |

## Gates (CEO decision procedure)

Evidence -> at least two options -> second opinion from a different vendor
(high impact) -> decide (cheaper to undo when unsure) -> record in
docs/decisions/NNN-<topic>.md -> gate-resolve and notify.

## Hard limits

No agent, the CEO included, may:
- spend money or add a paid plan;
- touch real customer data or production credentials;
- delete repositories, force-push, or change branch protection or repo settings;
- sign up for accounts, accept contracts, send email or post publicly as the owner;
- leave this repository or use sudo;
- edit team/roles/, team/WORKFLOW.md or these limits.

If work needs one of these, stop that task, notify the owner, continue the rest.

## Retries and handoff

- Max 3 retries per task, then the CEO agent decides: change approach, cut, drop.
- Rate limit, escalation or no heartbeat for 15 minutes: stop the worker and
  retry the task on another agent from the same branch; it reads NOTES.md first.
- Kill switch: `orca orchestration send --to @all --subject STOP --body "Stop all work now and report status." --json`
