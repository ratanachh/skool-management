package assessment_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
)

// TestGradeSubmissionHTTPStatus covers the I2-C11 grade table on PUT
// /assignments/submissions/:id/grade: an unknown submission and another school's both answer 404
// with the same body (QA-51-01, INC2-02 AC8), and marks outside 0..max_marks answer 400 with the
// domain message (QA-51-04). Nothing is written on a refusal.
func TestGradeSubmissionHTTPStatus(t *testing.T) {
	t.Parallel()
	const ownSchool = "tenant-greenwood-uuid-001"
	const otherSchool = "tenant-riverside-uuid-002"

	tests := []struct {
		name       string
		id         string
		body       string
		wantStatus int
		wantBody   string
	}{
		{name: "in range grades", id: "sub-own", body: `{"marks_obtained":20,"feedback":"ok"}`, wantStatus: http.StatusOK},
		{name: "unknown submission is 404", id: "sub-missing", body: `{"marks_obtained":10}`, wantStatus: http.StatusNotFound, wantBody: domain.ErrSubmissionNotFound.Error()},
		{name: "another school's submission is 404", id: "sub-other", body: `{"marks_obtained":10}`, wantStatus: http.StatusNotFound, wantBody: domain.ErrSubmissionNotFound.Error()},
		{name: "another school's submission with precondition is 404", id: "sub-other", body: `{"marks_obtained":10,"expected_submitted_at":"2026-12-02T10:00:00Z"}`, wantStatus: http.StatusNotFound, wantBody: domain.ErrSubmissionNotFound.Error()},
		{name: "marks above max_marks is 400", id: "sub-own", body: `{"marks_obtained":21}`, wantStatus: http.StatusBadRequest, wantBody: domain.ErrMarksAboveMax.Error()},
		{name: "negative marks is 400", id: "sub-own", body: `{"marks_obtained":-1}`, wantStatus: http.StatusBadRequest, wantBody: domain.ErrInvalidMarks.Error()},
	}
	bodies := map[string]string{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMockAssessmentRepository()
			own := gradedLeftovers(domain.SubmissionStatusSubmitted)
			own.ID, own.SchoolID, own.MarksObtained, own.Feedback, own.GradedAt, own.GradedBy = "sub-own", ownSchool, nil, "", nil, ""
			other := gradedLeftovers(domain.SubmissionStatusSubmitted)
			other.ID, other.SchoolID, other.MarksObtained, other.Feedback, other.GradedAt, other.GradedBy = "sub-other", otherSchool, nil, "", nil, ""
			repo.submissions[own.ID] = own
			repo.submissions[other.ID] = other
			app := setupTestAssessmentApp(newMockAttendanceRepository(), repo)

			req := httptest.NewRequest(http.MethodPut, "/api/v1/assignments/submissions/"+tt.id+"/grade", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", resp.StatusCode, tt.wantStatus, raw)
			}
			if tt.wantBody != "" && !strings.Contains(string(raw), tt.wantBody) {
				t.Errorf("body = %s, want it to carry %q", raw, tt.wantBody)
			}
			if tt.wantStatus == http.StatusNotFound {
				bodies[tt.name] = string(raw)
			}
			if tt.wantStatus != http.StatusOK && (repo.submissions[own.ID].MarksObtained != nil || repo.submissions[other.ID].MarksObtained != nil) {
				t.Errorf("marks written on a refused grade")
			}
		})
	}
	// No existence oracle: every 404 has the same body.
	var first string
	for name, b := range bodies {
		if first == "" {
			first = b
			continue
		}
		if b != first {
			t.Errorf("%s: 404 body %s differs from %s", name, b, first)
		}
	}
}
