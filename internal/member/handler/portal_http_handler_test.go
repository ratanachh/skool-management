package handler_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/handler"
	"github.com/ratanachh/skool-management/internal/member/service"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// Two schools: in school A, parent A1 is linked to child A1 and parent A2 to child A2; in school B,
// parent B1 is linked to child B1. Staff A teaches in school A only.
const (
	portalSchoolA  = "school-a"
	portalSchoolB  = "school-b"
	portalParentA1 = "usr-parent-a1"
	portalParentA2 = "usr-parent-a2"
	portalParentB1 = "usr-parent-b1"
	portalOrphan   = "usr-orphan-parent"
	portalChildA1  = "stu-a1"
	portalChildA2  = "stu-a2"
	portalChildB1  = "stu-b1"
	portalStaffA   = "staff-a"
	portalLeaveA1  = "leave-a1"
	portalPTMA1    = "ptm-a1"
)

// portalFakeRepo implements the repository calls the portal write handlers reach; any other
// method panics through the nil embedded interface.
type portalFakeRepo struct {
	domain.MemberRepository

	mu       sync.Mutex
	leaves   map[string]*domain.StudentLeaveRequest
	ptms     map[string]*domain.PTMAppointment
	writes   int
	children map[string]map[string][]*domain.Student // school -> guardian ID -> children
}

func newPortalFakeRepo() *portalFakeRepo {
	return &portalFakeRepo{
		leaves: map[string]*domain.StudentLeaveRequest{
			portalSchoolA + "/" + portalLeaveA1: {ID: portalLeaveA1, SchoolID: portalSchoolA, StudentID: portalChildA1, Status: domain.LeaveRequestStatusPending},
		},
		ptms: map[string]*domain.PTMAppointment{
			portalSchoolA + "/" + portalPTMA1: {ID: portalPTMA1, SchoolID: portalSchoolA, StudentID: portalChildA1, StaffID: portalStaffA, Status: domain.PTMStatusRequested},
		},
		children: map[string]map[string][]*domain.Student{
			portalSchoolA: {
				"g-" + portalParentA1: {{ID: portalChildA1, SchoolID: portalSchoolA}},
				"g-" + portalParentA2: {{ID: portalChildA2, SchoolID: portalSchoolA}},
			},
			portalSchoolB: {
				"g-" + portalParentB1: {{ID: portalChildB1, SchoolID: portalSchoolB}},
			},
		},
	}
}

func (r *portalFakeRepo) GetGuardianByUserID(_ context.Context, schoolID string, userID string) (*domain.Guardian, error) {
	if _, ok := r.children[schoolID]["g-"+userID]; !ok {
		return nil, domain.ErrGuardianNotFound
	}
	return &domain.Guardian{ID: "g-" + userID, SchoolID: schoolID, UserID: userID}, nil
}

func (r *portalFakeRepo) ListGuardianStudents(_ context.Context, schoolID string, guardianID string) ([]*domain.Student, error) {
	return r.children[schoolID][guardianID], nil
}

func (r *portalFakeRepo) GetStaff(_ context.Context, schoolID string, id string) (*domain.StaffMember, error) {
	if schoolID != portalSchoolA || id != portalStaffA {
		return nil, domain.ErrStaffNotFound
	}
	return &domain.StaffMember{ID: id, SchoolID: schoolID}, nil
}

func (r *portalFakeRepo) CreateStudentLeaveRequest(_ context.Context, leave *domain.StudentLeaveRequest) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writes++
	r.leaves[leave.SchoolID+"/"+leave.ID] = leave
	return nil
}

func (r *portalFakeRepo) GetStudentLeaveRequest(_ context.Context, schoolID string, id string) (*domain.StudentLeaveRequest, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	leave, ok := r.leaves[schoolID+"/"+id]
	if !ok {
		return nil, domain.ErrLeaveRequestNotFound
	}
	return leave, nil
}

func (r *portalFakeRepo) UpdateStudentLeaveRequestStatus(_ context.Context, schoolID string, id string, status domain.LeaveRequestStatus, _ string, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	leave, ok := r.leaves[schoolID+"/"+id]
	if !ok {
		return domain.ErrLeaveRequestNotFound
	}
	r.writes++
	leave.Status = status
	return nil
}

func (r *portalFakeRepo) CreatePTMAppointment(_ context.Context, appointment *domain.PTMAppointment) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writes++
	r.ptms[appointment.SchoolID+"/"+appointment.ID] = appointment
	return nil
}

func (r *portalFakeRepo) GetPTMAppointment(_ context.Context, schoolID string, id string) (*domain.PTMAppointment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	appointment, ok := r.ptms[schoolID+"/"+id]
	if !ok {
		return nil, domain.ErrPTMAppointmentNotFound
	}
	return appointment, nil
}

func (r *portalFakeRepo) UpdatePTMAppointmentStatus(_ context.Context, schoolID string, id string, status domain.PTMStatus, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	appointment, ok := r.ptms[schoolID+"/"+id]
	if !ok {
		return domain.ErrPTMAppointmentNotFound
	}
	r.writes++
	appointment.Status = status
	return nil
}

func (r *portalFakeRepo) writeCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.writes
}

type portalFakeTx struct{ repo *portalFakeRepo }

func (f portalFakeTx) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error) error {
	return fn(ctx, f.repo, nil)
}

type portalFakeOutbox struct{}

func (portalFakeOutbox) Append(_ context.Context, _ pgx.Tx, _ eventbus.Event) error { return nil }

func newPortalApp(repo *portalFakeRepo) *fiber.App {
	svc := service.NewMemberService(repo, portalFakeTx{repo: repo}, portalFakeOutbox{})
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals(middleware.LocalTenantID, c.Get("X-Test-Tenant"))
		c.Locals(middleware.LocalUserID, c.Get("X-Test-User"))
		c.Locals(middleware.LocalUserRole, c.Get("X-Test-Role"))
		return c.Next()
	})
	handler.NewPortalHTTPHandler(svc).RegisterRoutes(app.Group("/api/v1"))
	return app
}

func TestPortalHTTPHandler_WriteFailureStatus(t *testing.T) {
	const (
		leaveBody      = `{"start_date":"2026-12-01T00:00:00Z","end_date":"2026-12-02T00:00:00Z","reason":"family trip"}`
		leaveNoReason  = `{"start_date":"2026-12-01T00:00:00Z","end_date":"2026-12-02T00:00:00Z"}`
		ptmBody        = `{"staff_id":"` + portalStaffA + `","requested_at":"2026-12-03T09:00:00Z","agenda":"progress"}`
		ptmNoTime      = `{"staff_id":"` + portalStaffA + `"}`
		ptmOtherStaff  = `{"staff_id":"staff-b","requested_at":"2026-12-03T09:00:00Z"}`
		malformed      = `{"start_date":`
		leaveReview    = `{"status":"APPROVED"}`
		badLeaveReview = `{"status":"MAYBE"}`
		ptmResponse    = `{"status":"CONFIRMED"}`
		badPTMResponse = `{"status":"MAYBE"}`
	)
	leavePath := func(studentID string) string { return "/api/v1/parent/children/" + studentID + "/leave-requests" }
	ptmPath := func(studentID string) string { return "/api/v1/parent/children/" + studentID + "/ptm-appointments" }

	tests := []struct {
		name       string
		method     string
		path       string
		school     string
		user       string
		role       string
		body       string
		wantStatus int
		wantWrite  bool
	}{
		// POST /parent/children/:studentId/leave-requests
		{name: "leave/own child", method: http.MethodPost, path: leavePath(portalChildA1), school: portalSchoolA, user: portalParentA1, role: "PARENT", body: leaveBody, wantStatus: http.StatusCreated, wantWrite: true},
		{name: "leave/other family's child", method: http.MethodPost, path: leavePath(portalChildA1), school: portalSchoolA, user: portalParentA2, role: "PARENT", body: leaveBody, wantStatus: http.StatusForbidden},
		{name: "leave/child in another school", method: http.MethodPost, path: leavePath(portalChildA1), school: portalSchoolB, user: portalParentB1, role: "PARENT", body: leaveBody, wantStatus: http.StatusForbidden},
		{name: "leave/no guardian record", method: http.MethodPost, path: leavePath(portalChildA1), school: portalSchoolA, user: portalOrphan, role: "PARENT", body: leaveBody, wantStatus: http.StatusForbidden},
		{name: "leave/other family's child with invalid body", method: http.MethodPost, path: leavePath(portalChildA1), school: portalSchoolA, user: portalParentA2, role: "PARENT", body: leaveNoReason, wantStatus: http.StatusForbidden},
		{name: "leave/own child invalid body", method: http.MethodPost, path: leavePath(portalChildA1), school: portalSchoolA, user: portalParentA1, role: "PARENT", body: leaveNoReason, wantStatus: http.StatusBadRequest},
		{name: "leave/malformed json", method: http.MethodPost, path: leavePath(portalChildA1), school: portalSchoolA, user: portalParentA1, role: "PARENT", body: malformed, wantStatus: http.StatusBadRequest},

		// POST /parent/children/:studentId/ptm-appointments
		{name: "ptm/own child", method: http.MethodPost, path: ptmPath(portalChildA1), school: portalSchoolA, user: portalParentA1, role: "PARENT", body: ptmBody, wantStatus: http.StatusCreated, wantWrite: true},
		{name: "ptm/other family's child", method: http.MethodPost, path: ptmPath(portalChildA1), school: portalSchoolA, user: portalParentA2, role: "PARENT", body: ptmBody, wantStatus: http.StatusForbidden},
		{name: "ptm/child in another school", method: http.MethodPost, path: ptmPath(portalChildA1), school: portalSchoolB, user: portalParentB1, role: "PARENT", body: ptmBody, wantStatus: http.StatusForbidden},
		{name: "ptm/no guardian record", method: http.MethodPost, path: ptmPath(portalChildA1), school: portalSchoolA, user: portalOrphan, role: "PARENT", body: ptmBody, wantStatus: http.StatusForbidden},
		{name: "ptm/staff in another school", method: http.MethodPost, path: ptmPath(portalChildA1), school: portalSchoolA, user: portalParentA1, role: "PARENT", body: ptmOtherStaff, wantStatus: http.StatusNotFound},
		{name: "ptm/own child invalid body", method: http.MethodPost, path: ptmPath(portalChildA1), school: portalSchoolA, user: portalParentA1, role: "PARENT", body: ptmNoTime, wantStatus: http.StatusBadRequest},
		{name: "ptm/malformed json", method: http.MethodPost, path: ptmPath(portalChildA1), school: portalSchoolA, user: portalParentA1, role: "PARENT", body: malformed, wantStatus: http.StatusBadRequest},

		// PATCH /leave-requests/:id/status (staff review)
		{name: "leave review/own school", method: http.MethodPatch, path: "/api/v1/leave-requests/" + portalLeaveA1 + "/status", school: portalSchoolA, user: "usr-teacher-a", role: "TEACHER", body: leaveReview, wantStatus: http.StatusOK, wantWrite: true},
		{name: "leave review/other school's request", method: http.MethodPatch, path: "/api/v1/leave-requests/" + portalLeaveA1 + "/status", school: portalSchoolB, user: "usr-teacher-b", role: "TEACHER", body: leaveReview, wantStatus: http.StatusNotFound},
		{name: "leave review/invalid status", method: http.MethodPatch, path: "/api/v1/leave-requests/" + portalLeaveA1 + "/status", school: portalSchoolA, user: "usr-teacher-a", role: "TEACHER", body: badLeaveReview, wantStatus: http.StatusBadRequest},

		// PATCH /ptm-appointments/:id/status (staff response)
		{name: "ptm response/own school", method: http.MethodPatch, path: "/api/v1/ptm-appointments/" + portalPTMA1 + "/status", school: portalSchoolA, user: "usr-teacher-a", role: "TEACHER", body: ptmResponse, wantStatus: http.StatusOK, wantWrite: true},
		{name: "ptm response/other school's appointment", method: http.MethodPatch, path: "/api/v1/ptm-appointments/" + portalPTMA1 + "/status", school: portalSchoolB, user: "usr-teacher-b", role: "TEACHER", body: ptmResponse, wantStatus: http.StatusNotFound},
		{name: "ptm response/invalid status", method: http.MethodPatch, path: "/api/v1/ptm-appointments/" + portalPTMA1 + "/status", school: portalSchoolA, user: "usr-teacher-a", role: "TEACHER", body: badPTMResponse, wantStatus: http.StatusBadRequest},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := newPortalFakeRepo()
			app := newPortalApp(repo)

			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Test-Tenant", tc.school)
			req.Header.Set("X-Test-User", tc.user)
			req.Header.Set("X-Test-Role", tc.role)
			resp, err := app.Test(req, -1)
			if err != nil {
				t.Fatalf("app.Test: %v", err)
			}
			defer resp.Body.Close()
			raw, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}

			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", resp.StatusCode, tc.wantStatus, raw)
			}

			var envelope map[string]json.RawMessage
			if err := json.Unmarshal(raw, &envelope); err != nil {
				t.Fatalf("response is not JSON: %v (%s)", err, raw)
			}
			data, hasData := envelope["data"]
			hasData = hasData && string(data) != "null"
			if tc.wantWrite != hasData {
				t.Errorf("data present = %v, want %v (body=%s)", hasData, tc.wantWrite, raw)
			}
			if gotWrite := repo.writeCount() > 0; gotWrite != tc.wantWrite {
				t.Errorf("repository written = %v, want %v", gotWrite, tc.wantWrite)
			}
			if !tc.wantWrite && strings.Contains(string(raw), portalChildA1) {
				t.Errorf("error body names the student: %s", raw)
			}
		})
	}
}

// TestPortalHTTPHandler_NoMutationAndStudentRouteIsolation is the second-vendor QA check for
// INC1-30. It proves:
//   - the six POSTs skipped under SEC-INC1-30-01 (400 instead of 403/404) write no rows, so the
//     known finding is a status-code defect only, not a data mutation;
//   - list routes that carry no :studentId (/student/leave-requests, /parent/ptm-appointments,
//     /parent/children) show another family's or another school's data to nobody, with a positive
//     control so the "not contains" checks cannot pass on an empty fixture.
func TestPortalHTTPHandler_NoMutationAndStudentRouteIsolation(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	app, repo, svc := newMemberSecurityApp(t, pool)
	f := seedMemberFixture(t, ctx, repo, svc)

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

	if st, raw := memberCall(t, app, http.MethodPost, "/api/v1/parent/children/"+f.childA1.ID+"/leave-requests", f.schoolA, f.guardianA1.UserID, "PARENT", leaveBody(ownReason)); st != http.StatusCreated {
		t.Fatalf("seed own leave: %d (%s)", st, raw)
	}
	if st, raw := memberCall(t, app, http.MethodPost, "/api/v1/parent/children/"+f.childA1.ID+"/ptm-appointments", f.schoolA, f.guardianA1.UserID, "PARENT", ptmBody(f.staffA.ID, ownAgenda)); st != http.StatusCreated {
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
				st, raw := memberCall(t, app, http.MethodPost, "/api/v1/parent/children/"+f.childA1.ID+req.suffix, c.tenantID, c.userID, "PARENT", req.body)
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
		if st, raw := memberCall(t, app, http.MethodGet, "/api/v1/student/leave-requests", f.schoolA, f.childA1.UserID, "STUDENT", ""); st != http.StatusOK || !strings.Contains(string(raw), ownReason) {
			t.Fatalf("control: student A1 own leave list = %d %s", st, raw)
		}
		if st, raw := memberCall(t, app, http.MethodGet, "/api/v1/parent/ptm-appointments", f.schoolA, f.guardianA1.UserID, "PARENT", ""); st != http.StatusOK || !strings.Contains(string(raw), ownAgenda) {
			t.Fatalf("control: parent A1 own PTM list = %d %s", st, raw)
		}
		if st, raw := memberCall(t, app, http.MethodGet, "/api/v1/parent/children", f.schoolA, f.guardianA1.UserID, "PARENT", ""); st != http.StatusOK || !strings.Contains(string(raw), "Dara") {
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
				st, raw := memberCall(t, app, http.MethodGet, tc.path, tc.tenantID, tc.userID, tc.role, "")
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
