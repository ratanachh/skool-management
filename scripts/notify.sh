#!/usr/bin/env bash
# usage: ./scripts/notify.sh "message text"
# Sends a Telegram message (guide section 8.2). When TELEGRAM_BOT_TOKEN or
# TELEGRAM_CHAT_ID is not set, the message is appended to
# .team-state/notifications.log instead, so nothing is lost and no agent fails.
set -euo pipefail
msg="${1:?usage: notify.sh \"message\"}"
root="$(cd "$(dirname "$0")/.." && pwd)"
if [ -z "${TELEGRAM_BOT_TOKEN:-}" ] || [ -z "${TELEGRAM_CHAT_ID:-}" ]; then
  mkdir -p "$root/.team-state"
  printf '%s\t%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$msg" >> "$root/.team-state/notifications.log"
  exit 0
fi
curl -sS -X POST "https://api.telegram.org/bot${TELEGRAM_BOT_TOKEN}/sendMessage" \
  --data-urlencode "chat_id=${TELEGRAM_CHAT_ID}" \
  --data-urlencode "text=${msg}" > /dev/null
