package assessment_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
)

// INC2-02 unit tests: GRADED-only marks (FU-W7-8), the grade precondition expected_submitted_at
// (I2-C11 change 4) and the staff resubmission read-back (FU-W7-4 part 1).

const unitSchool = "tenant-submission-unit"

var gradeOnlyKeys = []string{"marks_obtained", "feedback", "graded_at", "graded_by"}

// gradedLeftovers builds a submission that still carries marks, feedback and a grade date, as a
// row could before FU-W7-1, in the given status.
func gradedLeftovers(status domain.SubmissionStatus) *domain.AssignmentSubmission {
	marks := 17.0
	gradedAt := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	return &domain.AssignmentSubmission{
		ID: "sub-1", SchoolID: unitSchool, AssignmentID: "asg-1", StudentID: "std-1",
		SubmittedAt: time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC), SubmissionText: "my work",
		Status: status, MarksObtained: &marks, MaxMarks: 20, Feedback: "Good", GradedBy: "stf-1", GradedAt: &gradedAt,
	}
}

func jsonKeys(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSubmissionViewsShowMarksOnlyWhenGraded(t *testing.T) {
	t.Parallel()
	tests := []struct {
		status    domain.SubmissionStatus
		wantMarks bool
	}{
		{domain.SubmissionStatusSubmitted, false},
		{domain.SubmissionStatusLate, false},
		{domain.SubmissionStatusGraded, true},
	}
	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			t.Parallel()
			sub := gradedLeftovers(tt.status)
			views := map[string]map[string]any{
				"staff view":            jsonKeys(t, sub.GradeView()),
				"portal submission":     jsonKeys(t, domain.NewPortalSubmission(sub)),
				"portal homework entry": jsonKeys(t, domain.NewPortalHomeworkItem(&domain.Assignment{ID: "asg-1"}, sub).Submission),
			}
			for name, keys := range views {
				for _, key := range gradeOnlyKeys {
					if key == "graded_by" && name != "staff view" {
						continue // the portal views never carry the grader
					}
					_, has := keys[key]
					if has != tt.wantMarks {
						t.Errorf("%s %s: key %q present = %v, want %v (%v)", name, tt.status, key, has, tt.wantMarks, keys)
					}
				}
				if keys["status"] != string(tt.status) {
					t.Errorf("%s: status = %v, want %s", name, keys["status"], tt.status)
				}
			}
			if sub.MarksObtained == nil || sub.Feedback == "" {
				t.Error("GradeView must not change the submission it copies")
			}
		})
	}
	if (*domain.AssignmentSubmission)(nil).GradeView() != nil {
		t.Error("GradeView of nil = non-nil")
	}
}

// gradeErrRepo fails the guarded grade write, to show a repository error reaches the caller.
type gradeErrRepo struct{ *mockAssessmentRepository }

var errGradeWrite = errors.New("connection reset")

func (r gradeErrRepo) GradeSubmissionIfUnchanged(context.Context, string, string, float64, string, string, time.Time) error {
	return errGradeWrite
}

func TestGradeSubmissionPrecondition(t *testing.T) {
	t.Parallel()
	submittedAt := time.Date(2026, 12, 2, 10, 0, 0, 123456000, time.UTC)
	other := submittedAt.Add(time.Minute)
	ptr := func(t time.Time) *time.Time { return &t }

	tests := []struct {
		name       string
		status     domain.SubmissionStatus
		id         string
		marks      float64
		expected   *time.Time
		failRepo   bool
		wantErr    error
		wantGraded bool
	}{
		{name: "no precondition grades", status: domain.SubmissionStatusSubmitted, id: "sub-1", marks: 15, wantGraded: true},
		{name: "matching expected_submitted_at grades", status: domain.SubmissionStatusSubmitted, id: "sub-1", marks: 15, expected: ptr(submittedAt), wantGraded: true},
		{name: "same instant in another zone grades", status: domain.SubmissionStatusLate, id: "sub-1", marks: 15, expected: ptr(submittedAt.In(time.FixedZone("ICT", 7*3600))), wantGraded: true},
		{name: "resubmitted meanwhile is 409", status: domain.SubmissionStatusSubmitted, id: "sub-1", marks: 15, expected: ptr(other), wantErr: domain.ErrSubmissionChanged},
		{name: "re-grading a GRADED submission is allowed", status: domain.SubmissionStatusGraded, id: "sub-1", marks: 19, expected: ptr(submittedAt), wantGraded: true},
		{name: "unknown submission", status: domain.SubmissionStatusSubmitted, id: "sub-404", marks: 15, expected: ptr(submittedAt), wantErr: domain.ErrSubmissionNotFound},
		{name: "negative marks", status: domain.SubmissionStatusSubmitted, id: "sub-1", marks: -1, expected: ptr(submittedAt), wantErr: domain.ErrInvalidMarks},
		{name: "marks equal to max_marks grade", status: domain.SubmissionStatusSubmitted, id: "sub-1", marks: 20, wantGraded: true},
		{name: "marks above max_marks", status: domain.SubmissionStatusSubmitted, id: "sub-1", marks: 20.5, wantErr: domain.ErrMarksAboveMax},
		{name: "marks above max_marks with precondition", status: domain.SubmissionStatusGraded, id: "sub-1", marks: 21, expected: ptr(submittedAt), wantErr: domain.ErrMarksAboveMax},
		{name: "unknown submission with marks above max is not found", status: domain.SubmissionStatusSubmitted, id: "sub-404", marks: 500, wantErr: domain.ErrSubmissionNotFound},
		{name: "repository error", status: domain.SubmissionStatusSubmitted, id: "sub-1", marks: 15, expected: ptr(submittedAt), failRepo: true, wantErr: errGradeWrite},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			mock := newMockAssessmentRepository()
			sub := gradedLeftovers(tt.status)
			sub.SubmittedAt = submittedAt
			if tt.status != domain.SubmissionStatusGraded {
				sub.MarksObtained, sub.Feedback, sub.GradedAt, sub.GradedBy = nil, "", nil, ""
			}
			mock.submissions[sub.ID] = sub
			var repo domain.AssessmentRepository = mock
			if tt.failRepo {
				repo = gradeErrRepo{mock}
			}
			svc := newAssessmentServiceForTest(repo, newMockAttendanceRepository())

			got, err := svc.GradeSubmission(context.Background(), adminCaller(unitSchool), tt.id, service.GradeSubmissionDTO{
				MarksObtained: tt.marks, Feedback: "ok", GradedBy: "stf-1", ExpectedSubmittedAt: tt.expected,
			})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("GradeSubmission() error = %v, want %v", err, tt.wantErr)
			}
			stored := mock.submissions["sub-1"]
			if tt.wantGraded {
				if got == nil || got.Status != domain.SubmissionStatusGraded || got.MarksObtained == nil || *got.MarksObtained != tt.marks {
					t.Fatalf("GradeSubmission() = %+v, want GRADED with %v marks", got, tt.marks)
				}
				return
			}
			if stored.Status != tt.status {
				t.Errorf("status after a refused grade = %s, want %s (nothing written)", stored.Status, tt.status)
			}
			if tt.status != domain.SubmissionStatusGraded && stored.MarksObtained != nil {
				t.Errorf("marks written on a refused grade: %v", *stored.MarksObtained)
			}
		})
	}
}

func TestStaffResubmissionReturnsStoredSubmission(t *testing.T) {
	t.Parallel()
	repo := newMockAssessmentRepository()
	repo.assignments["asg-1"] = &domain.Assignment{
		ID: "asg-1", SchoolID: unitSchool, ClassID: "cls-1", SubjectID: "sub-math", TeacherID: "stf-1",
		Title: "Fractions", DueDate: time.Now().Add(48 * time.Hour), MaxMarks: 20, Status: domain.AssignmentStatusPublished,
	}
	svc := newAssessmentServiceForTest(repo, newMockAttendanceRepository())
	ctx := context.Background()

	first, err := svc.SubmitAssignment(ctx, adminCaller(unitSchool), "asg-1", service.SubmitAssignmentDTO{StudentID: "std-1", SubmissionText: "v1"})
	if err != nil {
		t.Fatalf("first SubmitAssignment() = %v", err)
	}
	second, err := svc.SubmitAssignment(ctx, adminCaller(unitSchool), "asg-1", service.SubmitAssignmentDTO{StudentID: "std-1", SubmissionText: "v2"})
	if err != nil {
		t.Fatalf("resubmission SubmitAssignment() = %v, want the stored submission", err)
	}
	if second.ID != first.ID || second.SubmissionText != "v2" {
		t.Errorf("resubmission = {id %s, text %q}, want {id %s, text v2}", second.ID, second.SubmissionText, first.ID)
	}
}

// TestGradeHandler covers the grade route's 409 and the staff list's GRADED-only keys.
func TestGradeHandler(t *testing.T) {
	t.Parallel()
	submittedAt := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	repo := newMockAssessmentRepository()
	submitted := gradedLeftovers(domain.SubmissionStatusSubmitted)
	submitted.SubmittedAt = submittedAt
	late := gradedLeftovers(domain.SubmissionStatusLate)
	late.ID, late.StudentID = "sub-2", "std-2"
	repo.submissions[submitted.ID] = submitted
	repo.submissions[late.ID] = late
	app := setupTestAssessmentApp(newMockAttendanceRepository(), repo)

	call := func(method string, path string, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Tenant-ID", unitSchool)
		resp, err := app.Test(req, 3000)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return resp.StatusCode, out
	}

	// Stale grade data on SUBMITTED and LATE rows never reaches the staff list.
	status, out := call(http.MethodGet, "/api/v1/assignments/asg-1/submissions", "")
	if status != http.StatusOK {
		t.Fatalf("list submissions = %d", status)
	}
	items, _ := out["data"].([]any)
	if len(items) != 2 {
		t.Fatalf("list submissions returned %d items, want 2", len(items))
	}
	for _, it := range items {
		item := it.(map[string]any)
		for _, key := range gradeOnlyKeys {
			if _, has := item[key]; has {
				t.Errorf("%v submission carries %q", item["status"], key)
			}
		}
	}

	status, out = call(http.MethodPut, "/api/v1/assignments/submissions/sub-1/grade",
		`{"marks_obtained": 17, "expected_submitted_at": "2026-12-02T10:05:00Z"}`)
	if status != http.StatusConflict || out["error"] != "this submission changed while you were grading" {
		t.Fatalf("grade with a stale expected_submitted_at = %d %v, want 409", status, out)
	}
	if repo.submissions["sub-1"].Status != domain.SubmissionStatusSubmitted {
		t.Fatal("a 409 grade wrote the submission")
	}

	for _, marks := range []string{"17", "19"} { // grade, then re-grade the GRADED submission
		status, out = call(http.MethodPut, "/api/v1/assignments/submissions/sub-1/grade",
			`{"marks_obtained": `+marks+`, "feedback": "Good", "expected_submitted_at": "2026-12-02T10:00:00Z"}`)
		data, _ := out["data"].(map[string]any)
		if status != http.StatusOK || data["status"] != "GRADED" || data["marks_obtained"] == nil {
			t.Fatalf("grade %s marks = %d %v, want 200 GRADED", marks, status, out)
		}
	}
}
