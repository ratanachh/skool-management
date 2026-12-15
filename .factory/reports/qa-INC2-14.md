# QA report: INC2-14 live Compose smoke (rerun 2026-12-15)

VERDICT: FAIL

- Code under test: develop `ac4b490` (includes FU-I2-21 `bbbc9fb` and #177). Harness at branch commit `4282c95`, with `scripts/compose-smoke/` only.
- Result: 0 of 10. Run 1 (`inc2smoke-1`) failed and the series stopped.
- Run 1: pre-up safety PASS. bootstrap-service exited 0 with no warning. tenant, academic, member, assessment, notification and finance services were `unhealthy`, `up -d` failed on "dependency tenant-service failed to start", and api-gateway was never created. None of the 4 cross-service calls could run. `down -v`: PASS.
- Cause (reproduced, deterministic): the compose healthchecks run `wget http://localhost:<port>/…`. BusyBox wget picks `[::1]` and does not fall back, and the services listen on tcp4 only (Fiber v2 default, no `Network` in `pkg/serviceapp`). Fix: use `127.0.0.1` in the 9 healthchecks, or listen on dual-stack `tcp`. This is backend work, then a fresh series at the new SHA.
- The earlier worker hit the same failure at `ac4b490`, so this is not luck.
- Harness hardened: each call is now proven by a 200 line in the receiving service's access log, sent from the calling container's IP. The parent-registration 202-only check and the nested policy PATCH were fixed. The gateway port is now 18790, because 18700 is held by a host QA process.
- Safety: the owner's `skool_*` containers and `deployments_*` volumes were identical before and after. Leftovers: none.
- Evidence: `docs/qa/smoke-compose-inc2.md`.
