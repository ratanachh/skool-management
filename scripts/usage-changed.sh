#!/usr/bin/env bash
# Precheck for the "Token manager" automation (guide section 3.8).
# exit 0 = something changed since the last run, so the Token manager should run.
# exit 1 = nothing changed, skip (no agent is started, no quota is spent).
#
# "Changed" means the orchestration task list (ids, statuses, retry counts) is
# different from the snapshot taken at the last run, or a limit marker file
# was written. Safe default: if the task list cannot be read, skip.
cd "$(dirname "$0")/.." || exit 1
mkdir -p .team-state
snap=".team-state/task-snapshot"
cur="$(orca orchestration task-list --json 2>/dev/null \
  | python3 -c 'import json,sys
try:
    d=json.load(sys.stdin)
except Exception:
    sys.exit(1)
ts=(d.get("result") or {}).get("tasks") or []
for t in sorted(ts, key=lambda t: str(t.get("id"))):
    print(t.get("id"), t.get("status"), t.get("retryCount", t.get("attempts", "")))' 2>/dev/null)" || exit 1
[ -z "$cur" ] && exit 1
marker_newer=1
if [ -f .team-state/claude-limited-until ] && [ -f "$snap" ] && [ .team-state/claude-limited-until -nt "$snap" ]; then
  marker_newer=0
fi
if [ -f "$snap" ] && [ "$cur" = "$(cat "$snap")" ] && [ "$marker_newer" -ne 0 ]; then
  exit 1
fi
printf '%s\n' "$cur" > "$snap"
exit 0
