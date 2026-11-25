package handler_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// TestQA30_MemberPortal_NoMutationAndStudentRouteIsolation is the second-vendor QA check for
// INC1-30. It proves:
//   - the six POSTs skipped under SEC-INC1-30-01 (400 instead of 403/404) write no rows, so the
//     known finding is a status-code defect only, not a data mutation;
//   - list routes that carry no :studentId (/student/leave-requests, /parent/ptm-appointments,
//     /parent/children) show another family's or another school's data to nobody, with a positive
//     control so the "not contains" checks cannot pass on an empty fixture.
func TestQA30_MemberPortal_NoMutationAndStudentRouteIsolation(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	app, repo, svc := sec30MemberApp(t, pool)
	f := sec30SeedMemberFixture(t, ctx, repo, svc)

	const (
		ownReason  = "QA30 own family leave"
		ownAgenda  = "QA30 own family agenda"
		forgedNote = "QA30 forged write"
	)
	leaveBody := func(reason string) string {
		return `{"start_date":"2026-12-01T00:00:00Z","end_date":"2026-12-02T00:00:00Z","reason":"` + reason + `"}`
	}
	ptmBody := func(staffID, agenda string) string {
		return `{"staff_id":"` + staffID + `","requested_at":"2026-12-05T09:00:00Z","duration_minutes":15,"agenda":"` + agenda + `"}`
	}

	if st, raw := sec30MemberCall(t, app, http.MethodPost, "/api/v1/parent/children/"+f.childA1.ID+"/leave-requests", f.schoolA, f.guardianA1.UserID, "PARENT", leaveBody(ownReason)); st != http.StatusCreated {
		t.Fatalf("seed own leave: %d (%s)", st, raw)
	}
	if st, raw := sec30MemberCall(t, app, http.MethodPost, "/api/v1/parent/children/"+f.childA1.ID+"/ptm-appointments", f.schoolA, f.guardianA1.UserID, "PARENT", ptmBody(f.staffA.ID, ownAgenda)); st != http.StatusCreated {
		t.Fatalf("seed own PTM: %d (%s)", st, raw)
	}

	countRows := func(t *testing.T) (leaves, ptms, forged int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM student_leave_requests WHERE school_id IN ($1, $2)`, f.schoolA, f.schoolB).Scan(&leaves); err != nil {
			t.Fatalf("count leaves: %v", err)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM ptm_appointments WHERE school_id IN ($1, $2)`, f.schoolA, f.schoolB).Scan(&ptms); err != nil {
			t.Fatalf("count ptm: %v", err)
		}
		var fl, fp int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM student_leave_requests WHERE school_id IN ($1, $2) AND reason = $3`, f.schoolA, f.schoolB, forgedNote).Scan(&fl); err != nil {
			t.Fatalf("count forged leaves: %v", err)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM ptm_appointments WHERE school_id IN ($1, $2) AND agenda = $3`, f.schoolA, f.schoolB, forgedNote).Scan(&fp); err != nil {
			t.Fatalf("count forged ptm: %v", err)
		}
		return leaves, ptms, fl + fp
	}

	t.Run("SEC-INC1-30-01 rejected POSTs write no rows", func(t *testing.T) {
		beforeL, beforeP, _ := countRows(t)
		if beforeL != 1 || beforeP != 1 {
			t.Fatalf("baseline leaves=%d ptm=%d, want 1/1", beforeL, beforeP)
		}
		callers := []struct {
			name, tenantID, userID, staffID string
		}{
			{"a/other family same school", f.schoolA, f.guardianA2.UserID, f.staffA.ID},
			{"b/parent of another school", f.schoolB, f.guardianB1.UserID, f.staffB.ID},
			{"d/no guardian record", f.schoolA, "usr-qa30-orphan", f.staffA.ID},
		}
		for _, c := range callers {
			for _, req := range []struct{ suffix, body string }{
				{"/leave-requests", leaveBody(forgedNote)},
				{"/ptm-appointments", ptmBody(c.staffID, forgedNote)},
			} {
				st, raw := sec30MemberCall(t, app, http.MethodPost, "/api/v1/parent/children/"+f.childA1.ID+req.suffix, c.tenantID, c.userID, "PARENT", req.body)
				if st < 400 || st >= 500 {
					t.Errorf("%s POST %s: status %d, want a 4xx rejection (%s)", c.name, req.suffix, st, raw)
				}
				for _, secret := range []string{"Dara", "ADM-A1", ownReason, ownAgenda} {
					if strings.Contains(string(raw), secret) {
						t.Errorf("%s POST %s leaked %q: %s", c.name, req.suffix, secret, raw)
					}
				}
				t.Logf("%s POST %s -> %d", c.name, req.suffix, st)
			}
		}
		afterL, afterP, forged := countRows(t)
		if afterL != beforeL || afterP != beforeP || forged != 0 {
			t.Errorf("rejected POSTs mutated data: leaves %d->%d, ptm %d->%d, forged rows=%d", beforeL, afterL, beforeP, afterP, forged)
		}
	})

	t.Run("student and parent list routes hide other families and schools", func(t *testing.T) {
		// Positive controls: the owner sees the data, so the negative checks below are not vacuous.
		if st, raw := sec30MemberCall(t, app, http.MethodGet, "/api/v1/student/leave-requests", f.schoolA, f.childA1.UserID, "STUDENT", ""); st != http.StatusOK || !strings.Contains(string(raw), ownReason) {
			t.Fatalf("control: student A1 own leave list = %d %s", st, raw)
		}
		if st, raw := sec30MemberCall(t, app, http.MethodGet, "/api/v1/parent/ptm-appointments", f.schoolA, f.guardianA1.UserID, "PARENT", ""); st != http.StatusOK || !strings.Contains(string(raw), ownAgenda) {
			t.Fatalf("control: parent A1 own PTM list = %d %s", st, raw)
		}
		if st, raw := sec30MemberCall(t, app, http.MethodGet, "/api/v1/parent/children", f.schoolA, f.guardianA1.UserID, "PARENT", ""); st != http.StatusOK || !strings.Contains(string(raw), "Dara") {
			t.Fatalf("control: parent A1 children = %d %s", st, raw)
		}

		cases := []struct {
			name, path, tenantID, userID, role string
		}{
			{"a/student A2 leave list", "/api/v1/student/leave-requests", f.schoolA, f.childA2.UserID, "STUDENT"},
			{"b/student B1 leave list", "/api/v1/student/leave-requests", f.schoolB, f.childB1.UserID, "STUDENT"},
			{"a/student A2 me", "/api/v1/student/me", f.schoolA, f.childA2.UserID, "STUDENT"},
			{"a/parent A2 children", "/api/v1/parent/children", f.schoolA, f.guardianA2.UserID, "PARENT"},
			{"b/parent B1 children", "/api/v1/parent/children", f.schoolB, f.guardianB1.UserID, "PARENT"},
			{"a/parent A2 PTM list", "/api/v1/parent/ptm-appointments", f.schoolA, f.guardianA2.UserID, "PARENT"},
			{"b/parent B1 PTM list", "/api/v1/parent/ptm-appointments", f.schoolB, f.guardianB1.UserID, "PARENT"},
			{"b/parent B1 with A token tenant swap", "/api/v1/parent/children", f.schoolA, f.guardianB1.UserID, "PARENT"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				st, raw := sec30MemberCall(t, app, http.MethodGet, tc.path, tc.tenantID, tc.userID, tc.role, "")
				if st != http.StatusOK && st != http.StatusForbidden && st != http.StatusNotFound {
					t.Errorf("status %d (%s)", st, raw)
				}
				for _, secret := range []string{"Dara", "ADM-A1", f.childA1.ID, ownReason, ownAgenda, "Peanut allergy A1"} {
					if strings.Contains(string(raw), secret) {
						t.Errorf("leaked %q: %s", secret, raw)
					}
				}
			})
		}
	})
}
