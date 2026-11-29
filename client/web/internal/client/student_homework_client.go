package client

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// SubmitMyHomework hands in (or replaces) the authenticated student's own work for one assignment
// via POST /api/v1/student/homework/:id/submissions.
func (c *GatewayClient) SubmitMyHomework(ctx context.Context, token string, assignmentID string, req domain.SubmitHomeworkRequest) (*domain.PortalSubmission, error) {
	var sub domain.PortalSubmission
	path := "/api/v1/student/homework/" + url.PathEscape(assignmentID) + "/submissions"
	if err := c.callJSON(ctx, token, http.MethodPost, path, req, &sub, nil); err != nil {
		return nil, mapPortalError(err)
	}
	return &sub, nil
}

// IsConflict reports whether err is a 409 from the gateway.
func IsConflict(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict
}
