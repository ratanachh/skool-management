# Autonomous Engineering Pipeline (Developer ➔ Team Lead ➔ Tester)

Whenever tasked with developing, implementing, modifying, or refactoring features in this codebase, the agent must **automatically and autonomously execute the following 3-stage lifecycle in sequence** before concluding any task.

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
- **Test File Placement**: every test lives in the test file of the source file it tests. Applies to all roles, QA and Security included.
  1. `x.go` is tested in `x_test.go`; its database tests in `x_integration_test.go`. Same for every handler, service, repository and client.
  2. Add to the existing test file first. Create one only if the source file has none, with that exact name. Never create a file per bug, story, finding, review round or behaviour.
  3. A test that crosses several files goes with the file whose rule it proves (a form posted through a handler: that handler; a session check: the auth handler).
  4. Shared helpers stay in an existing test file of the package; access to unexported names only through one `export_test.go` per package.
  5. Where a package already keeps a topic in one older test file (for example `internal/assessment/portal_submission_test.go`), add to it instead of starting another.
  6. Names say the behaviour, never a story or finding id. A test-only PR that adds a new test file against these rules is a review failure.
- **Lint Gate**: `make lint` must report 0 issues. It enforces package boundaries and bans `ParseUnverified` and `c.Context()`.
- **Execute Verification**: Run `go test -v -race ./...` (or the affected package suite).
- **Zero-Tolerance Quality Gate**: Zero race conditions, zero compilation errors, and 100% test pass rate required.

---

## Autonomous Pipeline Execution Rule
**Do not stop after Stage 1 or ask the user to manually trigger the next stage.**
Seamlessly chain **Developer ➔ Team Lead Review & Auto-Fix ➔ Test Suite Execution & Verification** in a single continuous automated workflow.

---

## AI Product Team (Orca)
- Orca workers: read your role file in `team/roles/` first, then run `scripts/link-shared.sh` (links the untracked `docs/` into your worktree).
- Workflow, gates and hard limits: `team/WORKFLOW.md`. Full guide: `docs/GUIDE.md`. Decisions: `docs/decisions/`.
- Only the Team lead merges into `develop`; nobody pushes to `main` without a resolved release gate.
