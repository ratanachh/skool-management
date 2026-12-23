#!/usr/bin/env bash
set -euo pipefail

# Cold-start live Compose smoke test for the Skool platform.
# Usage: scripts/compose-smoke/smoke.sh [project-name]

PROJECT="${1:-inc2smoke-1}"
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
BASE_COMPOSE="${REPO_ROOT}/deployments/docker-compose.yml"
OVERRIDE_COMPOSE="${REPO_ROOT}/scripts/compose-smoke/docker-compose.override.yml"
SHARED_DIR="${REPO_ROOT}/deployments/zitadel-shared"
export SMOKE_GATEWAY_PORT="${SMOKE_GATEWAY_PORT:-18790}"
GATEWAY_URL="http://127.0.0.1:${SMOKE_GATEWAY_PORT}"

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
  local rc=$?
  if [[ "$rc" != "0" ]]; then
    echo "[$PROJECT] Failure diagnostics (filtered, no secrets):" >&2
    dc ps -a >&2 || true
    dc logs --no-color --tail 40 bootstrap-service auth-service tenant-service member-service notification-service api-gateway 2>/dev/null \
      | grep -viE 'password|secret|token|pat|key|authorization' >&2 || true
  fi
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

BASE_PORTS='^(5432|4222|8222|9000|9001|8090|5001|8025|1025|8000|8081|8082|8083|8084|8085|8086|8087|8088|8089|8091)$'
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
if lsof -nP -iTCP:"$SMOKE_GATEWAY_PORT" -sTCP:LISTEN >/dev/null 2>&1; then
  echo "FAIL: host port $SMOKE_GATEWAY_PORT is already in use" >&2
  exit 1
fi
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

# Each cross-service call is proven by the receiving service's own access log: a 200 line for the
# internal path, sent from the calling service's container IP. A gateway answer alone does not count.
service_ip() {
  docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$(dc ps -q "$1")"
}

# hits <receiving service> <caller IP> <path regex>: count of 200 access-log lines from that caller.
hits() {
  dc logs --no-color "$1" | grep -E "\| 200 \|" | grep -F "| $2 |" | grep -cE "$3 \|" || true
}

# show <receiving service> <caller IP> <path regex>: the last such line, for the evidence.
show() {
  dc logs --no-color "$1" | grep -E "\| 200 \|" | grep -F "| $2 |" | grep -E "$3 \|" | tail -n 1
}

# expect_hit <label> <receiving service> <caller IP> <path regex> <count before>
expect_hit() {
  local label="$1" target="$2" ip="$3" path="$4" before="$5" after
  for _ in $(seq 1 20); do
    after="$(hits "$target" "$ip" "$path")"
    if [[ "$after" -gt "$before" ]]; then
      echo "[$PROJECT] $label OK: $(show "$target" "$ip" "$path")"
      return 0
    fi
    sleep 1
  done
  echo "FAIL: $label: no new 200 line for $path from $ip in $target's access log" >&2
  dc logs --no-color "$target" | grep -E "$path \|" | tail -n 5 >&2 || true
  exit 1
}

AUTH_IP="$(service_ip auth-service)"
BILLING_IP="$(service_ip billing-service)"
NOTIF_IP="$(service_ip notification-service)"
STATUS_PATH='/tenant/status'
STUDENTS_PATH='/internal/students'
CLAIM_PATH='/guardians/verify-claim'

# 1. auth -> tenant: login asks tenant-service whether the school is in service.
echo "[$PROJECT] Call 1 (auth -> tenant): POST /api/v1/auth/login"
B="$(hits tenant-service "$AUTH_IP" "$STATUS_PATH")"
LOGIN_RESP="$(curl -s -X POST "${GATEWAY_URL}/api/v1/auth/login" \
  -H "Content-Type: application/json" \
  -d '{"username":"greenwood.admin","password":"AdminSecret123!","subdomain":"greenwood"}')"
TOKEN="$(echo "$LOGIN_RESP" | python3 -c 'import json,sys; d=json.load(sys.stdin); print((d.get("data") or {}).get("access_token",""))' 2>/dev/null || true)"
if [[ -z "$TOKEN" ]]; then
  echo "FAIL: login did not return an access token" >&2
  exit 1
fi
expect_hit "Call 1 (auth -> tenant)" tenant-service "$AUTH_IP" "$STATUS_PATH" "$B"

# 2. billing -> member: billing usage (super admin only) counts students through member-service.
echo "[$PROJECT] Call 2 (billing -> member): GET /api/v1/billing/tenants/tenant-greenwood-uuid-001/usage"
SA_LOGIN="$(python3 -c '
import json, sys
users = json.load(open(sys.argv[1]))
users = users if isinstance(users, list) else next(v for v in users.values() if isinstance(v, list))
u = next(x for x in users if x["username"] == "superadmin")
print(json.dumps({"username": u["username"], "password": u["password"], "subdomain": u["subdomain"]}))
' "${REPO_ROOT}/internal/bootstrap/infrastructure/seeds/users.json")"
SA_TOKEN="$(curl -s -X POST "${GATEWAY_URL}/api/v1/auth/login" -H "Content-Type: application/json" -d "$SA_LOGIN" \
  | python3 -c 'import json,sys; d=json.load(sys.stdin); print((d.get("data") or {}).get("access_token",""))' 2>/dev/null || true)"
if [[ -z "$SA_TOKEN" ]]; then
  echo "FAIL: super admin login did not return an access token" >&2
  exit 1
fi
B="$(hits member-service "$BILLING_IP" "$STUDENTS_PATH")"
USAGE_CODE="$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer ${SA_TOKEN}" \
  "${GATEWAY_URL}/api/v1/billing/tenants/tenant-greenwood-uuid-001/usage")"
if [[ "$USAGE_CODE" != "200" ]]; then
  echo "FAIL: usage returned HTTP $USAGE_CODE" >&2
  exit 1
fi
expect_hit "Call 2 (billing -> member)" member-service "$BILLING_IP" "$STUDENTS_PATH" "$B"

# 3. notification -> tenant: an admission publishes skool.member.student.enrolled; notification-service
# asks tenant-service whether the school is in service before announcing it.
ADMISSION_NO="SMOKE-$(date +%s)"
echo "[$PROJECT] Call 3 (notification -> tenant): POST /api/v1/admissions ($ADMISSION_NO)"
B="$(hits tenant-service "$NOTIF_IP" "$STATUS_PATH")"
ADMIT_BODY="$(curl -s -w '\n%{http_code}' -X POST "${GATEWAY_URL}/api/v1/admissions" \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Content-Type: application/json" \
  -d "{\"admission_number\":\"${ADMISSION_NO}\",\"first_name\":\"Smoke\",\"last_name\":\"Student\",\"gender\":\"MALE\",\"date_of_birth\":\"2015-01-01T00:00:00Z\",\"guardian_name\":\"Smoke Parent\",\"guardian_email\":\"smoke.parent@example.com\",\"guardian_relation\":\"FATHER\"}")"
ADMIT_CODE="$(echo "$ADMIT_BODY" | tail -n 1)"
if [[ "$ADMIT_CODE" != "201" && "$ADMIT_CODE" != "200" ]]; then
  echo "FAIL: admissions returned HTTP $ADMIT_CODE: $(echo "$ADMIT_BODY" | sed '$d' | head -c 400)" >&2
  exit 1
fi
expect_hit "Call 3 (notification -> tenant)" tenant-service "$NOTIF_IP" "$STATUS_PATH" "$B"
ANN_OK=0
for _ in $(seq 1 20); do
  if curl -s -H "Authorization: Bearer ${TOKEN}" "${GATEWAY_URL}/api/v1/announcements" | grep -q "New student enrolled: Smoke Student"; then
    ANN_OK=1
    break
  fi
  sleep 1
done
if [[ "$ANN_OK" != "1" ]]; then
  echo "FAIL: notification-service did not announce the enrolment after the tenant check" >&2
  exit 1
fi
echo "[$PROJECT] Call 3 result: announcement 'New student enrolled: Smoke Student' listed."

# 4. auth -> member: a parent registration request is checked against member-service's guardians.
echo "[$PROJECT] Call 4 (auth -> member): POST /api/v1/auth/parent-registration"
POLICY_CODE="$(curl -s -o /dev/null -w '%{http_code}' -X PATCH "${GATEWAY_URL}/api/v1/tenants/me" \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"parent_self_registration":true}')"
if [[ "$POLICY_CODE" != "200" ]]; then
  echo "FAIL: turning on parent self-registration returned HTTP $POLICY_CODE" >&2
  exit 1
fi
B="$(hits member-service "$AUTH_IP" "$CLAIM_PATH")"
REG_CODE="$(curl -s -o /dev/null -w '%{http_code}' -X POST "${GATEWAY_URL}/api/v1/auth/parent-registration" \
  -H "X-Tenant-Subdomain: greenwood" \
  -H "Content-Type: application/json" \
  -d "{\"admission_number\":\"${ADMISSION_NO}\",\"date_of_birth\":\"2015-01-01\",\"email\":\"smoke.parent@example.com\"}")"
if [[ "$REG_CODE" != "202" ]]; then
  echo "FAIL: parent-registration returned HTTP $REG_CODE (expected 202)" >&2
  exit 1
fi
expect_hit "Call 4 (auth -> member)" member-service "$AUTH_IP" "$CLAIM_PATH" "$B"
if dc logs --no-color auth-service | grep -q "Could not verify a parent registration request"; then
  echo "FAIL: auth-service logged a failed guardian check" >&2
  exit 1
fi

# 5. gateway -> storage: storage is not published, so a file goes in and comes back out only through
# the gateway, with its own limited key.
echo "[$PROJECT] Call 5 (gateway -> storage): POST /api/v1/assets/upload, then GET it back"
SMOKE_DIR="$(mktemp -d)"
SMOKE_PNG="${SMOKE_DIR}/smoke.png"
python3 -c 'import base64,sys; open(sys.argv[1],"wb").write(base64.b64decode("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="))' "$SMOKE_PNG"
UPLOAD_BODY="$(curl -s -w '\n%{http_code}' -X POST "${GATEWAY_URL}/api/v1/assets/upload" \
  -H "Authorization: Bearer ${TOKEN}" \
  -F "file=@${SMOKE_PNG};type=image/png" -F visibility=public -F category=smoke)"
rm -rf "$SMOKE_DIR"
UPLOAD_CODE="$(echo "$UPLOAD_BODY" | tail -n 1)"
if [[ "$UPLOAD_CODE" != "201" && "$UPLOAD_CODE" != "200" ]]; then
  echo "FAIL: asset upload returned HTTP $UPLOAD_CODE: $(echo "$UPLOAD_BODY" | sed '$d' | head -c 400)" >&2
  exit 1
fi
ASSET_PATH="$(echo "$UPLOAD_BODY" | sed '$d' | python3 -c 'import json,sys; print(((json.load(sys.stdin).get("data")) or {}).get("url",""))' 2>/dev/null || true)"
if [[ "$ASSET_PATH" != /api/v1/assets/public/* ]]; then
  echo "FAIL: asset upload did not return a gateway path: $ASSET_PATH" >&2
  exit 1
fi
READ_CODE="$(curl -s -o /dev/null -w '%{http_code}' "${GATEWAY_URL}${ASSET_PATH}")"
if [[ "$READ_CODE" != "200" ]]; then
  echo "FAIL: reading the uploaded asset back returned HTTP $READ_CODE" >&2
  exit 1
fi
echo "[$PROJECT] Call 5 result: uploaded and read back $ASSET_PATH through the gateway."

echo "[$PROJECT] PASS: cold start and all 5 cross-service calls succeeded."
