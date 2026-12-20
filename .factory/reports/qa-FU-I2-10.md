# QA report: FU-I2-10 teacher read scope (PR #185)

VERDICT: PASS (Attempt 2/2)
SECURITY: PASS (SEC-185-01 fixed; no HIGH, MEDIUM or LOW open)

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
| PERIOD read rule on section summary and alerts | Round 1 FAIL (SEC-185-01); round 2 PASS |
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

## Round 2 (head `f60ecb2`, 2026-12-20)

- Code under test: `fix/fu-i2-10-teacher-read-scope` at `f60ecb2`. Live: isolated Compose project `fui210qa2` (scripts/compose-smoke/ safety checks passed), started only after the PR #186 project `qafu19` had gone down. Round 1 passing items are kept.
- Tests Run: `make verify` passed (exit 0, lint 0 issues, no race, no failing package).

| Check | Result |
|---|---|
| SEC-185-01: teacher section summary, school summary and low-attendance alerts count only readable records | FIXED: live, a MATH teacher's figures leave out the CS-101 PERIOD records and still count DAILY and MATH records |
| Head teacher counts every record of the section | PASS: same figures as the admin |
| Teacher with no grant | PASS: 404 on section summary and class alerts, empty school summary |
| Admin figures unchanged (SQL aggregates) | PASS |
| Test fails before, passes after | `TestTeacherAttendanceSummariesCountOnlyReadableRecords` unskipped and passing; new unit test `TestTeacherAttendanceAggregatesCountOnlyReadableRecords` |
| Performance of the aggregates built in the service | RISK noted: PERF-185-02 (LOW, not security) |

- Performance (PERF-185-02, LOW): a teacher's alerts load every record of every granted class over all dates into memory before counting. With 232,750 records in one section, teacher alerts took about 0.87 s per request against 0.06 s for the admin's SQL aggregate. It grows with history and with the number of granted classes. Not blocking; suggested follow-up row: apply the read rule in SQL, or at least bound alerts to the current academic year.
- Other bugs: none new. Pre-existing INFO and a minor test gap (the `dayRecordFirst` tie-break) are listed with the details in docs/security/findings.md.
- Safety: the owner's `skool_*` containers and `deployments_*` volumes were the same before and after. `down -v` ran for `fui210qa2` only, and its images were removed.
