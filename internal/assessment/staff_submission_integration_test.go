package assessment_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
)

// TestAssessmentService_StaffSubmitPathUnchanged checks that the student portal scoping does not
// narrow the staff SubmitAssignment path: it records a submission for any assignment of the school,
// whatever its class or status, and rejects an assignment of another school.
func TestAssessmentService_StaffSubmitPathUnchanged(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newScopeEnv(t, nil)
	e.seed(t, "scope-staff-other-class", scopeClass11, "sub-math", domain.AssignmentStatusPublished)
	e.seed(t, "scope-staff-draft", scopeClass10, "sub-math", domain.AssignmentStatusDraft)
	ctx := context.Background()

	for _, id := range []string{"scope-staff-other-class", "scope-staff-draft"} {
		sub, err := e.assessSvc.SubmitAssignment(ctx, scopeSchool, id, service.SubmitAssignmentDTO{StudentID: "scope-std-x", SubmissionText: "staff entered"})
		if err != nil {
			t.Errorf("staff SubmitAssignment(%s) error = %v, want nil", id, err)
			continue
		}
		if sub.AssignmentID != id || sub.StudentID != "scope-std-x" {
			t.Errorf("staff SubmitAssignment(%s) = %+v", id, sub)
		}
	}
	if _, err := e.assessSvc.SubmitAssignment(ctx, "scope-school-b", "scope-staff-draft", service.SubmitAssignmentDTO{StudentID: "scope-std-x", SubmissionText: "x"}); !errors.Is(err, domain.ErrAssignmentNotFound) {
		t.Errorf("cross-school staff SubmitAssignment error = %v, want ErrAssignmentNotFound", err)
	}
}
