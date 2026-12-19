# QA report: FU-I2-10 teacher read scope (PR #185)

VERDICT: FAIL (Attempt 1/2)
SECURITY: FAIL (one LOW, SEC-185-01; no HIGH or MEDIUM)

- Code under test: `fix/fu-i2-10-teacher-read-scope` at `46fab7d`. Mode: Claude QA plus Team lead review. Live: isolated Compose project `fui210qa` (scripts/compose-smoke/ safety checks passed), web client on the host at port 18791. Date: 2026-12-20.
- Why FAIL: the section attendance summary and the low-attendance alerts still count PERIOD records of subjects the teacher may not read. The PR's own PERIOD rule is not applied to these two reads (SEC-185-01, LOW, same school, counts only). Everything else in the row passes.
- Tests Run: `make verify` passed (exit 0, lint 0 issues, no race, all packages ok).

| Check | Result |
|---|---|
| Target bug (INC2-24 proof repeated live): G10 MATH teacher reads untaught-subject results, report card, class cards | FIXED: 404 on all three; own MATH rows only on a mixed exam; admin sees all |
| Test fails before, passes after | `TestTeacherReadsOfResultsAndReportCardsAreScoped`: failed on develop (INC2-24, skipped there), unskipped and passing here |
| 404 gives no existence oracle (another school's exam vs unknown id, out of scope vs unknown) | PASS: identical 404 body |
| Section summary needs `class_id` for teachers; other section or class gives 404 | PASS |
| PERIOD read rule on records (list, stats, report-card attendance) | PASS |
| PERIOD read rule on section summary and alerts | FAIL: SEC-185-01 |
| Per-pupil section filter after a class or section change | No leak outside the teacher's current pupils; behaviour noted as INFO |
| Parent and student portal still enforce own child and self; admin unchanged | PASS |
| Scope failure gives 503 (fail closed) | PASS (`TestTeacherReadsFailClosedWhenScopeUnavailable`) |
| Web teacher, admin and parent pages | PASS: 200, no 5xx in the web log |

- Live Browser URL Tested: N/A (backend change; web pages checked over HTTP at `http://127.0.0.1:18791`).
- Bugs Found: SEC-185-01. Repro and suggested fix are in docs/security/findings.md.
- Test added: `TestTeacherAttendanceSummariesCountOnlyReadableRecords` in `internal/assessment/service/teacher_scope_integration_test.go`, skipped as a known bug. Without the skip it fails: the summary shows 1 present and 1 absent, and the alert shows 2 days at 50%.
- Other Bugs: none found. Searched every teacher GET route of assessment. The remaining reads (exam, schedule and grading-scale metadata) hold no marks. Homework was scoped earlier.
- Test Gaps: changed service functions have 67 to 100% coverage. The handler figures read 0% only because the integration tests drive the handlers from the service package. The OpenAPI specs were not regenerated, as the PR says.
- Safety: the owner's `skool_*` containers and `deployments_*` volumes were the same before and after. `down -v` ran for `fui210qa` only, and its images were removed.
