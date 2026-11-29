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
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/handler"
	"github.com/ratanachh/skool-management/internal/assessment/infrastructure"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestMain(m *testing.M) { testutil.Main(m) }

type fakeMemberDirectory struct {
	mu       sync.RWMutex
	auth     map[string]memberclient.AuthorizedStudents
	students map[string]memberclient.Student
}

func (d *fakeMemberDirectory) key(schoolID, id string) string { return schoolID + "::" + id }

func (d *fakeMemberDirectory) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		schoolID := memberclienttest.TenantID(r)
		w.Header().Set("Content-Type", "application/json")
		d.mu.RLock()
		defer d.mu.RUnlock()
		switch {
		case r.URL.Path == "/students/authorized":
			uid := r.URL.Query().Get("user_id")
			a, ok := d.auth[d.key(schoolID, uid)]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(fiber.Map{"success": false, "error": "not found"})
				return
			}
			_ = json.NewEncoder(w).Encode(fiber.Map{"success": true, "data": a})
		case strings.HasPrefix(r.URL.Path, "/students/"):
			sid := strings.TrimPrefix(r.URL.Path, "/students/")
			s, ok := d.students[d.key(schoolID, sid)]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(fiber.Map{"success": false, "error": "not found"})
				return
			}
			_ = json.NewEncoder(w).Encode(fiber.Map{"success": true, "data": s})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	t.Cleanup(srv.Close)
	return srv
}

// emptyTeacherScope answers every teacher-scope lookup with a staff ID and no grants.
type emptyTeacherScope struct{}

func (emptyTeacherScope) TeacherScope(ctx context.Context, schoolID string, userID string) (*academicclient.TeacherScope, error) {
	return &academicclient.TeacherScope{StaffID: "stf-" + userID}, nil
}

func (emptyTeacherScope) PeriodSlots(ctx context.Context, schoolID string, periodID string, classID string, sectionID string, date string) (*academicclient.PeriodSlots, error) {
	return &academicclient.PeriodSlots{}, nil
}

func newAssessmentSecurityApp(t *testing.T, pool *pgxpool.Pool, dir *fakeMemberDirectory) (*fiber.App, *infrastructure.PostgresAssessmentRepository, *service.AssessmentService, *service.AttendanceService) {
	t.Helper()
	repo, err := infrastructure.NewPostgresAssessmentRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAssessmentRepository: %v", err)
	}
	attRepo, err := infrastructure.NewPostgresAttendanceRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAttendanceRepository: %v", err)
	}
	outboxStore := outbox.NewStore()
	srv := dir.server(t)
	mc := memberclienttest.NewClient(srv.URL)

	// Teachers here hold no grants (teacher scope has its own suite); their requests are decided by
	// tenant scoping and the empty scope, never by an unavailable resolver.
	noGrants := service.NewTeacherScopeResolver(emptyTeacherScope{}, mc)
	assessSvc := service.NewAssessmentService(repo, attRepo, repo, outboxStore).UseTeacherScope(noGrants)
	attSvc := service.NewAttendanceService(attRepo, attRepo, outboxStore).UseTeacherScope(noGrants)
	portalSvc := service.NewPortalService(assessSvc, attSvc, nil)

	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		if v := c.Get("X-Test-Tenant"); v != "" {
			c.Locals(middleware.LocalTenantID, v)
		}
		if v := c.Get("X-Test-User"); v != "" {
			c.Locals(middleware.LocalUserID, v)
		}
		if v := c.Get("X-Test-Role"); v != "" {
			c.Locals(middleware.LocalUserRole, v)
		}
		return c.Next()
	})
	api := app.Group("/api/v1")
	handler.NewAssessmentHTTPHandler(assessSvc).RegisterRoutes(api)
	handler.NewAttendanceHTTPHandler(attSvc).RegisterRoutes(api)
	handler.NewPortalHTTPHandler(assessSvc, portalSvc, mc).RegisterRoutes(api)
	return app, repo, assessSvc, attSvc
}

func assessmentCall(t *testing.T, app *fiber.App, method, path, tenantID, userID, role, body string) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if tenantID != "" {
		req.Header.Set("X-Test-Tenant", tenantID)
	}
	if userID != "" {
		req.Header.Set("X-Test-User", userID)
	}
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

// TestAssessmentSecurity_PortalIsolation_WithTestcontainers verifies C-01 (tenant isolation),
// C-02 (cross-family matrix across all portal assessment routes), C-03 (unlink revocation),
// and C-05 (unpublished exams and other-class exams hidden / 404).
func TestAssessmentSecurity_PortalIsolation_WithTestcontainers(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	const (
		schoolA = "school-a-sec30"
		schoolB = "school-b-sec30"
		class10 = "cls-10"
		class11 = "cls-11"
		secA    = "sec-10a"
		stdA1   = "std-a1"
		stdA2   = "std-a2"
		stdB1   = "std-b1"
	)
	dir := &fakeMemberDirectory{
		auth: map[string]memberclient.AuthorizedStudents{
			schoolA + "::usr-par-a1": {Role: "PARENT", StudentIDs: []string{stdA1}},
			schoolA + "::usr-par-a2": {Role: "PARENT", StudentIDs: []string{stdA2}},
			schoolB + "::usr-par-b1": {Role: "PARENT", StudentIDs: []string{stdB1}},
			schoolA + "::usr-std-a1": {Role: "STUDENT", StudentIDs: []string{stdA1}},
			schoolA + "::usr-std-a2": {Role: "STUDENT", StudentIDs: []string{stdA2}},
			schoolB + "::usr-std-b1": {Role: "STUDENT", StudentIDs: []string{stdB1}},
		},
		students: map[string]memberclient.Student{
			schoolA + "::" + stdA1: {ID: stdA1, SchoolID: schoolA, ClassID: class10, SectionID: secA},
			schoolA + "::" + stdA2: {ID: stdA2, SchoolID: schoolA, ClassID: class11, SectionID: secA},
			schoolB + "::" + stdB1: {ID: stdB1, SchoolID: schoolB, ClassID: class10, SectionID: secA},
		},
	}

	app, repo, assessSvc, attSvc := newAssessmentSecurityApp(t, pool, dir)
	now := time.Now().UTC()

	// Seed attendance, homework + submissions, and published/unpublished/other-class exams in A and B.
	if _, err := attSvc.RecordBatchAttendance(ctx, adminCaller(schoolA), service.RecordBatchAttendanceDTO{
		ClassID: class10, SectionID: secA, Date: "2026-10-01",
		Records: []service.BatchStudentStatusDTO{{StudentID: stdA1, Status: domain.StatusPresent, Remarks: "SecretNoteA1"}},
	}); err != nil {
		t.Fatalf("RecordBatchAttendance(A1): %v", err)
	}

	asgnA1 := &domain.Assignment{
		ID: "asgn-a1", SchoolID: schoolA, ClassID: class10, SectionID: secA, SubjectID: "sub-math",
		TeacherID: "stf-1", Title: "A1 Algebra Homework", DueDate: now.Add(48 * time.Hour), MaxMarks: 20,
		Status: domain.AssignmentStatusPublished, CreatedAt: now, UpdatedAt: now,
	}
	asgnA2 := &domain.Assignment{
		ID: "asgn-a2", SchoolID: schoolA, ClassID: class11, SectionID: secA, SubjectID: "sub-math",
		TeacherID: "stf-1", Title: "A2 Secret Homework", DueDate: now.Add(48 * time.Hour), MaxMarks: 20,
		Status: domain.AssignmentStatusPublished, CreatedAt: now, UpdatedAt: now,
	}
	for _, a := range []*domain.Assignment{asgnA1, asgnA2} {
		if err := repo.CreateAssignment(ctx, a); err != nil {
			t.Fatalf("CreateAssignment(%s): %v", a.ID, err)
		}
	}
	if err := repo.SubmitAssignment(ctx, &domain.AssignmentSubmission{
		ID: "subm-a1", SchoolID: schoolA, AssignmentID: asgnA1.ID, StudentID: stdA1,
		SubmittedAt: now, Status: domain.SubmissionStatusSubmitted, SubmissionText: "A1SubmissionSecret",
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SubmitAssignment(A1): %v", err)
	}

	seedExam := func(schoolID, examID, classID string, status domain.ExamStatus, studentID string, marks float64) {
		ex := &domain.Exam{
			ID: examID, SchoolID: schoolID, AcademicYearID: "ay-2026", Name: "Exam-" + examID,
			ExamType: domain.ExamTypeMidTerm, StartDate: "2026-10-01", EndDate: "2026-10-05",
			Status: status, CreatedAt: now, UpdatedAt: now,
		}
		if err := repo.CreateExam(ctx, ex); err != nil {
			t.Fatalf("CreateExam(%s): %v", examID, err)
		}
		sched := &domain.ExamSchedule{
			ID: "sched-" + examID, SchoolID: schoolID, ExamID: examID, ClassID: classID, SubjectID: "sub-math",
			ExamDate: "2026-10-02", StartTime: "09:00", EndTime: "11:00", MaxMarks: 100, PassMarks: 40,
			WeightagePercentage: 100, CreatedAt: now, UpdatedAt: now,
		}
		if err := repo.CreateExamSchedule(ctx, sched); err != nil {
			t.Fatalf("CreateExamSchedule(%s): %v", examID, err)
		}
		if studentID != "" {
			if _, err := assessSvc.RecordBatchMarksheet(ctx, adminCaller(schoolID), examID, service.BatchMarksheetEntryDTO{
				ExamScheduleID: sched.ID,
				Entries:        []service.StudentMarkEntryDTO{{StudentID: studentID, MarksObtained: marks, Remarks: "SecretMark-" + examID}},
			}); err != nil {
				t.Fatalf("RecordBatchMarksheet(%s): %v", examID, err)
			}
		}
	}

	seedExam(schoolA, "ex-a-pub-c10", class10, domain.ExamStatusPublished, stdA1, 88)
	seedExam(schoolA, "ex-a-draft-c10", class10, domain.ExamStatusScheduled, stdA1, 77)
	seedExam(schoolA, "ex-a-pub-c11", class11, domain.ExamStatusPublished, stdA2, 91)
	seedExam(schoolB, "ex-b-pub-c10", class10, domain.ExamStatusPublished, stdB1, 95)

	t.Run("C-01 cross-tenant isolation on portal and staff routes", func(t *testing.T) {
		// School B parent / student / teacher cannot read School A's exam or assignment.
		if st, raw := assessmentCall(t, app, http.MethodGet, "/api/v1/student/exams", schoolB, "usr-std-b1", "STUDENT", ""); st != http.StatusOK || strings.Contains(string(raw), "ex-a-pub-c10") {
			t.Errorf("student B /student/exams leaked A: %d %s", st, raw)
		}
		if st, raw := assessmentCall(t, app, http.MethodGet, "/api/v1/student/exams/ex-a-pub-c10/results", schoolB, "usr-std-b1", "STUDENT", ""); st != http.StatusNotFound {
			t.Errorf("student B cross-tenant exam results = %d, want 404 (%s)", st, raw)
		}
		if st, raw := assessmentCall(t, app, http.MethodGet, "/api/v1/student/report-cards/ex-a-pub-c10", schoolB, "usr-std-b1", "STUDENT", ""); st != http.StatusNotFound {
			t.Errorf("student B cross-tenant report card = %d, want 404 (%s)", st, raw)
		}
		if st, _ := assessmentCall(t, app, http.MethodGet, "/api/v1/exams/ex-a-pub-c10", schoolB, "usr-teacher-b", "TEACHER", ""); st != http.StatusNotFound {
			t.Errorf("teacher B cross-tenant GET /exams/:id = %d, want 404", st)
		}
		if st, _ := assessmentCall(t, app, http.MethodGet, "/api/v1/assignments/"+asgnA1.ID, schoolB, "usr-teacher-b", "TEACHER", ""); st != http.StatusNotFound {
			t.Errorf("teacher B cross-tenant GET /assignments/:id = %d, want 404", st)
		}
	})

	t.Run("C-02 cross-family matrix across all portal assessment routes", func(t *testing.T) {
		matrix := []struct {
			name     string
			method   string
			path     string
			tenantID string
			userID   string
			role     string
			body     string
		}{
			// (a) Another family in same school (parent A2 -> child A1)
			{name: "a/attendance", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/attendance", tenantID: schoolA, userID: "usr-par-a2", role: "PARENT"},
			{name: "a/homework", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/homework", tenantID: schoolA, userID: "usr-par-a2", role: "PARENT"},
			{name: "a/exams", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/exams", tenantID: schoolA, userID: "usr-par-a2", role: "PARENT"},
			{name: "a/results", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/exams/ex-a-pub-c10/results", tenantID: schoolA, userID: "usr-par-a2", role: "PARENT"},
			{name: "a/report-card", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/report-cards/ex-a-pub-c10", tenantID: schoolA, userID: "usr-par-a2", role: "PARENT"},
			// (b) Child in another school (parent B1 -> child A1)
			{name: "b/attendance", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/attendance", tenantID: schoolB, userID: "usr-par-b1", role: "PARENT"},
			{name: "b/homework", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/homework", tenantID: schoolB, userID: "usr-par-b1", role: "PARENT"},
			{name: "b/exams", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/exams", tenantID: schoolB, userID: "usr-par-b1", role: "PARENT"},
			{name: "b/results", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/exams/ex-a-pub-c10/results", tenantID: schoolB, userID: "usr-par-b1", role: "PARENT"},
			{name: "b/report-card", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/report-cards/ex-a-pub-c10", tenantID: schoolB, userID: "usr-par-b1", role: "PARENT"},
			// (c) Guessed exam / assignment ID of another child
			{name: "c/student-submission-other-asgn", method: http.MethodGet, path: "/api/v1/student/homework/" + asgnA2.ID + "/submission", tenantID: schoolA, userID: "usr-std-a1", role: "STUDENT"},
			{name: "c/student-submission-a1-by-a2", method: http.MethodGet, path: "/api/v1/student/homework/" + asgnA1.ID + "/submission", tenantID: schoolA, userID: "usr-std-a2", role: "STUDENT"},
			{name: "c/student-results-other-exam", method: http.MethodGet, path: "/api/v1/student/exams/ex-a-pub-c11/results", tenantID: schoolA, userID: "usr-std-a1", role: "STUDENT"},
			{name: "c/student-report-other-exam", method: http.MethodGet, path: "/api/v1/student/report-cards/ex-a-pub-c11", tenantID: schoolA, userID: "usr-std-a1", role: "STUDENT"},
			{name: "c/parent-results-other-exam", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/exams/ex-a-pub-c11/results", tenantID: schoolA, userID: "usr-par-a1", role: "PARENT"},
			{name: "c/parent-report-other-exam", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/report-cards/ex-a-pub-c11", tenantID: schoolA, userID: "usr-par-a1", role: "PARENT"},
			// (d) Parent/student with no record
			{name: "d/parent-attendance", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/attendance", tenantID: schoolA, userID: "usr-orphan", role: "PARENT"},
			{name: "d/parent-homework", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/homework", tenantID: schoolA, userID: "usr-orphan", role: "PARENT"},
			{name: "d/parent-exams", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/exams", tenantID: schoolA, userID: "usr-orphan", role: "PARENT"},
			{name: "d/parent-results", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/exams/ex-a-pub-c10/results", tenantID: schoolA, userID: "usr-orphan", role: "PARENT"},
			{name: "d/parent-report-card", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/report-cards/ex-a-pub-c10", tenantID: schoolA, userID: "usr-orphan", role: "PARENT"},
			{name: "d/student-attendance", method: http.MethodGet, path: "/api/v1/student/attendance", tenantID: schoolA, userID: "usr-orphan", role: "STUDENT"},
			{name: "d/student-homework", method: http.MethodGet, path: "/api/v1/student/homework", tenantID: schoolA, userID: "usr-orphan", role: "STUDENT"},
			{name: "d/student-submission-get", method: http.MethodGet, path: "/api/v1/student/homework/" + asgnA1.ID + "/submission", tenantID: schoolA, userID: "usr-orphan", role: "STUDENT"},
			{name: "d/student-submission-post", method: http.MethodPost, path: "/api/v1/student/homework/" + asgnA1.ID + "/submissions", tenantID: schoolA, userID: "usr-orphan", role: "STUDENT", body: `{"submission_text":"hi"}`},
			{name: "d/student-exams", method: http.MethodGet, path: "/api/v1/student/exams", tenantID: schoolA, userID: "usr-orphan", role: "STUDENT"},
			{name: "d/student-results", method: http.MethodGet, path: "/api/v1/student/exams/ex-a-pub-c10/results", tenantID: schoolA, userID: "usr-orphan", role: "STUDENT"},
			{name: "d/student-report-card", method: http.MethodGet, path: "/api/v1/student/report-cards/ex-a-pub-c10", tenantID: schoolA, userID: "usr-orphan", role: "STUDENT"},
			// FU-13: SUPER_ADMIN with no student/guardian record cannot read child data
			{name: "fu13/superadmin-parent-exams", method: http.MethodGet, path: "/api/v1/parent/children/" + stdA1 + "/exams", tenantID: schoolA, userID: "usr-sa", role: "SUPER_ADMIN"},
			{name: "fu13/superadmin-student-exams", method: http.MethodGet, path: "/api/v1/student/exams", tenantID: schoolA, userID: "usr-sa", role: "SUPER_ADMIN"},
		}
		for _, tc := range matrix {
			t.Run(tc.name, func(t *testing.T) {
				st, raw := assessmentCall(t, app, tc.method, tc.path, tc.tenantID, tc.userID, tc.role, tc.body)
				if st != http.StatusForbidden && st != http.StatusNotFound {
					t.Errorf("%s: status = %d, want 403/404 (body=%s)", tc.name, st, raw)
				}
				for _, secret := range []string{"SecretNoteA1", "A1 Algebra Homework", "A1SubmissionSecret", "SecretMark-ex-a-pub-c10", "SecretMark-ex-a-pub-c11"} {
					if strings.Contains(string(raw), secret) {
						t.Errorf("%s leaked %q: %s", tc.name, secret, raw)
					}
				}
			})
		}
	})

	t.Run("C-05 unpublished exam and other-class exam return 404 and are unlisted", func(t *testing.T) {
		for _, call := range []struct {
			path, userID, role string
		}{
			{"/api/v1/student/exams", "usr-std-a1", "STUDENT"},
			{"/api/v1/parent/children/" + stdA1 + "/exams", "usr-par-a1", "PARENT"},
		} {
			st, raw := assessmentCall(t, app, http.MethodGet, call.path, schoolA, call.userID, call.role, "")
			if st != http.StatusOK {
				t.Fatalf("%s status = %d (%s)", call.path, st, raw)
			}
			if !strings.Contains(string(raw), "ex-a-pub-c10") {
				t.Errorf("%s missing published class10 exam: %s", call.path, raw)
			}
			if strings.Contains(string(raw), "ex-a-draft-c10") || strings.Contains(string(raw), "ex-a-pub-c11") || strings.Contains(string(raw), "ex-b-pub-c10") {
				t.Errorf("%s leaked unpublished/other-class/other-tenant exam: %s", call.path, raw)
			}
		}

		for _, hiddenExam := range []string{"ex-a-draft-c10", "ex-a-pub-c11", "ex-b-pub-c10"} {
			for _, p := range []string{
				"/api/v1/student/exams/" + hiddenExam + "/results",
				"/api/v1/student/report-cards/" + hiddenExam,
			} {
				st, raw := assessmentCall(t, app, http.MethodGet, p, schoolA, "usr-std-a1", "STUDENT", "")
				if st != http.StatusNotFound {
					t.Errorf("student %s status = %d, want 404 (%s)", p, st, raw)
				}
			}
			for _, p := range []string{
				"/api/v1/parent/children/" + stdA1 + "/exams/" + hiddenExam + "/results",
				"/api/v1/parent/children/" + stdA1 + "/report-cards/" + hiddenExam,
			} {
				st, raw := assessmentCall(t, app, http.MethodGet, p, schoolA, "usr-par-a1", "PARENT", "")
				if st != http.StatusNotFound {
					t.Errorf("parent %s status = %d, want 404 (%s)", p, st, raw)
				}
			}
		}
	})

	t.Run("C-03 unlinking guardian in directory revokes assessment portal access immediately", func(t *testing.T) {
		if st, _ := assessmentCall(t, app, http.MethodGet, "/api/v1/parent/children/"+stdA1+"/exams", schoolA, "usr-par-a1", "PARENT", ""); st != http.StatusOK {
			t.Fatalf("pre-unlink status = %d, want 200", st)
		}
		dir.mu.Lock()
		delete(dir.auth, schoolA+"::usr-par-a1")
		dir.mu.Unlock()
		if st, raw := assessmentCall(t, app, http.MethodGet, "/api/v1/parent/children/"+stdA1+"/exams", schoolA, "usr-par-a1", "PARENT", ""); st != http.StatusForbidden {
			t.Fatalf("post-unlink status = %d, want 403 (%s)", st, raw)
		}
	})
}
