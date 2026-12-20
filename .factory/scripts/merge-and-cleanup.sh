#!/usr/bin/env bash
# Team Leader only. Merges a feature/fix PR into develop THROUGH GITHUB (owner decision 2026-12-08,
# AUDIT_REPORT Q2), then cleans up the worktree, local branch, remote branch and checkpoint.
#
#   ./.factory/scripts/merge-and-cleanup.sh <task-id> <branch-name> [worktree-path]
#
# Never pushes to develop or main. GitHub's required checks (CI) are the merge gate; the PR is
# squash-merged like every earlier PR (#75..#82). Safe to run from any worktree: it never checks
# out develop (develop is checked out in more than one worktree, so moving it locally is avoided).
set -euo pipefail

TASK_ID="${1:-}"
BRANCH="${2:-}"
WORKTREE_PATH="${3:-}"

if [[ -z "$TASK_ID" || -z "$BRANCH" ]]; then
  echo "Usage: $0 <task-id> <branch-name> [worktree-path]" >&2
  exit 1
fi

# 1. Hard safety guard: never touch protected branches
case "$BRANCH" in
  main|master|develop|release/*|hotfix/*)
    echo "ERROR: Refusing to auto-merge or delete protected/human-gated branch: $BRANCH" >&2
    exit 1 ;;
  feat/*|fix/*) ;;
  *)
    echo "ERROR: Only feat/* and fix/* branches may be auto-merged into develop (got: $BRANCH)" >&2
    exit 1 ;;
esac
command -v gh >/dev/null || { echo "ERROR: gh CLI not found" >&2; exit 1; }

ROOT="$(git rev-parse --show-toplevel)"
cd "$ROOT"

# 2. Find the open PR for the branch and check it targets develop
PR_JSON="$(gh pr view "$BRANCH" --json number,state,baseRefName,headRefOid,mergeable,isDraft)" \
  || { echo "ERROR: no PR found for $BRANCH" >&2; exit 1; }
field() { printf '%s' "$PR_JSON" | python3 -c "import json,sys; print(json.load(sys.stdin)['$1'])"; }
PR="$(field number)"; STATE="$(field state)"; BASE="$(field baseRefName)"
HEAD_SHA="$(field headRefOid)"; MERGEABLE="$(field mergeable)"; DRAFT="$(field isDraft)"

[[ "$STATE" == "OPEN" ]] || { echo "ERROR: PR #$PR is $STATE, not OPEN" >&2; exit 1; }
[[ "$BASE" == "develop" ]] || { echo "ERROR: PR #$PR targets '$BASE', not develop" >&2; exit 1; }
[[ "$DRAFT" == "False" ]] || { echo "ERROR: PR #$PR is a draft" >&2; exit 1; }
[[ "$MERGEABLE" != "CONFLICTING" ]] || { echo "ERROR: PR #$PR conflicts with develop; rebase first" >&2; exit 1; }

# 3. Every CI check must be green on the head the QA report approved
LOCAL_SHA="$(git rev-parse --verify -q "refs/heads/$BRANCH" || true)"
if [[ -n "$LOCAL_SHA" && "$LOCAL_SHA" != "$HEAD_SHA" ]]; then
  echo "ERROR: local $BRANCH ($LOCAL_SHA) differs from PR head ($HEAD_SHA); push or re-QA first" >&2
  exit 1
fi
echo "→ Checking CI on PR #$PR at $HEAD_SHA..."
gh pr checks "$PR" >/dev/null || { echo "ERROR: CI is not green on PR #$PR" >&2; gh pr checks "$PR" >&2 || true; exit 1; }

# 4. Stop any QA server still running in the feature worktree
if [[ -n "$WORKTREE_PATH" && -x "$WORKTREE_PATH/.factory/scripts/qa-server.sh" ]]; then
  echo "→ Stopping QA server in $WORKTREE_PATH..."
  (cd "$WORKTREE_PATH" && ./.factory/scripts/qa-server.sh stop) || true
fi

# 5. Squash-merge on GitHub, pinned to the checked head (fails if someone pushed meanwhile)
echo "→ Squash-merging PR #$PR into develop..."
gh pr merge "$PR" --squash --match-head-commit "$HEAD_SHA"
[[ "$(gh pr view "$PR" --json state -q .state)" == "MERGED" ]] \
  || { echo "ERROR: PR #$PR is not MERGED after gh pr merge (queued?). Clean up later." >&2; exit 1; }
git fetch origin develop --prune
echo "→ origin/develop now at $(git rev-parse --short origin/develop)"

# 6. Remove the Orca worktree
if [[ -n "$WORKTREE_PATH" && -d "$WORKTREE_PATH" ]]; then
  echo "→ Removing worktree $WORKTREE_PATH..."
  git worktree remove --force "$WORKTREE_PATH"
fi
git worktree prune

# 7. Delete the LOCAL branch. Squash merges are not ancestors of develop, so -d would refuse;
#    -D is safe here because GitHub confirmed the PR at exactly $HEAD_SHA is MERGED.
if git show-ref --verify -q "refs/heads/$BRANCH"; then
  echo "→ Deleting local branch $BRANCH..."
  git branch -D "$BRANCH"
fi

# 8. Delete the REMOTE branch (if GitHub did not already) and prune tracking refs
if git ls-remote --exit-code --heads origin "$BRANCH" >/dev/null 2>&1; then
  echo "→ Deleting remote branch origin/$BRANCH..."
  git push origin --delete "$BRANCH"
fi
git fetch --prune

# 9. Remove the completed task's checkpoint file
rm -f "$ROOT/.factory/checkpoints/${TASK_ID}.md"

# 10. Bring RELEASE_BOARD.md, TASKS.md and MILESTONES.md up to date with develop
python3 "$ROOT/.factory/scripts/sync-docs.py" || echo "WARN: sync-docs.py failed; run it by hand." >&2

echo "✅ DONE: $TASK_ID (PR #$PR) merged into origin/develop; worktree, local and remote branch cleaned up; docs synced."
echo "   Next: check the board's status words, update docs/ops/coordinator-handover.md LIVE STATE, and run 'make check' on develop if CI did not cover it."
