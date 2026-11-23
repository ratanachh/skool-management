#!/usr/bin/env bash
# Precheck for the "Resume stalled work" automation.
# exit 0 = Claude WAS limited and the reset time has passed: resume work now.
# exit 1 = skip (never limited, or still limited).
#
# Stricter than quota-ok.sh, which also passes when Claude was never limited
# and would start a Claude session every hour for nothing.
cd "$(dirname "$0")/.." || exit 1
f=".team-state/claude-limited-until"
[ -f "$f" ] || exit 1
[ "$(date +%s)" -ge "$(cat "$f")" ] || exit 1
rm -f "$f" .team-state/backup-active
exit 0
