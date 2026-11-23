#!/usr/bin/env bash
# Link untracked shared folders from the main checkout into this worktree.
#
# docs/, .claude/ and .agents/ are deliberately not tracked in git, so a fresh
# Orca worktree does not have them. This links them from the main checkout so
# every agent reads the same requirements, skills and team deliverables.
# Idempotent; does nothing in the main checkout itself. Never links .env.
set -euo pipefail
here="$(git rev-parse --show-toplevel)"
main="$(cd "$(git rev-parse --git-common-dir)/.." && pwd)"
[ "$here" = "$main" ] && exit 0
for p in docs .claude .agents .team-state; do
  [ -e "$main/$p" ] || continue
  if [ -L "$here/$p" ]; then continue; fi
  if [ -e "$here/$p" ]; then
    echo "link-shared: $p exists in worktree, left as is" >&2
    continue
  fi
  ln -s "$main/$p" "$here/$p"
done
