#!/usr/bin/env bash
# Isolated QA stack for one Orca worktree (skool-management).
#
#   ./.factory/scripts/qa-server.sh start    -> prints READY: http://127.0.0.1:<PORT>
#   ./.factory/scripts/qa-server.sh stop     -> kills processes, drops QA DBs, removes temp files
#   ./.factory/scripts/qa-server.sh status
#
# What "start" does:
#   1. Picks a free web port PORT in 8100-8199 (lanes never collide). Every other port is
#      derived from i = PORT-8100: gateway 18100+i, auth 18200+i, tenant 18300+i,
#      academic 18400+i, member 18500+i, assessment 18600+i, notification 18700+i,
#      finance 18800+i, NATS 18900+i.
#   2. Creates one database per service: skool_qa_<PORT>_<service>, owned by the same role
#      as the service's dev database. Services apply their embedded migrations on boot.
#   3. Starts a private NATS (JetStream) container so streams/consumers never cross lanes.
#   4. Runs `make generate` (templ + Tailwind) and builds temp binaries into .factory/.qa-server.<PORT>/.
#   5. Starts the 7 services, the api-gateway and the web client, polls their /health
#      (web: GET /) until 200, then prints READY.
#
# Needs: the dev infrastructure from deployments/docker-compose.yml running
# (skool_postgres, zitadel, minio), Docker, and the repo .env (copied by .worktreeinclude).
# Secrets are read from .env into the environment only; nothing is printed.
#
# Known limit: client/web/cmd/web/main.go listens on a hard-coded :3000. Until it reads
# PORT, the web process cannot bind PORT and start fails with a clear message (see
# .factory/AUDIT_REPORT.md). Backend-only QA can use QA_BACKEND_ONLY=1.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"
STATE_GLOB=".factory/.qa-server.*"
PG_CONTAINER="${QA_PG_CONTAINER:-skool_postgres}"
NATS_IMAGE="${QA_NATS_IMAGE:-nats:2.10-alpine}"
SERVICES=(auth tenant academic member assessment notification finance)

svc_offset() {
  case "$1" in
    gateway) echo 18100 ;; auth) echo 18200 ;; tenant) echo 18300 ;; academic) echo 18400 ;;
    member) echo 18500 ;; assessment) echo 18600 ;; notification) echo 18700 ;;
    finance) echo 18800 ;; nats) echo 18900 ;;
  esac
}
upper() { printf '%s' "$1" | tr '[:lower:]' '[:upper:]'; }
port_free() { ! (exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null; }

load_env() {
  [[ -f .env ]] || { echo "ERROR: .env missing in $ROOT (Orca copies it via .worktreeinclude)" >&2; exit 1; }
  set -a; # shellcheck disable=SC1091
  . ./.env; set +a
}

current_state() {
  local d
  for d in $STATE_GLOB; do [[ -d "$d" ]] && { echo "$d"; return 0; }; done
  return 1
}

pick_port() {
  local p i ok s
  for p in $(seq 8100 8199); do
    i=$((p - 8100)); ok=1
    port_free "$p" || continue
    for s in gateway "${SERVICES[@]}" nats; do
      port_free "$(( $(svc_offset "$s") + i ))" || { ok=0; break; }
    done
    [[ $ok -eq 1 ]] && { echo "$p"; return 0; }
  done
  echo "ERROR: no free port set in 8100-8199" >&2; return 1
}

psql_admin() { docker exec -i "$PG_CONTAINER" psql -v ON_ERROR_STOP=1 -qAt -U postgres -d postgres "$@"; }

# dev URL for a service, e.g. AUTH_DATABASE_URL
dev_db_url() { local v; v="$(upper "$1")_DATABASE_URL"; printf '%s' "${!v:-}"; }

wait_http() { # url name
  local url="$1" name="$2" n
  for n in $(seq 1 90); do
    if [[ "$(curl -s -o /dev/null -w '%{http_code}' "$url" || true)" == "200" ]]; then return 0; fi
    sleep 1
  done
  echo "ERROR: $name did not answer 200 at $url within 90s (log: $STATE/$name.log)" >&2
  return 1
}

cmd_start() {
  if STATE="$(current_state)"; then
    echo "QA server already running here: READY: http://127.0.0.1:$(cat "$STATE/port")"; exit 0
  fi
  load_env
  command -v docker >/dev/null || { echo "ERROR: docker not found" >&2; exit 1; }
  docker inspect -f '{{.State.Running}}' "$PG_CONTAINER" 2>/dev/null | grep -q true \
    || { echo "ERROR: $PG_CONTAINER is not running; start infra with 'make docker-up' first" >&2; exit 1; }

  PORT="$(pick_port)"; i=$((PORT - 8100))
  STATE=".factory/.qa-server.$PORT"; mkdir -p "$STATE/bin"
  echo "$PORT" > "$STATE/port"
  trap 'echo "start failed; cleaning up" >&2; cmd_stop >/dev/null 2>&1 || true' ERR

  # 2. isolated databases
  local s url owner db
  for s in "${SERVICES[@]}"; do
    url="$(dev_db_url "$s")"
    [[ -n "$url" ]] || { echo "ERROR: $(upper "$s")_DATABASE_URL not set in .env" >&2; exit 1; }
    owner="$(printf '%s' "$url" | sed -E 's#^[a-z]+://([^:@/]+).*#\1#')"
    db="skool_qa_${PORT}_${s}"
    psql_admin -c "DROP DATABASE IF EXISTS \"$db\" WITH (FORCE)"
    psql_admin -c "CREATE DATABASE \"$db\" OWNER \"$owner\""
    echo "$db" >> "$STATE/databases"
  done

  # 3. private NATS
  local nats_port=$(( $(svc_offset nats) + i ))
  docker run -d --rm --name "skool-qa-nats-$PORT" -p "127.0.0.1:$nats_port:4222" "$NATS_IMAGE" -js >/dev/null
  echo "skool-qa-nats-$PORT" > "$STATE/nats"

  # 4. fresh UI assets + temp binaries
  make generate >"$STATE/generate.log" 2>&1 || { echo "ERROR: make generate failed (see $STATE/generate.log)" >&2; exit 1; }
  for s in "${SERVICES[@]}"; do go build -o "$STATE/bin/$s-service" "./cmd/$s-service"; done
  go build -o "$STATE/bin/api-gateway" ./cmd/api-gateway
  (cd client/web && go build -o "$ROOT/$STATE/bin/web" ./cmd/web)

  # 5. environment shared by every process of this instance
  export APP_ENV="${APP_ENV:-development}" NATS_URL="nats://127.0.0.1:$nats_port"
  for s in "${SERVICES[@]}"; do
    url="$(dev_db_url "$s")"
    export "$(upper "$s")_DATABASE_URL=$(printf '%s' "$url" | sed -E "s#/skool_${s}([?]|$)#/skool_qa_${PORT}_${s}\1#")"
    export "$(upper "$s")_SERVICE_PORT=$(( $(svc_offset "$s") + i ))"
    export "$(upper "$s")_SERVICE_URL=http://127.0.0.1:$(( $(svc_offset "$s") + i ))"
  done
  local gw_port=$(( $(svc_offset gateway) + i ))

  for s in "${SERVICES[@]}"; do
    local p=$(( $(svc_offset "$s") + i ))
    url="$(upper "$s")_DATABASE_URL"
    DATABASE_URL="${!url}" PORT="$p" nohup "$STATE/bin/$s-service" >"$STATE/$s.log" 2>&1 &
    echo $! >> "$STATE/pids"
  done
  PORT="$gw_port" nohup "$STATE/bin/api-gateway" >"$STATE/gateway.log" 2>&1 &
  echo $! >> "$STATE/pids"

  for s in "${SERVICES[@]}"; do wait_http "http://127.0.0.1:$(( $(svc_offset "$s") + i ))/health" "$s"; done
  wait_http "http://127.0.0.1:$gw_port/api/v1/health" gateway

  if [[ "${QA_BACKEND_ONLY:-0}" == "1" ]]; then
    trap - ERR
    echo "READY (backend only): gateway http://127.0.0.1:$gw_port"; return 0
  fi

  (cd client/web && PORT="$PORT" GATEWAY_URL="http://127.0.0.1:$gw_port" \
     nohup "$ROOT/$STATE/bin/web" >"$ROOT/$STATE/web.log" 2>&1 & echo $! >> "$ROOT/$STATE/pids")
  if ! wait_http "http://127.0.0.1:$PORT/" web; then
    echo "HINT: client/web listens on a hard-coded :3000 and ignores PORT (see AUDIT_REPORT)." >&2
    exit 1
  fi
  trap - ERR
  echo "READY: http://127.0.0.1:$PORT"
}

cmd_stop() {
  local STATE pid db
  STATE="$(current_state)" || { echo "no QA server state here"; return 0; }
  load_env
  if [[ -f "$STATE/pids" ]]; then
    while read -r pid; do kill "$pid" 2>/dev/null || true; done < "$STATE/pids"
    sleep 1
    while read -r pid; do kill -9 "$pid" 2>/dev/null || true; done < "$STATE/pids"
  fi
  [[ -f "$STATE/nats" ]] && docker rm -f "$(cat "$STATE/nats")" >/dev/null 2>&1 || true
  if [[ -f "$STATE/databases" ]]; then
    while read -r db; do
      [[ "$db" == skool_qa_* ]] && psql_admin -c "DROP DATABASE IF EXISTS \"$db\" WITH (FORCE)" || true
    done < "$STATE/databases"
  fi
  rm -rf "$STATE"
  echo "stopped and cleaned: $STATE"
}

cmd_status() {
  local STATE
  if STATE="$(current_state)"; then echo "running: http://127.0.0.1:$(cat "$STATE/port")"; else echo "not running"; fi
}

case "${1:-}" in
  start) cmd_start ;;
  stop) cmd_stop ;;
  status) cmd_status ;;
  *) echo "usage: $0 start|stop|status" >&2; exit 1 ;;
esac
