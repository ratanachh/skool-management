# Phase 0 Audit Report — skool-management

STATUS: ANSWERED 2026-12-08 (owner answers in §8, decision 013) — read-only audit, 2026-12-08, `develop` at `4a398f3`. No production code changed.
Evidence: `git`, `grep`, `find`, `wc`, and one `make check` run (results in §6). Existing architecture
docs were read by heading only: `docs/arch/architecture.md`, `standards.md`, `tech-debt.md`.

## 1. Binary → domain → data → image → API map

| Binary (`cmd/`) | main LOC | `internal/*` used | Migrations | Dockerfile | OpenAPI | Status |
|---|---|---|---|---|---|---|
| api-gateway | 57 | gateway (+ asset via gateway) | — | `Dockerfile.gateway` | merged `swagger.yaml` | Complete |
| auth-service | 113 | auth (+ platform via auth) | auth (6) | `Dockerfile.auth` | services/auth | Complete |
| tenant-service | 169 | tenant, platform, **billing** | tenant (22) | `Dockerfile.tenant` | services/tenant | Complete |
| academic-service | 79 | academic | academic (8) | `Dockerfile.academic` | services/academic | Complete |
| member-service | 97 | member, **payroll** | member (12, holds payroll tables) | `Dockerfile.member` | services/member | Complete |
| assessment-service | 94 | assessment | assessment (8) | `Dockerfile.assessment` | services/assessment | Complete |
| notification-service | 113 | notification | notification (8) | `Dockerfile.notification` | services/notification | Partial (no integration tests) |
| finance-service | 84 | finance | finance (4) | `Dockerfile.finance` | services/finance | Complete |
| bootstrap-service | **1756** | academic, member, platform, tenant | uses tenant/academic/member DBs | `Dockerfile.bootstrap-service` | — | Partial (logic lives in `cmd/`) |
| identity-keygen / service-keygen | 22 / 31 | — | — | — | — | Tools |
| client/web (own module) | — | via gateway HTTP | — | `client/web/Dockerfile` | — | Complete; 71 `.templ` files |

## 2. The four "orphan-looking" modules

None is orphaned; each is a **sub-domain hosted inside another service binary**:
- `internal/asset` (handler + service only, 2 files, 4 tests): mounted by the **gateway** (`internal/gateway/router.go`), stores files in MinIO via `pkg/storage`. No `domain/` or `infrastructure/` layer. TD-08/TD-09 are about it.
- `internal/billing` (full 4 layers, 20 files, 9 tests, 0 integration): wired only by `cmd/tenant-service`; its tables live in `migrations/tenant` (subscription/plan/invoice). Lowest test density of the full-layer domains.
- `internal/payroll` (4 layers, 13 files, 8 tests, 1 integration): wired by `cmd/member-service`; tables in `migrations/member`. TD-10 (thin handler tests) still applies.
- `internal/platform` (4 layers, 13 files, 11 tests, 0 integration): platform/super-admin settings; used by tenant-service, bootstrap-service, and imported by `internal/auth` and `internal/tenant` (cross-domain import).

## 3. Layering consistency (reference: `internal/auth` = domain/handler/infrastructure/service)

| Domain | Layers | Non-test files | Test files (integ.) | Tests at package root |
|---|---|---|---|---|
| academic | 4/4 | 15 | 10 (2) | 10 |
| assessment | 4/4 | 18 | 36 (10) | 29 |
| auth | 4/4 | 13 | 18 (1) | 17 |
| billing | 4/4 | 20 | 9 (0) | 6 |
| finance | 4/4 | 18 | 13 (1) | 9 |
| member | 4/4 | 15 | 11 (1) | 8 |
| notification | 4/4 | 8 | 7 (0) | 7 |
| payroll | 4/4 | 13 | 8 (1) | 0 |
| platform | 4/4 | 13 | 11 (0) | 11 |
| tenant | 4/4 | 13 | 17 (2) | 10 |
| gateway | handler, service, + `tenantresolver/` | 20 | 29 (0) | 6 |
| asset | handler, service | 2 | 4 (0) | 0 |

Checks that came back clean: domain packages import only `pkg/apperr`, `pkg/rbac`, `pkg/settingsfields` and sibling `domain` packages (no frameworks or drivers); 0 direct `c.Locals("...")` reads in `internal/`; 0 `err.Error()` sent in JSON; 0 TODO/FIXME.

## 4. Structural inconsistencies & technical debt (exact paths)

1. **Test placement vs. the rule in `AGENTS.md`** ("`x.go` is tested in `x_test.go`"): most domains keep tests at the package root (e.g. `internal/academic/service_test.go` tests `internal/academic/service/academic_service.go`). By filename, 13/13 auth, 15/15 academic, 13/13 platform, 8/8 notification source files have no same-name test. Rule is written for new tests; old layout was never migrated.
2. **Very large files**: `internal/academic/service/academic_service.go` 1509, `academic/handler/http_handler.go` 1355, `academic/infrastructure/postgres_repo.go` 1316, `member/service/member_service.go` 1192, `member/infrastructure/postgres_repo.go` 1153, `member/handler/http_handler.go` 1117. They are hotspots for 2-lane conflicts.
3. **`cmd/bootstrap-service/` holds 1756 lines of logic** in `main` packages, against "main only wires" (AGENTS.md, Service Startup). It is also missing from `Makefile` `SERVICES`/`run`.
4. **Hosted sub-domains** (billing in tenant-service, payroll in member-service, asset in gateway) are not documented as such anywhere an agent reads first; `make test-tenant`/`test-member`/`test-gateway` include them, which is the only hint.
5. **Cross-domain imports**: `internal/auth` and `internal/tenant` import `internal/platform`; `domain` packages import other domains' `domain` (tenant, finance, billing, payroll, assessment).
6. **`client/web` is not gofmt-clean** (dozens of files under `internal/client`, `tools.go`, …). CI only runs gofmt on `pkg internal cmd`, so `make check` mirrors that (see §6).
7. **`client/web/cmd/web/main.go:163` listens on a hard-coded `:3000`**: two QA lanes cannot run the web client at once; `.factory/scripts/qa-server.sh` needs it to read `PORT`. Web also has no `/health` route (QA polls `/`).
8. **`client/web/static/css/output.css` is tracked** but is now in `.gitignore` per the blueprint. CI `check-390` builds web without running Tailwind, so it depends on the tracked file; untracking it needs a CI step first.
9. **`pkg/`: 14 of 52 source files have no same-name test**.
10. **`docs/` is untracked** (linked into worktrees by `scripts/link-shared.sh`); `CLAUDE.md` pointed at `docs/requirements/overview.md`, which does not exist (requirements live in `docs/arch/requirements.md`).
11. **Two Orca systems now coexist**: `team/` (13 roles, `team/WORKFLOW.md`, `docs/ops/*`, CEO/PO gates, run `run_aee74bb451b8`) and the new `.factory/` (5 roles). Their boards differ (`docs/ops/coordinator-handover.md`, `gate-queue.md` vs `.factory/RELEASE_BOARD.md`).
12. **Merge path conflict**: `.factory/scripts/merge-and-cleanup.sh` merges locally and runs `git push origin develop`; the current flow merges PRs on GitHub after CI 5/5. A protected `develop` will refuse the push.
13. Existing register `docs/arch/tech-debt.md` TD-01..TD-19 still applies (money as float64 TD-02/03, MinIO maintenance TD-05, Fiber v2 TD-07, in-memory rate limit TD-12, …); not re-audited here.

## 5. Deployments & isolated QA

`deployments/docker-compose.yml`: postgres 16 (`skool_postgres`, one DB per service: `skool_auth`, `skool_tenant`, …), NATS 2.10 JetStream, MinIO (+ init buckets), Zitadel API + login, Mailpit, bootstrap-service, gateway (8000) and the 7 services (8081–8087, loopback only since #75). Tests: `deployments/compose_hosts_test.go`, `compose_host_rules_test.go`.
Isolated QA (`qa-server.sh`): reuses the shared Postgres/Zitadel/MinIO, creates `skool_qa_<PORT>_<svc>` DBs (services migrate on boot), starts a private NATS container, and runs every binary on derived ports. Shared Zitadel and MinIO are not isolated.

## 6. Gate run

`make check` (new target) on this checkout: gofmt OK, `go vet` OK, golangci-lint **0 issues** (root + client/web), race unit tests (`-short`) **PASS — 77 packages ok, 0 FAIL** (2026-12-08). `make generate` left no diff in tracked files. Integration tests (`make verify`) not run in Phase 0.

## 7. Decision questions for the owner

1. **Which system leads?** Replace `team/` + `docs/ops` with `.factory/`, run both, or keep `.factory/` as a thin layer over the existing roles and boards?
2. **Merge path**: keep GitHub PR merges (CI 5/5) and change `merge-and-cleanup.sh` to merge via `gh pr merge`, or allow direct local merge + push to `develop`?
3. **Golden Reference service**: `internal/auth` (cleanest layering, 1 integration test) or `internal/assessment` (most tests, 10 integration)? Recommendation: `internal/assessment` for tests, `internal/auth` for layering.
4. **Test placement migration**: move root-level tests next to their source files (Wave 0, mechanical), or apply the rule only to new tests?
5. **Wave 0 code fixes** — approve: web reads `PORT` (+ `/health`), gofmt `client/web` and gate it in CI, generate `output.css` in CI then untrack it?
6. **bootstrap-service**: move its logic into `internal/bootstrap` (service + infra) so `main` only wires?
7. **Hosted sub-domains**: keep billing/payroll/asset inside tenant/member/gateway binaries (document it), or plan own services?
8. **Large files**: split academic and member service/handler/repo files before parallel work touches them?
9. **Open release work**: does `.factory/RELEASE_BOARD.md` import the Increment 2 backlog and the open security findings from `docs/ops/coordinator-handover.md`, or does it start empty?
10. **Agy for QA**: blueprint routes QA/PM to Antigravity; is that account set up in Orca Settings (Part 1 pre-flight)?

## 8. Owner answers (2026-12-08, `docs/decisions/013-factory-layer-and-phase-0-answers.md`)

1 thin layer over `team/` + `docs/ops` · 2 GitHub PR merges only · 3 auth = layering, assessment = tests · 4 move root tests next to source ·
5 Wave 0 tooling yes · 6 `internal/bootstrap` yes · 7 own services for billing, payroll, asset · 8 split large files yes ·
9 import Increment 2 backlog + open security findings (kept in untracked `docs/`) · 10 Antigravity for QA/PM yes.

Update 2026-12-08 (decision 014): the owner retired `team/` after all; the five `.factory/roles/` are now the only roles (see `ARCHITECTURE.md` §0).
