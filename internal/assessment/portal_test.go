package assessment_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/handler"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"

	"github.com/gofiber/fiber/v2"
)

// -------------------------------------------------------------
// Mock Repository Extensions: Student Portal Submission Lookups
// -------------------------------------------------------------

func (m *mockAssessmentRepository) ListSubmissionsByStudent(ctx context.Context, schoolID string, studentID string) ([]*domain.AssignmentSubmission, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.AssignmentSubmission
	for _, s := range m.submissions {
		if (schoolID == "" || s.SchoolID == schoolID) && s.StudentID == studentID {
			copyS := *s
			list = append(list, &copyS)
		}
	}
	return list, nil
}

func (m *mockAssessmentRepository) GetSubmissionByStudent(ctx context.Context, schoolID string, assignmentID string, studentID string) (*domain.AssignmentSubmission, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, s := range m.submissions {
		if (schoolID == "" || s.SchoolID == schoolID) && s.AssignmentID == assignmentID && s.StudentID == studentID {
			copyS := *s
			return &copyS, nil
		}
	}
	return nil, domain.ErrSubmissionNotFound
}

// -------------------------------------------------------------
// Fake member-service Internal Ownership Endpoint
// -------------------------------------------------------------

// newFakeMemberService spins up an httptest server standing in for member-service's
// "/api/v1/internal/students/authorized" endpoint, so portal handler tests can exercise
// real ownership-verification HTTP round trips without depending on member-service itself.
func newFakeMemberService(t *testing.T, byUser map[string]memberclient.AuthorizedStudents) *httptest.Server {
	t.Helper()
	srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		userID := r.URL.Query().Get("user_id")
		authorized, ok := byUser[userID]
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(fiber.Map{"success": false, "error": "not found"})
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(fiber.Map{"success": true, "data": authorized})
	})
	t.Cleanup(srv.Close)
	return srv
}

func setupTestPortalApp(t *testing.T, assessRepo domain.AssessmentRepository, attendanceRepo domain.AttendanceRepository, byUser map[string]memberclient.AuthorizedStudents) *fiber.App {
	t.Helper()
	return setupTestPortalAppWithMember(t, assessRepo, attendanceRepo, newFakeMemberService(t, byUser).URL)
}

func setupTestPortalAppWithMember(t *testing.T, assessRepo domain.AssessmentRepository, attendanceRepo domain.AttendanceRepository, memberURL string) *fiber.App {
	t.Helper()
	return setupTestPortalAppWithLookup(t, assessRepo, attendanceRepo, memberURL, nil)
}

// setupTestPortalAppWithLookup is setupTestPortalAppWithMember with subject names resolved by subjects.
func setupTestPortalAppWithLookup(t *testing.T, assessRepo domain.AssessmentRepository, attendanceRepo domain.AttendanceRepository, memberURL string, subjects service.SubjectLookup) *fiber.App {
	t.Helper()
	app := fiber.New()

	app.Use(func(c *fiber.Ctx) error {
		tenantID := c.Get("X-Tenant-ID")
		if tenantID == "" {
			tenantID = testAssessmentSchoolID
		}
		c.Locals("tenant_id", tenantID)
		userID := c.Get("X-User-ID")
		c.Locals("user_id", userID)
		role := c.Get("X-User-Role")
		c.Locals("user_role", role)
		return c.Next()
	})

	attendanceSvc := newAttendanceServiceForTest(attendanceRepo)
	assessmentSvc := newAssessmentServiceForTest(assessRepo, attendanceRepo)
	portalSvc := service.NewPortalService(assessmentSvc, attendanceSvc, subjects)

	memberClient := memberclienttest.NewClient(memberURL)

	h := handler.NewPortalHTTPHandler(assessmentSvc, portalSvc, memberClient)
	api := app.Group("/api/v1")
	h.RegisterRoutes(api)
	return app
}

const testAssessmentSchoolID = "tenant-greenwood-uuid-001"

// -------------------------------------------------------------
// Attendance & Homework Ownership Tests
// -------------------------------------------------------------

func TestPortalHTTPHandler_StudentAttendance_OwnershipEnforced(t *testing.T) {
	attendanceRepo := newMockAttendanceRepository()
	assessRepo := newMockAssessmentRepository()

	_ = attendanceRepo.UpsertBatchAttendance(context.Background(), []*domain.AttendanceRecord{
		{
			ID: "att-1", SchoolID: testAssessmentSchoolID, StudentID: "std-1",
			ClassID: "cls-g10", SectionID: "sec-10a", Date: time.Now().Format("2006-01-02"),
			AttendanceMode: domain.ModeDaily, Status: domain.StatusPresent,
		},
	})

	byUser := map[string]memberclient.AuthorizedStudents{
		"kc-user-student-1": {Role: "STUDENT", StudentIDs: []string{"std-1"}},
	}
	app := setupTestPortalApp(t, assessRepo, attendanceRepo, byUser)

	t.Run("happy - student views own attendance", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/student/attendance", nil)
		req.Header.Set("X-User-ID", "kc-user-student-1")
		req.Header.Set("X-User-Role", "STUDENT")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusOK {
			t.Fatalf("expected 200 OK, got %d (err: %v)", resp.StatusCode, err)
		}
	})

	t.Run("unhappy - unrecognized caller is denied", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/student/attendance", nil)
		req.Header.Set("X-User-ID", "kc-user-unknown")
		req.Header.Set("X-User-Role", "STUDENT")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for unresolved caller, got %d (err: %v)", resp.StatusCode, err)
		}
	})
}

func TestPortalHTTPHandler_ParentChildAttendance_RejectsUnlinkedChild(t *testing.T) {
	attendanceRepo := newMockAttendanceRepository()
	assessRepo := newMockAssessmentRepository()

	byUser := map[string]memberclient.AuthorizedStudents{
		"kc-user-parent-1": {Role: "PARENT", StudentIDs: []string{"std-linked"}},
	}
	app := setupTestPortalApp(t, assessRepo, attendanceRepo, byUser)

	t.Run("happy - guardian views a linked child's attendance", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/parent/children/std-linked/attendance", nil)
		req.Header.Set("X-User-ID", "kc-user-parent-1")
		req.Header.Set("X-User-Role", "PARENT")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusOK {
			t.Fatalf("expected 200 OK for linked child, got %d (err: %v)", resp.StatusCode, err)
		}
	})

	t.Run("unhappy - guardian is forbidden from viewing an unlinked student", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/parent/children/std-not-mine/attendance", nil)
		req.Header.Set("X-User-ID", "kc-user-parent-1")
		req.Header.Set("X-User-Role", "PARENT")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for an unlinked student, got %d (err: %v)", resp.StatusCode, err)
		}
	})
}

func TestPortalHTTPHandler_SubmitMyHomework_IgnoresSpoofedStudentID(t *testing.T) {
	attendanceRepo := newMockAttendanceRepository()
	assessRepo := newMockAssessmentRepository()

	asgn := &domain.Assignment{
		ID: "asgn-1", SchoolID: testAssessmentSchoolID, ClassID: "cls-g10", SubjectID: "sub-math",
		TeacherID: "stf-1", Title: "Algebra Worksheet", DueDate: time.Now().Add(48 * time.Hour),
		MaxMarks: 100, Status: domain.AssignmentStatusPublished,
	}
	if err := assessRepo.CreateAssignment(context.Background(), asgn); err != nil {
		t.Fatalf("failed to seed assignment: %v", err)
	}

	members := newFakeMembers()
	members.students[testAssessmentSchoolID+"/std-1"] = memberclient.Student{ID: "std-1", SchoolID: testAssessmentSchoolID, ClassID: "cls-g10"}
	members.link(testAssessmentSchoolID, "kc-user-student-1", "STUDENT", "std-1")
	srv := memberclienttest.NewServer(t, members.serve)
	app := setupTestPortalAppWithMember(t, assessRepo, attendanceRepo, srv.URL)

	// The caller (std-1) tries to submit homework claiming to be a DIFFERENT student in the payload;
	// the handler must ignore the client-supplied student_id and force it to the resolved identity.
	payload := []byte(`{"student_id":"std-someone-else","submission_text":"My answer"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/student/homework/asgn-1/submissions", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-ID", "kc-user-student-1")
	req.Header.Set("X-User-Role", "STUDENT")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != fiber.StatusCreated {
		t.Fatalf("expected 201 Created, got %d (err: %v)", resp.StatusCode, err)
	}

	sub, err := assessRepo.GetSubmissionByStudent(context.Background(), testAssessmentSchoolID, "asgn-1", "std-1")
	if err != nil {
		t.Fatalf("expected submission recorded under the resolved caller identity (std-1): %v", err)
	}
	if sub.StudentID != "std-1" {
		t.Errorf("expected submission student_id to be forced to 'std-1', got %q (spoofing not prevented)", sub.StudentID)
	}
}

func TestPortalHTTPHandler_MemberServiceDownIsServiceUnavailable(t *testing.T) {
	var calls atomic.Int32
	memberSrv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	app := setupTestPortalAppWithMember(t, newMockAssessmentRepository(), newMockAttendanceRepository(), memberSrv.URL)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/parent/children/std-1/attendance", nil)
	req.Header.Set("X-User-ID", "kc-parent-1")
	req.Header.Set("X-User-Role", "PARENT")
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != fiber.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503 when member-service keeps failing", resp.StatusCode)
	}
	if calls.Load() != 3 {
		t.Errorf("member-service called %d times, want 3 (one try and two retries)", calls.Load())
	}
}
