#!/usr/bin/env bash
# exit 0 = Claude has quota, run the automation. exit 1 = skip.
cd "$(dirname "$0")/.." || exit 1
f=".team-state/claude-limited-until"
[ ! -f "$f" ] && exit 0
[ "$(date +%s)" -ge "$(cat "$f")" ] && { rm -f "$f" .team-state/backup-active; exit 0; }
exit 1
