# QA report: FU-I2-89 leave overlap deadlock (PR #189)

VERDICT: PASS (Attempt 1/2)
SECURITY: PASS (no HIGH, MEDIUM or LOW; tenant scoping intact, no DB text reaches a client)

- Code under test: `fix/fu-i2-89-leave-overlap-deadlock` at `c81a65d`. Mode: Claude QA (Phase 1 + 1b). Backend only, so no Phase 2 browser run. Date: 2026-12-20.
- Tests run: `make verify` passed (exit 0, lint 0 issues, no race, no failing package). `go test -race -count=30 -run 'TestPostgresStaffLeaveReview_WithTestcontainers/parallel_overlapping' ./internal/member/service/` gave 30/30 PASS, 0 skipped, 0 races.

| Check | Result |
|---|---|
| Lock key is school + staff | PASS: `hashtextextended('member.staff_leave:' \|\| school_id \|\| ':' \|\| staff_id, 0)` (`internal/member/infrastructure/staff_leave_repo.go:26`). The ids are UUIDs and contain no `:`, so the string is unambiguous across schools. A 64-bit hash collision would only make two unrelated requests wait for each other. It cannot give a wrong result. |
| Lock is in the same transaction as the overlap check and the insert | PASS: `pg_advisory_xact_lock` is the first call in the ApplyLeave tx fn, made through `txRepo`, and comes before `ListLeaves` and `CreateLeave`. `LockStaffLeaves` refuses to run outside a `pgx.Tx`. The lock is released at commit or rollback, so every retry takes it again. |
| Retry is bounded and only on 40P01 and 40001 | PASS: `markConcurrentConflict` wraps only those two codes, from fn or from commit. `runInTxRetrying` makes at most 3 attempts (`maxTxAttempts`), stops early when the context is cancelled, and returns any other error at once. |
| After 3 attempts the client gets a 409 apperr, never DB text | PASS: `fmt.Errorf("%w: %w", ErrConcurrentRequest, pgErr)`. `apperr.Message` finds the apperr and `response.FromError` sends only its message. `failureStatus` maps it to 409. The unit test checks the client message. |
| A retry is safe (fn runs again) | PASS: each attempt starts from a rolled-back tx. The leave keeps the same ID, which is fine because the earlier insert was rolled back. The outbox event is appended again inside the new tx. |
| Tenant scoping | PASS: the lock key carries school_id. `ListLeaves` and `GetLeave` filter on `school_id`. `CreateLeave` writes `leave.SchoolID` from the caller's tenant. No new unscoped query. |
| Other `RunInTx` callers that can now get ErrConcurrentRequest (18 call sites in member) | No caller inspects the error by SQLSTATE. The original pg error stays wrapped, so `errors.As` still works. Handlers that use `failureStatus` now answer 409 "please try again" instead of a generic 500, which is an improvement. Some handlers use a fixed status: see QA-89-01. |

## Findings

- **QA-89-01 (INFO / nit, not blocking):** handlers that pass a fixed status to `FromError` now answer a deadlock with the wrong status. Before this PR a non-apperr error was always forced up to 500. Now the apperr keeps the status the handler passed:
  - `DeleteStaff` (`internal/member/handler/staff_handler.go:214`, fixed 404) answers **404** "another request changed the same records… please try again".
  - Portal writes that use `writeFailureStatus` (`internal/member/handler/portal_http_handler.go:71`, default 400) at lines 224, 313 and 350 answer **400**.
  - A client may decide not to retry on 400 or 404. Suggested fix: add `domain.ErrConcurrentRequest` → 409 to `writeFailureStatus`, and call `failureStatus(err, fiber.StatusNotFound)` in DeleteStaff. The message itself is client-safe, so there is no security impact.
- **QA-89-02 (INFO):** when `tx.Rollback` itself fails after a 40P01, `RunInTx` returns the rollback error without the ErrConcurrentRequest mark (`postgres_repo.go:48`). That path is not retried and gives a generic 500. This is acceptable and needs no change.
- **Test gaps (non-blocking):** nothing tests `markConcurrentConflict` directly: 40P01 and 40001 should be marked, and others such as 23P01 or 23505 should not. That test belongs in `postgres_repo_test.go` or the repo's integration test. No unit test case shows that a non-conflict error such as `ErrLeaveOverlap` is not retried (expect 1 run). No handler test shows that ErrConcurrentRequest maps to 409. The retry table test sits in `staff_leave_service_test.go`. `runInTxRetrying` lives in `member_service.go`, but the test proves ApplyLeave behaviour, so this placement is acceptable.

## Other: auth flake confirmed (not fixed)

`TestChangePassword/success_by_external_id` (`internal/auth/service/password_service_test.go:389`, and `success_by_internal_id` at :388) checks at :422 that the event payload does not contain `CurrentPassword`, and that value is `"old"`. The payload carries `LoginHint`, which is a base64url payload plus an HMAC signature (`internal/auth/service/login_hint.go:64-65`). It changes on every run and can contain `old` by chance: about 1 in 260k per token position, so roughly 1 in 2,000 runs for a token of ~150 characters. When that happens the test fails with "event payload leaks a password". Suggested value: one that cannot appear in base64url or any other payload field, e.g. `CurrentPassword: "Cur$ent Pa55!word#1"`. The `$`, space, `!` and `#` are outside the base64url alphabet and are not escaped by `encoding/json`. Alternatively, use a value with a long random part, e.g. `"cur-" + uuid.NewString() + "!"`.
