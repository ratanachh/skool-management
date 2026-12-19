# QA report: INC2-24 Increment 2 security and end-to-end evidence (release gate)

VERDICT: FAIL
SECURITY: FAIL

- Code under test: `develop` `ddbf441` (INC2-22 #181). Live stack: isolated Compose project `inc224qa`, started with `scripts/compose-smoke/` and its safety rules; web client on the host at port 18791; desktop Chrome 159. Date: 2026-12-19.
- Why FAIL: the end-to-end flow, scope on writes, logout, install and push all pass. The gate fails on AC6: rows it requires are still open (FU-I2-1, 3, 9, 10, 11, 23, FU-W5-1, SEC-73-14/15, zero mock paths). It also fails on the new SEC-INC2-24-01, which the owner made release-blocking.
- Safety: the owner's `skool_*` containers and `deployments_*` volumes were the same before and after, and `down -v` ran for `inc224qa` only.
- Test added (branch `fix/inc2-24-release-evidence`): `TestTeacherReadsOfResultsAndReportCardsAreScoped` in `internal/assessment/service/teacher_scope_integration_test.go`. It is skipped as a known bug (FU-I2-10). Without the skip it fails on all three reads. Lint on the package reports 0 issues.

| AC | Result | Evidence |
|---|---|---|
| 1 Teacher marks attendance and publishes own exam; parent sees both at 390 px | PASS | screenshots 01 to 08 |
| 2 No marks, attendance, grading or publish outside the teacher's class, section or subject, nor in another school; SEC-INC2-01 closed | PASS | 13 live requests, all 403/404 as required; existing tests named in docs/qa/inc2-release-tests.md; SEC-INC2-01 closed by #50 `02f2b4e` |
| 3 After logout no HTML in Cache Storage; refresh token rejected by the IdP | PASS (web client) | only the static precache is left (generic offline page en/km by design; PO to confirm); the old refresh token gets 401. SEC-INC2-24-01: API logout with a bearer does not revoke (open blocker) |
| 4 Installable on desktop and Android; 390 px CI green | PASS desktop; Android owner-run | no installability errors at `localhost:18791` (09-desktop-login-installable.png); `web-390` SUCCESS on #181, covering all 29 parent, student and teacher pages |
| 5 Absence push within one minute on desktop Chrome and Android | PASS desktop (about 5 s); Android owner-run | 05-push-watch.log; first live push check of INC2-18 (merged without QA by owner decision) |
| 6 Required FU/SEC rows Done | FAIL | open: FU-I2-1(a), FU-I2-3, FU-I2-9, FU-I2-10, FU-I2-11, FU-I2-23, FU-W5-1, SEC-73-14/15 (FU-I2-66/67), zero mock data paths. Merged but not Done: FU-I2-22 (new rows only) and FU-I2-29, 39, 45, 46 (real-gateway AC not re-run as its own test). Done: FU-W7-2/3/4/6/7/8, QA-46-02, FU-I2-8, 15 to 18, 21, 24, 58, 62, 63 (table with PRs and commits in docs/qa/inc2-release-tests.md) |
| 7 iOS push recorded as dropped (owner Q8) | DROPPED | not a failure |
| 8 Evidence in docs/qa and docs/security | DONE | docs/qa/inc2-release-tests.md, docs/security/inc2-release-security.md, docs/security/findings.md |

- Open blocker: SEC-INC2-24-01 (MEDIUM). Owner fix row, Lane B.
- Owner-run: AC4 and AC5 on Android, with the exact steps in docs/qa/inc2-release-tests.md.
- Open items for the owner:
  - FU-I2-81 (Khmer texts; fold the km texts of INC2-18 and INC2-22 into it);
  - FU-I2-82 and FU-I2-83 (owner checks);
  - FU-I2-86 (noticeboard polish, in progress).
