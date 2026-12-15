# QA Report: INC2-14 Live Compose Smoke Rerun

**VERDICT: FAIL**

- **Date**: 2026-12-15
- **Code under test**: `origin/develop` `ac4b490` (`fix(compose): give tenant-service its settings encryption key (#177)`)
- **Target**: 10 consecutive cold starts on empty volumes with all 4 cross-service calls (`auth -> tenant`, `auth -> member`, `tenant -> member`, `notification -> tenant`)
- **Result**: 0/10 passed. Run 1 (`inc2smoke-1`) failed during `docker compose up -d` with `dependency failed to start: container inc2smoke-1-tenant-service-1 is unhealthy`; the series was stopped immediately per INC2-14 rules.

## Findings
- **Bootstrap**: `bootstrap-service` exited `0` with no warnings (all seed users, tenants, and platform settings created).
- **Cause**: All Go services in `deployments/docker-compose.yml` use `wget -q -O /dev/null http://localhost:808X/ready` inside `alpine:3.19`. BusyBox `wget` resolves `localhost` to `[::1]` and does not fall back to `127.0.0.1`, while Fiber v2 binds IPv4 `0.0.0.0:808X` only (`tcp4`). Every Go service healthcheck fails with `Connection refused` on `[::1]`, leaving `api-gateway` in `Created`.
- **Evidence**: [docs/qa/smoke-compose-inc2.md](file:///Users/ratana/orca/workspaces/skool-management/fix-inc2-14-compose-smoke/docs/qa/smoke-compose-inc2.md)
- **Reusable smoke tooling**: [scripts/compose-smoke/docker-compose.override.yml](file:///Users/ratana/orca/workspaces/skool-management/fix-inc2-14-compose-smoke/scripts/compose-smoke/docker-compose.override.yml) and [scripts/compose-smoke/smoke.sh](file:///Users/ratana/orca/workspaces/skool-management/fix-inc2-14-compose-smoke/scripts/compose-smoke/smoke.sh)
- **Leftovers**: None. All `inc2smoke-1` containers, volumes, networks, and the 9 `inc2smoke-1-*-service:latest` images were removed by exact name. Owner's `skool_*` containers and `deployments_*` volumes are unchanged.
