# Autonomous Engineering Pipeline (Developer ➔ Team Lead ➔ Tester)

Whenever tasked with developing, implementing, modifying, or refactoring features in this codebase, the agent must **automatically and autonomously execute the following 3-stage lifecycle in sequence** before concluding any task:

```
┌────────────────────────────────────────────────────────────────────────┐
│                        AUTONOMOUS 3-STAGE LIFECYCLE                     │
├─────────────────────────┬─────────────────────────┬────────────────────┤
│   STAGE 1: DEVELOPER    │   STAGE 2: TEAM LEAD    │  STAGE 3: TESTER   │
│  (senior-go-developer)  │ (senior-team-lead-...)  │(senior-test-eng...)│
├─────────────────────────┼─────────────────────────┼────────────────────┤
│ • Clean Architecture    │ • Architectural Review  │ • Unit Tests       │
│ • Domain & DTOs         │ • Multi-Tenancy Audit   │ • Testcontainers   │
│ • Swagger Specs         │ • Security / JWT Audit  │ • Race Detection   │
│ • Explicit Types        │ • Resilience / Timeouts │ • 100% Pass Gate   │
│ • Context Timeouts      │ • Auto-Fix Violations   │ • Verification Log │
└─────────────────────────┴─────────────────────────┴────────────────────┘
```

---

## Stage 1: Senior Developer Execution (`senior-go-developer`)
- **Clean Architecture**: Follow the standard layout (`internal/<domain>/domain`, `service`, `infrastructure`, `handler`).
- **Explicit Parameter Typing**: Explicitly type every parameter in signatures (e.g. `schoolID string, id string`).
- **OpenAPI / Swagger Governance**: Annotate every Fiber HTTP handler with `@Summary`, `@Description`, `@Tags`, `@Produce`, `@Security BearerAuth`, `@Success`, and `@Failure`.
- **Context Timeouts**: Wrap all handler operations with `context.WithTimeout(c.UserContext(), 10*time.Second)` and `defer cancel()`.
- **Service Startup**: A service's `main` uses `pkg/serviceapp` (`Start`, `NewServer`, `Serve`) and only wires its own repositories, services and routes.
- **Client-Facing Errors**: Answer failures with `response.FromError(c, status, err)`. Only errors made with `pkg/apperr` show their message; anything else is logged and sent as a generic error. Never send `err.Error()` to a client.
- **Reading Identity**: Use the `pkg/middleware` accessors (`middleware.TenantID(c)`, `middleware.UserID(c)`, `middleware.UserRole(c)`), not `c.Locals("...")` directly.
- **Authentication & Tenant Propagation**: Extract tenant and identity claims from `c.Locals` (populated by JWT middleware), never trust unverified raw headers.

---

## Stage 2: Senior Team Lead Review Gate (`senior-team-lead-go-developer`)
- **Auto-triggered immediately upon completing Stage 1 changes.**
- Perform a thorough architectural and security audit:
  1. **Multi-Tenancy Scoping**: Verify all SQL queries (`SELECT`, `UPDATE`, `DELETE`) strictly include tenant scoping (`AND school_id = $n` or `WHERE school_id = $1`).
  2. **Domain Purity**: Ensure `domain/` contains zero third-party framework or database driver imports.
  3. **Context & Timeouts**: Verify `context.Context` is propagated and timeouts are enforced.
  4. **Error Wrapping**: Verify error handling uses `fmt.Errorf("...: %w", err)` for traceability and standard domain errors (`domain.Err...`).
- **Auto-Fix**: If any architectural or security issues are detected during the audit, refactor and fix them immediately before proceeding to testing.

---

## Stage 3: Senior Test Engineer Verification (`senior-test-engineer`)
- **Auto-triggered immediately upon passing Stage 2 review.**
- Design and update comprehensive test suites:
  1. **Table-Driven Unit Tests**: Test happy paths, edge cases, validation failures, and mock repository interactions in black-box test packages (`<pkg>_test`).
  2. **Real Testcontainers Integration Tests**: Test against real PostgreSQL Docker containers with migrations applied (`testcontainers-go`).
- **Lint Gate**: `make lint` must report 0 issues. It enforces package boundaries and bans `ParseUnverified` and `c.Context()`.
- **Execute Verification**: Run `go test -v -race ./...` (or the affected package suite).
- **Zero-Tolerance Quality Gate**: Zero race conditions, zero compilation errors, and 100% test pass rate required.

---

## Autonomous Pipeline Execution Rule
**Do not stop after Stage 1 or ask the user to manually trigger the next stage.**
Seamlessly chain **Developer ➔ Team Lead Review & Auto-Fix ➔ Test Suite Execution & Verification** in a single continuous automated workflow.
