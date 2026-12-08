# Task Specs (factory rows)

Backlog rows (`INC2-*`, `FU-I2-*`) keep their specs in `docs/product/backlog.md` and `docs/ops/specs/build-*.md`.
This file holds only the factory's own rows (W0-*, W1-*). Max 40 lines each.

## W0-1 — Web client listens on PORT and serves /health
- **Status**: 🟢 MERGED_DEV #85 (`f54c7d2`)
- **Story**: As QA, I run two isolated web clients at once, so two lanes can be checked in parallel.
- **Release / Wave / Depends On**: v0.2.0 / 0 / —
- **Allowed Scope**: `client/web/cmd/web/main.go`; new `client/web/internal/handler/health.go` + `health_test.go`.
- **Acceptance Criteria**:
  - [x] Listens on `:$PORT`; falls back to `:3000` when `PORT` is empty; a non-numeric `PORT` fails at start with a clear log.
  - [x] `GET /health` returns 200 without a session, tenant lookup or gateway call; not rate-limited, not cached.
  - [x] Table-driven tests for the port choice and `/health` (httptest via Fiber `app.Test`).
  - [x] `make check` green; `make -C client/web check-390` unchanged.
  - [x] Docker image and compose still use 3000 (no compose change).
- **Out of Scope**: gateway routes, readiness checks of the gateway, any other web route.

## W0-2 — client/web is gofmt-clean and gated
- **Status**: 🟢 MERGED_DEV #86 (`075e466`)
- **Release / Wave / Depends On**: v0.2.0 / 0 / W0-1
- **Allowed Scope**: `client/web/**/*.go` except `*_templ.go` (gofmt only, no other edits); `Makefile` (`check`);
  `.github/workflows/ci.yml` (web job: one gofmt step).
- **Acceptance Criteria**:
  - [x] `gofmt -l` over client/web non-generated files prints nothing; the diff is whitespace/format only.
  - [x] `make check` fails on an unformatted client/web file; CI web job fails the same way.
  - [x] All client/web tests pass unchanged.
- **Out of Scope**: lint rule changes, renames, logic.

## W0-3 — CI builds Tailwind; output.css is no longer tracked
- **Release / Wave / Depends On**: v0.2.0 / 0 / W0-2
- **Allowed Scope**: `.github/workflows/ci.yml` (web-390 job), `.gitignore`, `client/web/static/css/output.css` (`git rm --cached`).
- **Acceptance Criteria**:
  - [ ] web-390 job runs the Tailwind build before `make check-390` and passes.
  - [ ] `output.css` is not in the index; `make generate` recreates it; Dockerfile build unchanged and green.
- **Out of Scope**: Tailwind config or class changes.

## W1-1 — bootstrap logic moves to internal/bootstrap
- **Release / Wave / Depends On**: v0.2.x / 1 / Wave 0 done
- **Allowed Scope**: `cmd/bootstrap-service/**`, new `internal/bootstrap/{service,infrastructure}/**`, `Makefile` SERVICES/run.
- **Acceptance Criteria**:
  - [ ] `cmd/bootstrap-service/main.go` only wires (< ~120 lines); behaviour and env vars unchanged.
  - [ ] Existing bootstrap behaviour covered by tests next to the moved files (+ integration test where it writes to Postgres).
  - [ ] compose bootstrap run unchanged (`deployments/` not edited); `make verify` green.
- **Out of Scope**: new seed data, Zitadel changes.

## W1-2 / W1-3 — split academic / member large files
- **Release / Wave / Depends On**: v0.2.x / 1 / Wave 0 done (W1-3 after W1-2)
- **Allowed Scope**: `internal/<academic|member>/{service,handler,infrastructure}/**` and that domain's tests.
- **Acceptance Criteria**:
  - [ ] No non-generated file over ~600 lines; split by sub-resource; pure moves (no logic change; diff reviewable as moves).
  - [ ] Routes, SQL text and Swagger output unchanged (`make openapi-gen` gives no diff).
  - [ ] Tests unchanged and green; `make verify` green.
- **Out of Scope**: renaming exported API, new behaviour.

## W1-4 … W1-6 — tests next to their source files (one domain per task)
- **Release / Wave / Depends On**: v0.2.x / 1 / for academic and member: W1-2, W1-3
- **Allowed Scope**: that domain's `*_test.go` and one `export_test.go` per package.
- **Acceptance Criteria**:
  - [ ] Every test sits in `x_test.go` / `x_integration_test.go` next to the `x.go` it proves (AGENTS.md rules 1–6).
  - [ ] Test function count per domain unchanged or higher; no assertion weakened; names describe behaviour.
  - [ ] `make verify` green with `-race`.
- **Out of Scope**: production code (a test needing an unexported name uses `export_test.go`, never a production change).
