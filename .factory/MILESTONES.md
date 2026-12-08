# Milestones

STATUS: FINAL 2026-12-08 (owner approved; decision 013). PM (Antigravity) keeps this file; the Increment 2 PRD and decisions 005–012 win.

| Release | Theme | Status | Source |
|---|---|---|---|
| v0.1.0 | Increment 1: real data on every existing page | 🚀 RELEASED (main `b7b56c4`) | decisions 002–004, 010–012 |
| v0.2.0 | Increment 2: PWA first, teacher tools, G1 teacher scope + Wave 0 factory unblockers | IN PROGRESS on `develop` | decisions 005–009, 013 |
| v0.2.x | Wave 1 structure: bootstrap package, academic/member file splits, tests next to source | PLANNED | decision 013 Q4, Q6, Q8 |
| v0.3.0 | Increment 3: academic setup editing (INC2-21, 25–28) | PLANNED | decisions 007–009 |
| v0.4.0 | Own services for billing, payroll and asset | PLANNED — needs ADR + owner start | decision 013 Q7 |

## v0.2.0 exit criteria
- [ ] Wave 0 rows 🟢 MERGED_DEV (W0-1, W0-2, W0-3, FU-I2-63)
- [ ] Every Increment 2 row in the release gate merged with QA PASS (+ Security PASS for security rows)
- [ ] INC2-24 evidence done; FU-I2-83 Linux/deployed run done
- [ ] Each open security finding closed or accepted in a decision record (private lane in `docs/ops/`)
- [ ] `make verify` green on `develop`; CI 5/5
- [ ] CHANGELOG drafted (`develop` vs `main`); owner approves `release/v0.2.0`

## v0.2.x exit criteria (structure)
- [ ] `cmd/bootstrap-service/main.go` only wires; logic in `internal/bootstrap`
- [ ] No non-generated academic/member file over ~600 lines
- [ ] Every domain's tests sit next to their source files; test count per package unchanged or higher
- [ ] `make verify` green

## v0.4.0 exit criteria (services)
- [ ] ADR accepted: data move, events, service tokens, gateway routes, compose, CI
- [ ] `cmd/billing-service`, `cmd/payroll-service`, `cmd/asset-service` with own migrations and DBs
- [ ] tenant-service, member-service and api-gateway no longer import billing, payroll, asset
