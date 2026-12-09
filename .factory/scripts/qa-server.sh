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
#      as the service's dev database, filled with a copy of that dev database (so the seeded
#      demo schools, e.g. greenwood, and their data exist; QA_EMPTY_DB=1 starts empty instead).
#      Services apply any newer embedded migrations on boot.
#   3. Starts a private NATS (JetStream) container so streams/consumers never cross lanes.
#   4. Runs `make generate` (templ + Tailwind) and builds temp binaries into .factory/.qa-server.<PORT>/.
#   5. Starts the 7 services, the api-gateway and the web client, polls their /health
#      (web: GET /health) until 200, then prints READY.
#
# Needs: the dev infrastructure from deployments/docker-compose.yml running from the MAIN
# checkout (skool_postgres, zitadel, minio) and Docker. Never run docker compose from a worktree.
#
# Settings and shared files (works the same in the main checkout and in any Orca worktree):
#   - .env: this checkout's (Orca copies it via .worktreeinclude), else the main checkout's.
#   - Zitadel bootstrap output (ZITADEL_PROJECT_ID, ZITADEL_CLIENT_ID, ...) and the machine key
#     (ZITADEL_MACHINE_KEY_PATH): read from deployments/zitadel-shared/ of this checkout if the
#     bootstrap ran here, else of the main checkout (found via git rev-parse --git-common-dir).
#     They are referenced by absolute path, never copied.
#   - Service-token keys (SERVICE_TOKEN_KEY_*, SERVICE_TOKEN_PUBLIC_KEYS): a fresh key set is
#     generated per instance with cmd/service-keygen and kept in the process environment only,
#     so an outdated .env (e.g. missing a key for a newly added caller) cannot break the stack.
#   - start checks every required setting and file first and names what is missing; if a
#     process exits during startup, its config error lines (setting names) are shown at once.
# Secrets are read into the environment only; nothing is printed or written to disk.
# Backend-only QA can use QA_BACKEND_ONLY=1.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"
# Main checkout: the parent of the shared .git directory (equals ROOT outside a worktree).
MAIN_ROOT="$(cd "$(git rev-parse --git-common-dir)/.." && pwd)"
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

# Folder holding the Zitadel bootstrap output and machine key: this checkout's if the
# bootstrap ran here, else the main checkout's (worktrees only have the tracked .gitkeep).
zitadel_shared_dir() {
  local d
  for d in "$ROOT/deployments/zitadel-shared" "$MAIN_ROOT/deployments/zitadel-shared"; do
    [[ -f "$d/zitadel-bootstrap.env" || -f "$d/bootstrap.env" ]] && { echo "$d"; return 0; }
  done
  return 1
}

load_env() {
  local envfile=""
  if [[ -f "$ROOT/.env" ]]; then envfile="$ROOT/.env"
  elif [[ -f "$MAIN_ROOT/.env" ]]; then envfile="$MAIN_ROOT/.env"
  else echo "ERROR: .env missing in $ROOT and in the main checkout $MAIN_ROOT" >&2; exit 1
  fi
  set -a; # shellcheck disable=SC1090
  . "$envfile"; set +a

  # Same precedence as pkg/config: the bootstrap output wins over .env.
  local shared f
  if shared="$(zitadel_shared_dir)"; then
    for f in "$shared/zitadel-bootstrap.env" "$shared/bootstrap.env"; do
      if [[ -f "$f" ]]; then set -a; # shellcheck disable=SC1090
        . "$f"; set +a; break; fi
    done
    # A relative machine key path is resolved by the services against their own checkout,
    # where a worktree has no key: point it at the shared folder by absolute path.
    if [[ -n "${ZITADEL_MACHINE_KEY_PATH:-}" && "$ZITADEL_MACHINE_KEY_PATH" != /* \
          && ! -f "$ROOT/$ZITADEL_MACHINE_KEY_PATH" && -f "$shared/$(basename "$ZITADEL_MACHINE_KEY_PATH")" ]]; then
      export ZITADEL_MACHINE_KEY_PATH="$shared/$(basename "$ZITADEL_MACHINE_KEY_PATH")"
    elif [[ -n "${ZITADEL_MACHINE_KEY_PATH:-}" && "$ZITADEL_MACHINE_KEY_PATH" != /* ]]; then
      export ZITADEL_MACHINE_KEY_PATH="$ROOT/$ZITADEL_MACHINE_KEY_PATH"
    fi
  fi
}

# Fail fast, before any database or build work, naming every missing setting or file.
preflight() {
  local missing=() v s
  for v in APP_ENV ZITADEL_URL ZITADEL_PROJECT_ID ZITADEL_CLIENT_ID ZITADEL_REDIRECT_URI \
           ZITADEL_MACHINE_KEY_PATH AUTH_SEALING_KEY SETTINGS_ENCRYPTION_KEY \
           GATEWAY_IDENTITY_PRIVATE_KEY GATEWAY_IDENTITY_PUBLIC_KEY; do
    [[ -n "${!v:-}" ]] || missing+=("$v (not set)")
  done
  for s in "${SERVICES[@]}"; do
    v="$(upper "$s")_DATABASE_URL"; [[ -n "${!v:-}" ]] || missing+=("$v (not set)")
  done
  if [[ -n "${ZITADEL_MACHINE_KEY_PATH:-}" && ! -r "$ZITADEL_MACHINE_KEY_PATH" ]]; then
    missing+=("ZITADEL_MACHINE_KEY_PATH points to a missing file: $ZITADEL_MACHINE_KEY_PATH")
  fi
  if ! zitadel_shared_dir >/dev/null; then
    missing+=("deployments/zitadel-shared/zitadel-bootstrap.env (in neither $ROOT nor $MAIN_ROOT; run the dev stack bootstrap in the main checkout)")
  fi
  if [[ ${#missing[@]} -gt 0 ]]; then
    echo "ERROR: the QA stack cannot start; missing settings or files:" >&2
    printf '  - %s\n' "${missing[@]}" >&2
    exit 1
  fi
}

# Fresh service-token key set for this instance, exported into the environment only.
export_service_keys() {
  local line keys
  keys="$(go run ./cmd/service-keygen)" || { echo "ERROR: go run ./cmd/service-keygen failed" >&2; exit 1; }
  while IFS= read -r line; do
    [[ "$line" =~ ^(SERVICE_TOKEN_KEY_[A-Z_]+|SERVICE_TOKEN_PUBLIC_KEYS)= ]] && export "${line?}"
  done <<<"$keys"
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

# No -i: psql gets its SQL from -c, and stdin must stay with the caller's read loops.
psql_admin() { docker exec -e PGOPTIONS="-c client_min_messages=warning" "$PG_CONTAINER" psql -v ON_ERROR_STOP=1 -qAt -U postgres -d postgres "$@"; }

# dev URL for a service, e.g. AUTH_DATABASE_URL
dev_db_url() { local v; v="$(upper "$1")_DATABASE_URL"; printf '%s' "${!v:-}"; }

# Copy a dev database (schema and data: the seeded schools and users) into a QA database, owned by
# the service's role. Runs inside the Postgres container; nothing is written to disk.
copy_dev_db() { # dev_url qa_db owner
  local src
  src="$(printf '%s' "$1" | sed -E 's#^[^/]*//[^/]*/([^?]*).*#\1#')"
  docker exec "$PG_CONTAINER" pg_dump -U postgres -Fc "$src" \
    | docker exec -i "$PG_CONTAINER" pg_restore -U postgres --no-owner --role="$3" --exit-on-error -d "$2" \
    || { echo "ERROR: copying dev database $src into $2 failed (set QA_EMPTY_DB=1 to start empty)" >&2; exit 1; }
}

wait_http() { # url name [pid]
  local url="$1" name="$2" pid="${3:-}" n
  for n in $(seq 1 90); do
    if [[ "$(curl -s -o /dev/null -w '%{http_code}' "$url" || true)" == "200" ]]; then return 0; fi
    if [[ -n "$pid" ]] && ! kill -0 "$pid" 2>/dev/null; then
      echo "ERROR: $name exited during startup (log: $STATE/$name.log). Config errors:" >&2
      grep -E 'Failed to start|•' "$STATE/$name.log" | sed 's/^/  /' | head -20 >&2 || true
      return 1
    fi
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
  preflight
  command -v docker >/dev/null || { echo "ERROR: docker not found" >&2; exit 1; }
  docker inspect -f '{{.State.Running}}' "$PG_CONTAINER" 2>/dev/null | grep -q true \
    || { echo "ERROR: $PG_CONTAINER is not running; start infra with 'make docker-up' first" >&2; exit 1; }

  PORT="$(pick_port)"; i=$((PORT - 8100))
  STATE=".factory/.qa-server.$PORT"; mkdir -p "$STATE/bin"
  echo "$PORT" > "$STATE/port"
  # EXIT, not ERR: an explicit `exit 1` below must clean up too.
  trap 'echo "start failed; cleaning up" >&2; cmd_stop >/dev/null 2>&1 || true' EXIT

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
    [[ "${QA_EMPTY_DB:-0}" == "1" ]] || copy_dev_db "$url" "$db" "$owner"
  done

  # 3. private NATS
  local nats_port=$(( $(svc_offset nats) + i ))
  docker run -d --rm --name "skool-qa-nats-$PORT" -p "127.0.0.1:$nats_port:4222" "$NATS_IMAGE" -js -m 8222 >/dev/null
  echo "skool-qa-nats-$PORT" > "$STATE/nats"
  local n
  for n in $(seq 1 30); do
    docker exec "skool-qa-nats-$PORT" wget -q -O /dev/null "http://127.0.0.1:8222/healthz?js-enabled-only=true" 2>/dev/null && break
    [[ $n -eq 30 ]] && { echo "ERROR: private NATS (JetStream) not healthy within 30s (docker logs skool-qa-nats-$PORT)" >&2; exit 1; }
    sleep 1
  done

  # 4. fresh UI assets + temp binaries
  make generate >"$STATE/generate.log" 2>&1 || { echo "ERROR: make generate failed (see $STATE/generate.log)" >&2; exit 1; }
  for s in "${SERVICES[@]}"; do go build -o "$STATE/bin/$s-service" "./cmd/$s-service"; done
  go build -o "$STATE/bin/api-gateway" ./cmd/api-gateway
  (cd client/web && go build -o "$ROOT/$STATE/bin/web" ./cmd/web)

  # 5. environment shared by every process of this instance
  export APP_ENV="${APP_ENV:-development}" NATS_URL="nats://127.0.0.1:$nats_port"
  export_service_keys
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
    echo $! >> "$STATE/pids"; echo $! > "$STATE/$s.pid"
  done
  PORT="$gw_port" nohup "$STATE/bin/api-gateway" >"$STATE/gateway.log" 2>&1 &
  echo $! >> "$STATE/pids"; echo $! > "$STATE/gateway.pid"

  for s in "${SERVICES[@]}"; do
    wait_http "http://127.0.0.1:$(( $(svc_offset "$s") + i ))/health" "$s" "$(cat "$STATE/$s.pid")"
  done
  wait_http "http://127.0.0.1:$gw_port/api/v1/health" gateway "$(cat "$STATE/gateway.pid")"

  if [[ "${QA_BACKEND_ONLY:-0}" == "1" ]]; then
    trap - EXIT
    echo "READY (backend only): gateway http://127.0.0.1:$gw_port"; return 0
  fi

  # exec: the recorded pid is the web process itself, and no wrapper shell keeps the caller's
  # stdout open (which made `start | tail` hang) or survives `stop`.
  (cd client/web && PORT="$PORT" GATEWAY_URL="http://127.0.0.1:$gw_port" \
     exec nohup "$ROOT/$STATE/bin/web" >"$ROOT/$STATE/web.log" 2>&1 </dev/null) &
  echo $! >> "$STATE/pids"; echo $! > "$STATE/web.pid"
  wait_http "http://127.0.0.1:$PORT/health" web "$(cat "$STATE/web.pid")"
  trap - EXIT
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
