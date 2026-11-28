package assessment_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
)

// TestGradeMarksBoundedByMaxMarks_Integration checks the I2-C11 grade table against real
// PostgreSQL: marks above the assignment's max_marks (20 in the fixture) answer 400 with the
// apperr message and write nothing (QA-51-04); marks equal to max_marks grade.
func TestGradeMarksBoundedByMaxMarks_Integration(t *testing.T) {
	e := newSubmissionEnv(t)
	ctx := context.Background()
	e.assignment(t, submissionSchoolA, "asg-max", time.Now().Add(48*time.Hour))

	tests := []struct {
		name    string
		student string
		body    string
		want    int
	}{
		{name: "above max_marks", student: "std-max-1", body: `{"marks_obtained": 20.5}`, want: http.StatusBadRequest},
		{name: "far above max_marks", student: "std-max-2", body: `{"marks_obtained": 100}`, want: http.StatusBadRequest},
		{name: "equal to max_marks", student: "std-max-3", body: `{"marks_obtained": 20}`, want: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sub, err := e.assessSvc.SubmitAssignment(ctx, adminCaller(submissionSchoolA), "asg-max", service.SubmitAssignmentDTO{StudentID: tt.student, SubmissionText: "work"})
			if err != nil {
				t.Fatal(err)
			}
			status, out := e.call(t, submissionSchoolA, http.MethodPut, "/api/v1/assignments/submissions/"+sub.ID+"/grade", tt.body)
			if status != tt.want {
				t.Fatalf("grade = %d %v, want %d", status, out, tt.want)
			}
			row := e.stored(t, submissionSchoolA, sub.ID)
			events := e.gradedEvents(t, sub.ID)
			if tt.want == http.StatusBadRequest {
				if out["error"] != domain.ErrMarksAboveMax.Error() {
					t.Errorf("400 body = %v, want the apperr message", out)
				}
				if row.status != "SUBMITTED" || row.marks != nil || events != 0 {
					t.Errorf("after the 400: row %+v, graded events %d; want untouched, no event", row, events)
				}
				return
			}
			if row.status != "GRADED" || events != 1 {
				t.Errorf("after the 200: row %+v, graded events %d; want GRADED and 1 event", row, events)
			}
		})
	}
}
