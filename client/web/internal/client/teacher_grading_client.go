package client

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// ListTeacherAssignments returns the assignments in the signed-in teacher's scope.
func (c *GatewayClient) ListTeacherAssignments(ctx context.Context, token string) ([]domain.TeacherAssignment, error) {
	var list []domain.TeacherAssignment
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/assignments", nil, &list, nil); err != nil {
		return nil, err
	}
	return list, nil
}

// GetTeacherAssignment returns one assignment by ID (404 if missing or out of scope).
func (c *GatewayClient) GetTeacherAssignment(ctx context.Context, token string, assignmentID string) (*domain.TeacherAssignment, error) {
	var asgn domain.TeacherAssignment
	path := "/api/v1/assignments/" + url.PathEscape(assignmentID)
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &asgn, nil); err != nil {
		return nil, err
	}
	return &asgn, nil
}

// ListAssignmentSubmissions returns submissions for an assignment in the teacher's scope.
func (c *GatewayClient) ListAssignmentSubmissions(ctx context.Context, token string, assignmentID string) ([]domain.TeacherSubmission, error) {
	var list []domain.TeacherSubmission
	path := "/api/v1/assignments/" + url.PathEscape(assignmentID) + "/submissions"
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &list, nil); err != nil {
		return nil, err
	}
	return list, nil
}

// GradeSubmission records marks and optional feedback for a student submission.
func (c *GatewayClient) GradeSubmission(ctx context.Context, token string, submissionID string, req domain.GradeSubmissionRequest) (*domain.TeacherSubmission, error) {
	var sub domain.TeacherSubmission
	path := "/api/v1/assignments/submissions/" + url.PathEscape(submissionID) + "/grade"
	if err := c.callJSON(ctx, token, http.MethodPut, path, req, &sub, nil); err != nil {
		return nil, err
	}
	return &sub, nil
}

// IsForbidden reports whether err is a 403 from the gateway.
func IsForbidden(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusForbidden
}
