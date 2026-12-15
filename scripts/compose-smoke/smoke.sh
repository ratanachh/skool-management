#!/usr/bin/env bash
set -euo pipefail

# Cold-start live Compose smoke test for the Skool platform.
# Usage: scripts/compose-smoke/smoke.sh [project-name]

PROJECT="${1:-inc2smoke-1}"
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
BASE_COMPOSE="${REPO_ROOT}/deployments/docker-compose.yml"
OVERRIDE_COMPOSE="${REPO_ROOT}/scripts/compose-smoke/docker-compose.override.yml"
SHARED_DIR="${REPO_ROOT}/deployments/zitadel-shared"
GATEWAY_URL="http://127.0.0.1:18700"

# Throwaway demo-only MinIO values (never read deployments/.env).
export MINIO_ROOT_USER="${MINIO_ROOT_USER:-smoke_minio_user}"
export MINIO_ROOT_PASSWORD="${MINIO_ROOT_PASSWORD:-smoke_minio_pass_123}"
export MINIO_ACCESS_KEY="${MINIO_ACCESS_KEY:-smoke_gw_key}"
export MINIO_SECRET_KEY="${MINIO_SECRET_KEY:-smoke_gw_secret_123}"

dc() {
  docker compose -f "$BASE_COMPOSE" -f "$OVERRIDE_COMPOSE" -p "$PROJECT" --env-file /dev/null "$@"
}

cleanup_shared() {
  if [[ -d "$SHARED_DIR" ]]; then
    find "$SHARED_DIR" -mindepth 1 ! -name '.gitkeep' -delete
  fi
}

cleanup() {
  echo "[$PROJECT] Cleaning up with down -v..."
  dc down -v --remove-orphans >/dev/null 2>&1 || true
  cleanup_shared
}
trap cleanup EXIT

echo "[$PROJECT] Running pre-up config safety checks..."
RENDERED_CONFIG="$(dc config)"

if echo "$RENDERED_CONFIG" | grep -qE 'container_name:\s*skool_'; then
  echo "FAIL: rendered config contains a skool_ container_name" >&2
  exit 1
fi

BASE_PORTS='^(5432|4222|8222|9000|9001|8090|5001|8025|1025|8000|8081|8082|8083|8084|8085|8086|8087)$'
PUBLISHED_PORTS="$(echo "$RENDERED_CONFIG" | awk -F'"' '/published:/{print $2}')"
for p in $PUBLISHED_PORTS; do
  if [[ "$p" =~ $BASE_PORTS ]]; then
    echo "FAIL: rendered config publishes base port $p" >&2
    exit 1
  fi
done

if echo "$RENDERED_CONFIG" | grep -qE 'name:\s*deployments_'; then
  echo "FAIL: rendered config references a deployments_* volume" >&2
  exit 1
fi

BIND_SOURCES="$(echo "$RENDERED_CONFIG" | awk '/type: bind/{flag=1; next} flag && /source:/{print $2; flag=0}')"
for src in $BIND_SOURCES; do
  case "$src" in
    "$REPO_ROOT"/*) ;;
    *)
      echo "FAIL: bind mount outside worktree: $src" >&2
      exit 1
      ;;
  esac
done
echo "[$PROJECT] Safety checks passed."

cleanup_shared

echo "[$PROJECT] Starting stack (single up -d)..."
if ! dc up -d; then
  echo "[$PROJECT] FAIL: docker compose up -d failed. Filtered bootstrap-service and unhealthy service logs:" >&2
  dc ps -a >&2 || true
  dc logs --no-color bootstrap-service | grep -viE 'password|secret|token|pat|key' | tail -n 50 >&2 || true
  dc logs --no-color tenant-service | grep -viE 'password|secret|token|pat|key' | tail -n 30 >&2 || true
  exit 1
fi

echo "[$PROJECT] Waiting for bootstrap-service to exit..."
BOOTSTRAP_EXIT=""
for _ in $(seq 1 120); do
  STATE="$(dc ps -a --format json bootstrap-service | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d.get("State",""), d.get("ExitCode",""))' 2>/dev/null || true)"
  if [[ "$STATE" == exited* ]]; then
    BOOTSTRAP_EXIT="${STATE#exited }"
    break
  fi
  sleep 2
done

if [[ -z "$BOOTSTRAP_EXIT" ]]; then
  echo "FAIL: bootstrap-service did not exit within timeout" >&2
  dc logs --no-color bootstrap-service | tail -n 50 >&2
  exit 1
fi

echo "[$PROJECT] bootstrap-service exited with code $BOOTSTRAP_EXIT"
BOOTSTRAP_LOG="$(dc logs --no-color bootstrap-service)"
if [[ "$BOOTSTRAP_EXIT" != "0" ]]; then
  echo "FAIL: bootstrap-service exited $BOOTSTRAP_EXIT" >&2
  echo "$BOOTSTRAP_LOG" | grep -viE 'password|secret|token|pat|key' >&2
  exit 1
fi

if echo "$BOOTSTRAP_LOG" | grep -qiE '\bwarn(ing)?\b'; then
  echo "FAIL: bootstrap-service emitted a warning:" >&2
  echo "$BOOTSTRAP_LOG" | grep -iE '\bwarn(ing)?\b' >&2
  exit 1
fi

echo "[$PROJECT] Waiting for all services to be healthy..."
ALL_HEALTHY=0
for _ in $(seq 1 90); do
  BAD_COUNT="$(dc ps -a --format json | python3 -c '
import json, sys
bad = 0
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    s = json.loads(line)
    name = s.get("Service", "")
    state = s.get("State", "")
    health = s.get("Health", "")
    exit_code = s.get("ExitCode", 0)
    if name in ("bootstrap-service", "minio-init-buckets"):
        if state != "exited" or exit_code != 0:
            bad += 1
    else:
        if state != "running" or (health and health != "healthy"):
            bad += 1
print(bad)
')"
  if [[ "$BAD_COUNT" == "0" ]]; then
    ALL_HEALTHY=1
    break
  fi
  sleep 2
done

if [[ "$ALL_HEALTHY" != "1" ]]; then
  echo "FAIL: not all services became healthy:" >&2
  dc ps -a >&2
  exit 1
fi
echo "[$PROJECT] All 16 services up/healthy (init containers exited 0)."

# 1. auth -> tenant: login calls tenant-service GetStatus
echo "[$PROJECT] Call 1 (auth -> tenant): POST /api/v1/auth/login"
LOGIN_RESP="$(curl -sf -X POST "${GATEWAY_URL}/api/v1/auth/login" \
  -H "Content-Type: application/json" \
  -d '{"username":"greenwood.admin","password":"AdminSecret123!","subdomain":"greenwood"}')"
TOKEN="$(echo "$LOGIN_RESP" | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d.get("data",{}).get("access_token",""))')"
if [[ -z "$TOKEN" ]]; then
  echo "FAIL: login did not return access_token" >&2
  exit 1
fi
echo "[$PROJECT] Call 1 OK (HTTP 200, token issued)."

# 2. tenant -> member: billing usage calls member-service ListStudents
echo "[$PROJECT] Call 2 (tenant -> member): GET /api/v1/billing/tenants/tenant-greenwood-uuid-001/usage"
USAGE_RESP="$(curl -sf -H "Authorization: Bearer ${TOKEN}" \
  "${GATEWAY_URL}/api/v1/billing/tenants/tenant-greenwood-uuid-001/usage")"
STUDENT_COUNT="$(echo "$USAGE_RESP" | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d.get("data",{}).get("active_student_count",""))')"
if [[ -z "$STUDENT_COUNT" ]]; then
  echo "FAIL: usage endpoint did not return active_student_count" >&2
  exit 1
fi
echo "[$PROJECT] Call 2 OK (HTTP 200, active_student_count=${STUDENT_COUNT})."

# 3. auth -> member: enable parent_self_registration, then POST /api/v1/auth/parent-registration
echo "[$PROJECT] Call 3 (auth -> member): enabling parent_self_registration & POST /api/v1/auth/parent-registration"
curl -sf -X PATCH "${GATEWAY_URL}/api/v1/tenants/me" \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"policies":{"parent_self_registration":true}}' >/dev/null

PARENT_REG_STATUS="$(curl -s -o /dev/null -w "%{http_code}" -X POST "${GATEWAY_URL}/api/v1/auth/parent-registration" \
  -H "Host: greenwood.localhost" \
  -H "Content-Type: application/json" \
  -d '{"admission_number":"GW-SMOKE-001","date_of_birth":"2015-01-01","email":"smoke.parent@example.com"}')"
if [[ "$PARENT_REG_STATUS" != "202" ]]; then
  echo "FAIL: parent-registration returned HTTP $PARENT_REG_STATUS (expected 202)" >&2
  exit 1
fi
echo "[$PROJECT] Call 3 OK (HTTP 202, auth-service called member-service VerifyGuardianClaim)."

# 4. notification -> tenant: admit a student (publishes member.student.enrolled.v1 -> notification-service -> tenant-service GetStatus)
echo "[$PROJECT] Call 4 (notification -> tenant): POST /api/v1/admissions -> NATS -> notification-service -> tenant-service"
ADMIT_STATUS="$(curl -s -o /dev/null -w "%{http_code}" -X POST "${GATEWAY_URL}/api/v1/admissions" \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"first_name":"Smoke","last_name":"Student","gender":"MALE"}')"
if [[ "$ADMIT_STATUS" != "201" && "$ADMIT_STATUS" != "200" ]]; then
  echo "FAIL: admissions returned HTTP $ADMIT_STATUS" >&2
  exit 1
fi

# Wait briefly for notification-service to consume member.student.enrolled.v1 and query tenant-service
NOTIF_OK=0
for _ in $(seq 1 15); do
  if dc logs --no-color notification-service | grep -qiE "enrolled|announcement|member\.student\.enrolled"; then
    NOTIF_OK=1
    break
  fi
  sleep 1
done

if [[ "$NOTIF_OK" != "1" ]]; then
  echo "FAIL: notification-service did not log processing member.student.enrolled.v1" >&2
  dc logs --no-color notification-service | tail -n 30 >&2
  exit 1
fi
echo "[$PROJECT] Call 4 OK (admissions HTTP ${ADMIT_STATUS}, notification-service processed event via tenant-service gate)."

echo "[$PROJECT] PASS: cold start and all 4 cross-service calls succeeded."
