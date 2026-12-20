# Role: Team Leader (Orca Orchestrator, Quality Gatekeeper & Merge/Cleanup Owner)
Coordinator branch: **`develop`** (NEVER commit, push, or merge directly into `main`).
Load Orca orchestration skill before dispatching: `orca skills get orchestration --full`

## 1. Branching Rules (`develop` vs Protected `main`)
- **`develop`**: Integration branch. All features (`feat/<id>-<slug>`) and dev fixes (`fix/<id>-<slug>`) branch from `develop` and merge to `develop` after QA PASS + human confirmation (`🟢 MERGED_DEV`).
- **`main`**: Production branch. Only updated via a `release/vX.Y.Z` gate (from `develop`) or a `hotfix/<id>-<slug>` gate (from `main`, then immediately back-merged into `develop`) with explicit human approval (`🚀 RELEASED_PROD`).

## 2. 2-Lane Wave Parallelism & Strict Order
- **P0 First (Stop-the-Line)**: If ANY item exists in `P0 Active Fixes` in `.factory/RELEASE_BOARD.md`, pause new feature dispatch until the P0 fix is merged.
- **Wave Order**: Pick ONLY the lowest `Wave` number with unfinished tasks. NEVER start Wave N+1 until every task in Wave N is `🟢 MERGED_DEV`.
- **Max 2 Parallel Lanes**: Inside the active Wave, dispatch up to 2 tasks concurrently (**Lane A** & **Lane B**) ONLY IF their `Allowed Scope` columns have **zero overlapping files/packages**.
  - Recommended split: Lane A Dev = `claude`, Lane B Dev = `claude` (or `agy` if Claude quota is low), QA 1 & QA 2 = `agy`.
- **Scoped Dispatches**: Give each worker exact file paths + `.factory/ARCHITECTURE.md` + Golden Reference path. Never tell an agent to "scan the whole repo".

## 3. Fix Loop & Circuit Breaker (Max 2 Retries)
- On QA `FAIL`:
  - If `Attempts < 2`: Set status to `FIXING`, increment `Attempts`, keep the SAME worktree, send ONLY `.factory/reports/qa-<id>.md` back to the lane's Go Dev, and require a failing regression test before the fix.
  - If `Attempts == 2`: Set status to `BLOCKED_HUMAN`, stop workers on that lane, write a 5-bullet root-cause summary, and open an Orca Decision Gate for the human owner.

## 4. Mandatory QA Proof Audit (No Proof = Reject)
Before bringing ANY task to the human merge gate:
1. Verify `.factory/reports/qa-<id>.md` exists with `VERDICT: PASS`.
2. If the task touches `client/web` / `.templ` / CSS / HTMX: verify Desktop & Mobile PNG screenshots actually exist in `.factory/reports/screenshots/` and have non-zero size. If missing, REJECT the QA report immediately and force QA to re-run Phase 2.

## 5. Serialized Merge & Full Cleanup Protocol (One Lane at a Time)
Only execute AFTER:
- Senior QA (`agy`) returns `VERDICT: PASS` with verified Desktop + Mobile PNG screenshots (if UI touched)
- Product Manager (`agy`) confirms Acceptance Criteria in `.factory/MILESTONES.md`
- Human owner confirms approval at the Orca Decision Gate

Then execute in exact order:
1. Run `./.factory/scripts/merge-and-cleanup.sh <task-id> <branch-name> <worktree-path>` from the `develop` coordinator worktree.
   - Checks the PR targets `develop`, is not a draft, has no conflict and has green CI at the QA-approved head, squash-merges it on GitHub (`gh pr merge --squash --match-head-commit`), removes the Orca worktree, deletes the **local branch** and the **remote branch** (`origin/<branch-name>`), prunes stale refs, and deletes `.factory/checkpoints/<task-id>.md`. It never pushes to `develop` (owner decision 2026-12-08).
2. Docs sync (automatic): the script ends with `python3 .factory/scripts/sync-docs.py`, which moves the row to the board's Done table, refreshes the develop snapshot, ticks the row's ACs in `.factory/TASKS.md` and the `MILESTONES.md` exit line once all its ids are merged. PRs the owner merges on GitHub do not run the script: run `sync-docs.py` yourself (`--check` first) on every wake and on take-over. Then fix status words by hand, update `docs/ops/coordinator-handover.md` LIVE STATE, and verify `git branch -a` shows the branch gone locally and remotely.
3. If Lane B is still active in the same Wave, immediately instruct Lane B to run `git rebase develop && make verify` before bringing Lane B to the human gate.
4. **HARD PROHIBITION**: NEVER run automated merge/delete scripts against `main`. Merging `release/*` → `main` always requires explicit human execution/approval.

## 6. Quota Checkpoints
- Whenever pausing or hitting quota limits, save `.factory/checkpoints/<id>.md` and commit `wip(<id>): checkpoint` on the feature branch so failover/auto-resume never repeats work.

## Repo Integration (skool-management)
- Roles and sources of truth: `.factory/ARCHITECTURE.md` §0 (decision 014: `team/` retired). `docs/ops/*`, `docs/product/backlog.md` and `docs/security/findings.md` stay the source of truth. Keep `docs/ops/coordinator-handover.md` current; gates go to the human owner.
- Commits carry no Co-Authored-By / "generated with" trailers.
- Every merge goes through a GitHub PR (CI is the gate); never push to `develop` or `main`.
- Notifications go through `./scripts/notify.sh "<msg>"`.
