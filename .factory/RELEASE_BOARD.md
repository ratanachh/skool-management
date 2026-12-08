# Release Board

STATUS: FINAL 2026-12-08 (owner approved; decision 013). Wave order as below: Wave 0 → Wave 1 (structure) → Wave 2 (Increment 2). Thin layer: rows point to `docs/product/backlog.md` (stories, FU rows) and
`docs/security/findings.md` (SEC ids). Those files and the owner's start/merge words (`docs/ops/specs/owner-*.md`) win
over this board. Task specs for W* rows: `.factory/TASKS.md`. Snapshot of develop: `4a398f3`; main: `b7b56c4` (v0.1.0).

Branches: `develop` = integration (`feat/*`, `fix/*` → PR → CI green → QA PASS → owner word → squash merge → 🟢 MERGED_DEV).
`main` = protected production, only via `release/vX.Y.Z` or `hotfix/<id>-<slug>` with human approval → 🚀 RELEASED_PROD.
Rules: P0 lane blocks new dispatch · lowest unfinished Wave only · max 2 lanes with zero overlapping `Allowed Scope` ·
2 attempts then BLOCKED_HUMAN · security rows need QA + Security PASS (details stay in untracked `docs/`) · "start given" / "merge NOT given" are the owner's words.

Statuses: TODO · READY (start given) · IN_PROGRESS · QA · FIXING · BLOCKED_HUMAN · WAITING_OWNER · 🟢 MERGED_DEV

## P0 Active Fixes (stop-the-line)
| ID | Branch | Severity | Allowed Scope | Status | Attempts | Worktree |
|---|---|---|---|---|---|---|
| — | | | | develop green (CI 5/5 at `4a398f3`) | | |

## Wave 0 — factory unblockers + owner's next in-order row
| ID | Lane | Release | Allowed Scope | Depends On | Status | Attempts | Worktree |
|---|---|---|---|---|---|---|---|
| W0-1 web `PORT` + `/health` | A | v0.2.0 | `client/web/cmd/web/main.go`, `client/web/internal/handler/health.go` (+ `_test.go`) | — | READY (Q5 yes) | 0 | |
| FU-I2-63 | B | v0.2.0 | `internal/asset/**`, `internal/gateway/handler/asset*`, `pkg/storage/**` (spec `docs/ops/specs/build-fu-i2-63.md` still to write) | #82 merged ✅ | READY (start given 2026-11-30 "2 yes"; merge NOT given) | 0 | |
| W0-2 gofmt `client/web` + gate | A | v0.2.0 | `client/web/**/*.go` (format only, no `*_templ.go`), `Makefile` check, `.github/workflows/ci.yml` web job | W0-1 | TODO | 0 | |
| W0-3 CI builds Tailwind, untrack `output.css` | A | v0.2.0 | `.github/workflows/ci.yml` web-390 job, `.gitignore`, `client/web/static/css/output.css` (delete from index) | W0-2 | TODO | 0 | |

## Wave 1 — structure (decision 013 Q4, Q6, Q8); starts when Wave 0 is all 🟢
| ID | Lane | Release | Allowed Scope | Depends On | Status |
|---|---|---|---|---|---|
| W1-1 bootstrap → `internal/bootstrap` | A | v0.2.x | `cmd/bootstrap-service/**`, new `internal/bootstrap/**`, `Makefile` SERVICES/run | — | TODO |
| W1-2 split academic large files | B | v0.2.x | `internal/academic/{service,handler,infrastructure}/**`, `internal/academic/*_test.go` | — | TODO |
| W1-3 split member large files | B | v0.2.x | `internal/member/{service,handler,infrastructure}/**`, `internal/member/*_test.go` | W1-2 | TODO |
| W1-4 tests next to source: auth | A | v0.2.x | `internal/auth/**/*_test.go`, `internal/auth/**/export_test.go` | W1-1 | TODO |
| W1-5 … tenant, platform, billing, finance, notification, assessment, gateway | A/B | v0.2.x | that domain's `*_test.go` only | one domain per task | TODO |
| W1-6 tests next to source: academic, member | B | v0.2.x | that domain's `*_test.go` only | W1-2, W1-3 | TODO |

## Wave 2 — Increment 2 (v0.2.0) remaining, owner's order (`owner-continue-in-order.md`)
| ID | Area | Depends On | Status (backlog wording) |
|---|---|---|---|
| FU-I2-65 | asset | FU-I2-58 ✅; no file overlap with FU-I2-63 | READY: start given ("3 yes"), merge NOT given |
| FU-I2-15 + 16 + 18 (one PR) attendance keys | academic | owner Q-1 consent | WAITING_OWNER |
| FU-I2-17, FU-I2-24 | academic | before INC2-04 merge | TODO |
| INC2-03 exam publish endpoint | assessment | INC2-01 ✅ | TODO |
| INC2-04 teacher attendance grid | both | FU-I2-15/16/18 | BLOCKED_HUMAN |
| INC2-06 teacher homework grading | web | INC2-01 ✅, INC2-02 ✅ | TODO |
| INC2-08 exam marksheet + publish | web | INC2-03, INC2-07 ✅ | TODO |
| INC2-09 PWA foundation | web | — | TODO |
| INC2-11 security headers + CSP | web | INC2-09 | TODO |
| INC2-12 logout revokes session | both | INC2-09 | TODO |
| INC2-13 per-role session lengths | both | INC2-12 | TODO |
| INC2-14 live compose smoke | ops | FU-I2-21 | TODO |
| INC2-16 push subscription storage | notification | C-1 ADR, O7 | TODO |
| INC2-17 event payloads carry pupil IDs | backend | INC2-03 | TODO |
| INC2-18 Web Push sending | notification | 02, 04, 08, 16, 17 | TODO |
| INC2-19 notifications in web app | web | 09, 12, 16 | TODO |
| INC2-20 teacher dashboard on real data | both | INC2-01 ✅ | TODO |
| INC2-22 noticeboard (may slip) | both | 18, 19 | TODO |
| INC2-23 Play TWA build (may slip) | web | 09, 11 | TODO |
| INC2-24 security + e2e evidence (release gate) | tests | every other row | TODO |
| FU-I2-81 Khmer texts · 82 Zitadel password max · 83 Linux/deployed run | — | owner / release gate | WAITING_OWNER |
Increment 3 (not this release): INC2-21 (PR #62 kept), INC2-25 to 28.

## Security lane
Open security findings and their fix rows are tracked privately in `docs/ops/factory-security-lane.md` and
`docs/security/findings.md` (both untracked; this repository is public). Never copy finding details into tracked files.

## Done (this board)
| ID | PR | Merged at |
|---|---|---|
| FU-I2-62 | #82 | `4a398f3` |
