#!/usr/bin/env bash
# exit 0 = Claude is limited and no backup is active, start one. exit 1 = skip.
cd "$(dirname "$0")/.." || exit 1
f=".team-state/claude-limited-until"
[ -f "$f" ] || exit 1
[ "$(date +%s)" -lt "$(cat "$f")" ] || exit 1
[ -f .team-state/backup-active ] && exit 1
touch .team-state/backup-active
exit 0
