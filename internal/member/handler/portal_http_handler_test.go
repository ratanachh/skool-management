package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/handler"
	"github.com/ratanachh/skool-management/internal/member/service"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/academicclient"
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
	txErr    error                                   // when set, RunInTx fails with it before running anything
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

// portalClass is the class of every fixture child; usr-teacher-a teaches it (newPortalApp).
const portalClass = "cls-portal"

func (r *portalFakeRepo) GetStaffByUserID(_ context.Context, schoolID string, userID string) (*domain.StaffMember, error) {
	if schoolID != portalSchoolA || userID != "usr-teacher-a" {
		return nil, domain.ErrStaffNotFound
	}
	return &domain.StaffMember{ID: portalStaffA, SchoolID: schoolID, UserID: userID}, nil
}

func (r *portalFakeRepo) GetStudent(_ context.Context, schoolID string, id string) (*domain.Student, error) {
	for _, byGuardian := range r.children[schoolID] {
		for _, child := range byGuardian {
			if child.ID == id {
				return &domain.Student{ID: child.ID, SchoolID: schoolID, ClassID: portalClass}, nil
			}
		}
	}
	return nil, domain.ErrStudentNotFound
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
	if f.repo.txErr != nil {
		return f.repo.txErr
	}
	return fn(ctx, f.repo, nil)
}

type portalFakeOutbox struct{}

func (portalFakeOutbox) Append(_ context.Context, _ pgx.Tx, _ eventbus.Event) error { return nil }

func newPortalApp(repo *portalFakeRepo) *fiber.App {
	scope := &fakeTeacherScope{scopes: map[string]*academicclient.TeacherScope{
		"usr-teacher-a": {StaffID: portalStaffA, ClassWide: []academicclient.ClassSubject{{ClassID: portalClass, SubjectID: "sub-math"}}},
	}}
	svc := service.NewMemberService(repo, portalFakeTx{repo: repo}, portalFakeOutbox{}, service.WithTeacherScope(scope))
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
		conflict   bool // the database aborts the write as a concurrent conflict (deadlock)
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

		// A write the database aborts as a concurrent conflict answers 409, so the client retries.
		{name: "leave/concurrent conflict", method: http.MethodPost, path: leavePath(portalChildA1), school: portalSchoolA, user: portalParentA1, role: "PARENT", body: leaveBody, conflict: true, wantStatus: http.StatusConflict},
		{name: "ptm/concurrent conflict", method: http.MethodPost, path: ptmPath(portalChildA1), school: portalSchoolA, user: portalParentA1, role: "PARENT", body: ptmBody, conflict: true, wantStatus: http.StatusConflict},
		{name: "leave review/concurrent conflict", method: http.MethodPatch, path: "/api/v1/leave-requests/" + portalLeaveA1 + "/status", school: portalSchoolA, user: "usr-teacher-a", role: "TEACHER", body: leaveReview, conflict: true, wantStatus: http.StatusConflict},
		{name: "ptm response/concurrent conflict", method: http.MethodPatch, path: "/api/v1/ptm-appointments/" + portalPTMA1 + "/status", school: portalSchoolA, user: "usr-teacher-a", role: "TEACHER", body: ptmResponse, conflict: true, wantStatus: http.StatusConflict},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := newPortalFakeRepo()
			if tc.conflict {
				repo.txErr = fmt.Errorf("%w: %w", domain.ErrConcurrentRequest, errors.New("deadlock detected (SQLSTATE 40P01)"))
			}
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

// TestPortalHTTPHandler_NoMutationAndStudentRouteIsolation proves:
//   - rejected portal POSTs write no rows;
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

	t.Run("rejected parent leave and PTM POSTs write no rows", func(t *testing.T) {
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

// portalStudentKeys is the C-04 allow-list (api-contract 2.6), sorted.
var portalStudentKeys = []string{
	"admission_number", "class_name", "date_of_birth", "first_name", "gender", "id",
	"last_name", "photo_url", "roll_number", "section_name", "status",
}

// excludedPortalKeys must never appear in a portal profile response (C-04, api-contract 2.6).
var excludedPortalKeys = []string{
	"kyc_documents", "medical_notes", "address", "previous_school", "transfer_certificate_no",
	"withdrawal_reason", "user_id", "guardian_name", "guardian_email", "guardian_phone",
	"guardian_relation", "guardians", "school_id", "created_at", "updated_at", "withdrawn_at",
	"enrollment_date", "academic_year_id", "blood_group", "nationality", "native_language",
	"class_id", "section_id",
}

// sensitiveValues are stored on the seeded student; none may reach a portal response body.
var sensitiveValues = []string{
	"https://files.example/kyc/passport.pdf", "Severe peanut allergy", "12 Secret Street",
	"Old Hill School", "TC-9981", "family relocation", "kc-user-sensitive-student",
	"guardian.private@example.com", "+855-12-000-111", "Hidden Guardian", "Co-Guardian",
}

const (
	otherSchoolID        = "tenant-riverside-uuid-002"
	sensitiveStudentID   = "std-sensitive-1"
	sensitiveStudentUser = "kc-user-sensitive-student"
	sensitiveParentUser  = "kc-user-sensitive-parent"
)

// seedSensitiveStudent stores a student with every excluded field filled and links it to a guardian.
func seedSensitiveStudent(t *testing.T, repo *mockMemberRepository) *domain.Student {
	t.Helper()
	ctx := context.Background()
	dob := time.Date(2014, time.March, 9, 0, 0, 0, 0, time.UTC)
	withdrawn := time.Date(2026, time.January, 2, 0, 0, 0, 0, time.UTC)
	enrolled := time.Date(2024, time.August, 1, 0, 0, 0, 0, time.UTC)
	student := &domain.Student{
		ID:                    sensitiveStudentID,
		SchoolID:              testSchoolID,
		UserID:                sensitiveStudentUser,
		AdmissionNumber:       "ADM-0042",
		AcademicYearID:        "ay-2026",
		EnrollmentDate:        &enrolled,
		FirstName:             "Dara",
		LastName:              "Sok",
		Gender:                "MALE",
		DateOfBirth:           &dob,
		BloodGroup:            "O+",
		Nationality:           "Cambodian",
		NativeLanguage:        "Khmer",
		PhotoURL:              "https://files.example/photos/dara.jpg",
		ClassID:               "cls-g5",
		ClassName:             "Grade 5",
		SectionID:             "sec-5a",
		SectionName:           "A",
		RollNumber:            12,
		Address:               "12 Secret Street",
		MedicalNotes:          "Severe peanut allergy",
		PreviousSchool:        "Old Hill School",
		KYCDocuments:          []domain.KYCDocument{{ID: "kyc-1", Type: "PASSPORT", FileName: "passport.pdf", FileURL: "https://files.example/kyc/passport.pdf"}},
		GuardianName:          "Hidden Guardian",
		GuardianEmail:         "guardian.private@example.com",
		GuardianPhone:         "+855-12-000-111",
		GuardianRelation:      "MOTHER",
		Guardians:             []*domain.Guardian{{ID: "grd-co", SchoolID: testSchoolID, FirstName: "Co-Guardian", LastName: "Sok", Email: "guardian.private@example.com"}},
		TransferCertificateNo: "TC-9981",
		WithdrawalReason:      "family relocation",
		WithdrawnAt:           &withdrawn,
		Status:                domain.StudentStatusEnrolled,
		CreatedAt:             time.Now(),
		UpdatedAt:             time.Now(),
	}
	if err := repo.CreateStudent(ctx, student); err != nil {
		t.Fatalf("seed student: %v", err)
	}
	guardian := &domain.Guardian{ID: "grd-sensitive", SchoolID: testSchoolID, UserID: sensitiveParentUser, FirstName: "Sophea", LastName: "Sok"}
	if err := repo.CreateGuardian(ctx, guardian); err != nil {
		t.Fatalf("seed guardian: %v", err)
	}
	if err := repo.LinkStudentGuardian(ctx, &domain.StudentGuardian{ID: "link-sensitive", SchoolID: testSchoolID, StudentID: student.ID, GuardianID: guardian.ID, IsPrimary: true}); err != nil {
		t.Fatalf("link guardian: %v", err)
	}
	return student
}

// setupPortalProfileApp mounts the portal and admin member routes behind the test identity middleware.
func setupPortalProfileApp(repo domain.MemberRepository) *fiber.App {
	app := fiber.New()
	app.Use(testIdentity)
	svc := newMemberServiceForTest(repo)
	api := app.Group("/api/v1")
	handler.NewPortalHTTPHandler(svc).RegisterRoutes(api)
	handler.NewMemberHTTPHandler(svc).RegisterRoutes(api)
	return app
}

type portalCall struct {
	path     string
	tenantID string
	userID   string
	role     string
}

func doPortalCall(t *testing.T, app *fiber.App, call portalCall) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest("GET", call.path, nil)
	if call.tenantID != "" {
		req.Header.Set("X-Tenant-ID", call.tenantID)
	}
	req.Header.Set("X-User-ID", call.userID)
	req.Header.Set("X-User-Role", call.role)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("GET %s: %v", call.path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, body
}

// envelopeData returns the raw "data" member of the response envelope.
func envelopeData(t *testing.T, body []byte) json.RawMessage {
	t.Helper()
	var env struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode envelope: %v (body %s)", err, body)
	}
	if !env.Success {
		t.Fatalf("expected success envelope, got %s", body)
	}
	return env.Data
}

func sortedKeys(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("decode object: %v (raw %s)", err, raw)
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func assertNoSensitiveData(t *testing.T, body []byte) {
	t.Helper()
	s := string(body)
	for _, k := range excludedPortalKeys {
		if strings.Contains(s, `"`+k+`"`) {
			t.Errorf("response contains excluded key %q: %s", k, s)
		}
	}
	for _, v := range sensitiveValues {
		if strings.Contains(s, v) {
			t.Errorf("response leaks sensitive value %q: %s", v, s)
		}
	}
}

// -------------------------------------------------------------
// Portal profile routes: exact key set and no leaks (C-04)
// -------------------------------------------------------------

func TestPortalProfileRoutes_AllowList(t *testing.T) {
	repo := newMockMemberRepository()
	seedSensitiveStudent(t, repo)
	app := setupPortalProfileApp(repo)

	tests := []struct {
		name   string
		call   portalCall
		isList bool
	}{
		{name: "GET /parent/children", call: portalCall{path: "/api/v1/parent/children", userID: sensitiveParentUser, role: "PARENT"}, isList: true},
		{name: "GET /parent/children/:studentId", call: portalCall{path: "/api/v1/parent/children/" + sensitiveStudentID, userID: sensitiveParentUser, role: "PARENT"}},
		{name: "GET /student/me", call: portalCall{path: "/api/v1/student/me", userID: sensitiveStudentUser, role: "STUDENT"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := doPortalCall(t, app, tt.call)
			if status != fiber.StatusOK {
				t.Fatalf("status = %d, want 200 (body %s)", status, body)
			}
			data := envelopeData(t, body)
			items := []json.RawMessage{data}
			if tt.isList {
				items = nil
				if err := json.Unmarshal(data, &items); err != nil {
					t.Fatalf("decode list: %v (data %s)", err, data)
				}
				if len(items) != 1 {
					t.Fatalf("got %d children, want 1", len(items))
				}
			}
			for _, item := range items {
				if keys := sortedKeys(t, item); !reflect.DeepEqual(keys, portalStudentKeys) {
					t.Errorf("JSON keys = %v, want exactly %v", keys, portalStudentKeys)
				}
				var got domain.PortalStudent
				if err := json.Unmarshal(item, &got); err != nil {
					t.Fatalf("decode item: %v", err)
				}
				if got.ID != sensitiveStudentID || got.DateOfBirth != "2014-03-09" || got.RollNumber != "12" || got.ClassName != "Grade 5" {
					t.Errorf("unexpected profile values: %+v", got)
				}
			}
			assertNoSensitiveData(t, body)
		})
	}
}

func TestPortalProfileRoutes_EmptyChildrenList(t *testing.T) {
	repo := newMockMemberRepository()
	if err := repo.CreateGuardian(context.Background(), &domain.Guardian{ID: "grd-lonely", SchoolID: testSchoolID, UserID: "kc-user-lonely-parent", FirstName: "No", LastName: "Kids"}); err != nil {
		t.Fatalf("seed guardian: %v", err)
	}
	app := setupPortalProfileApp(repo)

	status, body := doPortalCall(t, app, portalCall{path: "/api/v1/parent/children", userID: "kc-user-lonely-parent", role: "PARENT"})
	if status != fiber.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", status, body)
	}
	if data := strings.TrimSpace(string(envelopeData(t, body))); data != "[]" {
		t.Errorf("data = %s, want []", data)
	}
}

// -------------------------------------------------------------
// Access checks are unchanged (C-02): other family, other school, unlinked, wrong role
// -------------------------------------------------------------

func TestPortalProfileRoutes_AccessDenied(t *testing.T) {
	repo := newMockMemberRepository()
	seedSensitiveStudent(t, repo)
	seedPortalFixtures(t, repo) // another family in the same school: kc-user-parent-1 -> std-portal-1
	ctx := context.Background()
	// A parent and a student in another school, whose IDs match nothing in school A.
	if err := repo.CreateGuardian(ctx, &domain.Guardian{ID: "grd-other-school", SchoolID: otherSchoolID, UserID: "kc-user-parent-b", FirstName: "Other", LastName: "School"}); err != nil {
		t.Fatalf("seed guardian: %v", err)
	}
	// A guardian with no linked child.
	if err := repo.CreateGuardian(ctx, &domain.Guardian{ID: "grd-unlinked", SchoolID: testSchoolID, UserID: "kc-user-unlinked", FirstName: "Un", LastName: "Linked"}); err != nil {
		t.Fatalf("seed guardian: %v", err)
	}
	app := setupPortalProfileApp(repo)

	childPath := "/api/v1/parent/children/" + sensitiveStudentID
	tests := []struct {
		name string
		call portalCall
		want []int
	}{
		{name: "other family's child", call: portalCall{path: childPath, userID: "kc-user-parent-1", role: "PARENT"}, want: []int{fiber.StatusForbidden, fiber.StatusNotFound}},
		{name: "unlinked guardian", call: portalCall{path: childPath, userID: "kc-user-unlinked", role: "PARENT"}, want: []int{fiber.StatusForbidden, fiber.StatusNotFound}},
		{name: "cross-tenant parent asks for school A child", call: portalCall{path: childPath, tenantID: otherSchoolID, userID: "kc-user-parent-b", role: "PARENT"}, want: []int{fiber.StatusForbidden, fiber.StatusNotFound}},
		{name: "school A parent token replayed under school B", call: portalCall{path: childPath, tenantID: otherSchoolID, userID: sensitiveParentUser, role: "PARENT"}, want: []int{fiber.StatusForbidden, fiber.StatusNotFound}},
		{name: "cross-tenant children list", call: portalCall{path: "/api/v1/parent/children", tenantID: otherSchoolID, userID: sensitiveParentUser, role: "PARENT"}, want: []int{fiber.StatusNotFound}},
		{name: "cross-tenant student profile", call: portalCall{path: "/api/v1/student/me", tenantID: otherSchoolID, userID: sensitiveStudentUser, role: "STUDENT"}, want: []int{fiber.StatusNotFound}},
		{name: "unknown student user", call: portalCall{path: "/api/v1/student/me", userID: "kc-user-nobody", role: "STUDENT"}, want: []int{fiber.StatusNotFound}},
		{name: "student role cannot use parent route", call: portalCall{path: childPath, userID: sensitiveStudentUser, role: "STUDENT"}, want: []int{fiber.StatusForbidden}},
		{name: "parent role cannot use student route", call: portalCall{path: "/api/v1/student/me", userID: sensitiveParentUser, role: "PARENT"}, want: []int{fiber.StatusForbidden}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := doPortalCall(t, app, tt.call)
			ok := false
			for _, w := range tt.want {
				ok = ok || status == w
			}
			if !ok {
				t.Fatalf("status = %d, want one of %v (body %s)", status, tt.want, body)
			}
			var env struct {
				Success bool            `json:"success"`
				Data    json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(body, &env); err != nil {
				t.Fatalf("decode envelope: %v (body %s)", err, body)
			}
			if env.Success || (len(env.Data) > 0 && string(env.Data) != "null") {
				t.Errorf("denied response carries data: %s", body)
			}
			if strings.Contains(string(body), "Dara") || strings.Contains(string(body), "ADM-0042") {
				t.Errorf("denied response leaks the student: %s", body)
			}
			assertNoSensitiveData(t, body)
		})
	}
}

// failingPortalRepo returns an internal (non-apperr) error from the portal lookups.
type failingPortalRepo struct {
	*mockMemberRepository
}

var errPortalDB = errors.New("pq: connection refused to 10.0.0.5:5432")

func (r *failingPortalRepo) GetGuardianByUserID(_ context.Context, _ string, _ string) (*domain.Guardian, error) {
	return nil, errPortalDB
}

func (r *failingPortalRepo) GetStudentByUserID(_ context.Context, _ string, _ string) (*domain.Student, error) {
	return nil, errPortalDB
}

func TestPortalProfileRoutes_RepositoryErrorIsGeneric(t *testing.T) {
	app := setupPortalProfileApp(&failingPortalRepo{mockMemberRepository: newMockMemberRepository()})

	calls := []portalCall{
		{path: "/api/v1/parent/children", userID: sensitiveParentUser, role: "PARENT"},
		{path: "/api/v1/parent/children/" + sensitiveStudentID, userID: sensitiveParentUser, role: "PARENT"},
		{path: "/api/v1/student/me", userID: sensitiveStudentUser, role: "STUDENT"},
	}
	for _, call := range calls {
		t.Run(call.path, func(t *testing.T) {
			status, body := doPortalCall(t, app, call)
			if status == fiber.StatusOK {
				t.Fatalf("status = 200 on repository failure (body %s)", body)
			}
			if strings.Contains(string(body), "connection refused") || strings.Contains(string(body), "10.0.0.5") {
				t.Errorf("internal error text sent to client: %s", body)
			}
		})
	}
}

// seedReviewQueue adds the teachers' staff rows (logins kc-teacher and kc-teacher-sec), a PTM
// appointment addressed to each, and PENDING leave requests of a student in kc-teacher's class,
// of one outside it, and of another school.
func seedReviewQueue(t *testing.T, repo *mockMemberRepository) {
	t.Helper()
	ctx := context.Background()
	seedClassStudents(t, repo)
	for _, s := range []*domain.StaffMember{
		{ID: "stf-teacher", SchoolID: testSchoolID, UserID: wholeClassTeacher, FirstName: "Whole", LastName: "Class", Email: "w@example.com", Role: domain.StaffRoleTeacher, Status: domain.StaffStatusActive},
		{ID: "stf-teacher-sec", SchoolID: testSchoolID, UserID: oneSectionTeacher, FirstName: "One", LastName: "Section", Email: "o@example.com", Role: domain.StaffRoleTeacher, Status: domain.StaffStatusActive},
	} {
		if err := repo.CreateStaff(ctx, s); err != nil {
			t.Fatalf("seed staff: %v", err)
		}
	}
	for _, a := range []*domain.PTMAppointment{
		{ID: "ptm-whole", SchoolID: testSchoolID, StudentID: "std-taught-a", StaffID: "stf-teacher", Status: domain.PTMStatusRequested},
		{ID: "ptm-sec", SchoolID: testSchoolID, StudentID: "std-sec-b", StaffID: "stf-teacher-sec", Status: domain.PTMStatusRequested},
	} {
		if err := repo.CreatePTMAppointment(ctx, a); err != nil {
			t.Fatalf("seed ptm: %v", err)
		}
	}
	for _, l := range []*domain.StudentLeaveRequest{
		{ID: "lr-taught", SchoolID: testSchoolID, StudentID: "std-taught-a", Reason: "fever", Status: domain.LeaveRequestStatusPending},
		{ID: "lr-other", SchoolID: testSchoolID, StudentID: "std-other", Reason: "family matter", Status: domain.LeaveRequestStatusPending},
		{ID: "lr-far", SchoolID: otherSchoolID, StudentID: "std-far", Reason: "far away", Status: domain.LeaveRequestStatusPending},
	} {
		if err := repo.CreateStudentLeaveRequest(ctx, l); err != nil {
			t.Fatalf("seed leave request: %v", err)
		}
	}
}

func TestRespondPTMAppointment_OnlyItsTeacherOrAnAdmin(t *testing.T) {
	repo := newMockMemberRepository()
	seedReviewQueue(t, repo)
	app := setupScopedMemberApp(repo, defaultTeacherScopes())
	call := func(id string, userID string, role string) (int, []byte) {
		return doMemberCall(t, app, memberRequest{method: "PATCH", path: "/api/v1/ptm-appointments/" + id + "/status", body: `{"status":"CONFIRMED","teacher_notes":"see you"}`, userID: userID, role: role})
	}

	tests := []struct {
		name       string
		id         string
		userID     string
		role       string
		wantStatus int
	}{
		{name: "another teacher of the school", id: "ptm-whole", userID: oneSectionTeacher, role: "TEACHER", wantStatus: 404},
		{name: "a teacher with no staff record", id: "ptm-whole", userID: noClassesTeacherID, role: "TEACHER", wantStatus: 404},
		{name: "the appointment's own teacher", id: "ptm-whole", userID: wholeClassTeacher, role: "TEACHER", wantStatus: 200},
		{name: "a school admin", id: "ptm-sec", role: "SCHOOL_ADMIN", wantStatus: 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before, _ := repo.GetPTMAppointment(context.Background(), testSchoolID, tt.id)
			wasStatus := before.Status
			status, body := call(tt.id, tt.userID, tt.role)
			if status != tt.wantStatus {
				t.Fatalf("status = %d (%s), want %d", status, body, tt.wantStatus)
			}
			after, _ := repo.GetPTMAppointment(context.Background(), testSchoolID, tt.id)
			if tt.wantStatus != 200 && (after.Status != wasStatus || after.TeacherNotes != "") {
				t.Errorf("a refused response changed the appointment: %+v", after)
			}
			if tt.wantStatus == 200 && after.Status != domain.PTMStatusConfirmed {
				t.Errorf("status = %s, want CONFIRMED", after.Status)
			}
		})
	}
}

func TestStudentLeaveRequests_TeacherReviewsOnlyTheirClasses(t *testing.T) {
	repo := newMockMemberRepository()
	seedReviewQueue(t, repo)
	app := setupScopedMemberApp(repo, defaultTeacherScopes())
	teacher := func(method string, path string, body string) memberRequest {
		return memberRequest{method: method, path: path, body: body, role: "TEACHER", userID: wholeClassTeacher}
	}

	listTests := []struct {
		name    string
		call    memberRequest
		wantIDs string
	}{
		{name: "a teacher's queue holds only their classes", call: teacher("GET", "/api/v1/leave-requests", ""), wantIDs: "lr-taught"},
		{name: "a teacher filtering on a student outside their classes gets nothing", call: teacher("GET", "/api/v1/leave-requests?student_id=std-other", ""), wantIDs: ""},
		{name: "a teacher with no classes gets nothing", call: memberRequest{method: "GET", path: "/api/v1/leave-requests", role: "TEACHER", userID: noClassesTeacherID}, wantIDs: ""},
		{name: "an admin's queue holds the whole school", call: memberRequest{method: "GET", path: "/api/v1/leave-requests"}, wantIDs: "lr-other,lr-taught"},
	}
	for _, tt := range listTests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := doMemberCall(t, app, tt.call)
			if status != 200 {
				t.Fatalf("status = %d (%s)", status, body)
			}
			if got := objectIDs(decodeObjects(t, body)); got != tt.wantIDs {
				t.Errorf("requests = %q, want %q", got, tt.wantIDs)
			}
		})
	}

	t.Run("a teacher cannot decide a request outside their classes", func(t *testing.T) {
		status, body := doMemberCall(t, app, teacher("PATCH", "/api/v1/leave-requests/lr-other/status", `{"status":"APPROVED"}`))
		if status != fiber.StatusNotFound || strings.Contains(string(body), "family matter") {
			t.Errorf("status = %d (%s), want 404 with no request data", status, body)
		}
		if l, _ := repo.GetStudentLeaveRequest(context.Background(), testSchoolID, "lr-other"); l.Status != domain.LeaveRequestStatusPending {
			t.Errorf("request status = %s, want PENDING", l.Status)
		}
	})

	t.Run("a teacher decides a request of their class once, as themself", func(t *testing.T) {
		status, body := doMemberCall(t, app, teacher("PATCH", "/api/v1/leave-requests/lr-taught/status", `{"status":"APPROVED"}`))
		if status != 200 {
			t.Fatalf("first decision = %d (%s), want 200", status, body)
		}
		if l, _ := repo.GetStudentLeaveRequest(context.Background(), testSchoolID, "lr-taught"); l.ReviewedByUserID != wholeClassTeacher {
			t.Errorf("reviewed_by = %q, want the caller", l.ReviewedByUserID)
		}
		for _, again := range []memberRequest{
			teacher("PATCH", "/api/v1/leave-requests/lr-taught/status", `{"status":"REJECTED","rejection_reason":"changed mind"}`),
			{method: "PATCH", path: "/api/v1/leave-requests/lr-taught/status", body: `{"status":"REJECTED"}`},
		} {
			if status, body := doMemberCall(t, app, again); status != fiber.StatusConflict {
				t.Errorf("second decision by %s = %d (%s), want 409", again.role, status, body)
			}
		}
		if l, _ := repo.GetStudentLeaveRequest(context.Background(), testSchoolID, "lr-taught"); l.Status != domain.LeaveRequestStatusApproved {
			t.Errorf("request status = %s, want it to stay APPROVED", l.Status)
		}
	})

	t.Run("an admin decides any request of the school but not another school's", func(t *testing.T) {
		if status, body := doMemberCall(t, app, memberRequest{method: "PATCH", path: "/api/v1/leave-requests/lr-other/status", body: `{"status":"REJECTED"}`}); status != 200 {
			t.Errorf("admin decision = %d (%s), want 200", status, body)
		}
		if status, body := doMemberCall(t, app, memberRequest{method: "PATCH", path: "/api/v1/leave-requests/lr-far/status", body: `{"status":"APPROVED"}`}); status != fiber.StatusNotFound {
			t.Errorf("another school's request = %d (%s), want 404", status, body)
		}
	})

	t.Run("a teacher's queue fails closed when class assignments cannot be read", func(t *testing.T) {
		down := setupScopedMemberApp(repo, &fakeTeacherScope{err: errors.New("academic-service unreachable")})
		for _, call := range []memberRequest{
			teacher("GET", "/api/v1/leave-requests", ""),
			teacher("PATCH", "/api/v1/leave-requests/lr-other/status", `{"status":"APPROVED"}`),
		} {
			if status, body := doMemberCall(t, down, call); status != fiber.StatusServiceUnavailable {
				t.Errorf("%s %s = %d (%s), want 503", call.method, call.path, status, body)
			}
		}
	})
}
