#!/usr/bin/env bash
# Precheck for the "Resume stalled work" automation.
# exit 0 = a .factory checkpoint exists, or Claude WAS limited and the reset time has passed.
# exit 1 = skip (never limited, or still limited).
#
# Stricter than quota-ok.sh, which also passes when Claude was never limited
# and would start a Claude session every hour for nothing.
cd "$(dirname "$0")/.." || exit 1
# A saved factory checkpoint (.factory/checkpoints/<id>.md) always means paused work to resume.
# Checked first and without side effects, so the failover chain
# (claude-limited.sh && resume-needed.sh) can pass while Claude is still limited.
for c in .factory/checkpoints/*.md; do [ -f "$c" ] && exit 0; done
f=".team-state/claude-limited-until"
[ -f "$f" ] || exit 1
[ "$(date +%s)" -ge "$(cat "$f")" ] || exit 1
rm -f "$f" .team-state/backup-active
exit 0
