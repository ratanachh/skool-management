package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Calls of the school admin academic setup page that no other page makes. Creating and editing years,
// creating terms and set-current use the calls of onboarding_client.go.

// CreateSubject creates a subject via POST /api/v1/academic/subjects.
func (c *GatewayClient) CreateSubject(ctx context.Context, token string, req domain.CreateSubjectRequest) error {
	return c.callJSON(ctx, token, http.MethodPost, "/api/v1/academic/subjects", req, nil, nil)
}

// UpdateAcademicTerm changes a term's name and dates via PUT /api/v1/academic/terms/:id.
func (c *GatewayClient) UpdateAcademicTerm(ctx context.Context, token string, id string, req domain.UpdateAcademicTermRequest) error {
	return c.callJSON(ctx, token, http.MethodPut, "/api/v1/academic/terms/"+url.PathEscape(id), req, nil, nil)
}

// UpdateSubject changes a subject's code and name via PUT /api/v1/academic/subjects/:id.
func (c *GatewayClient) UpdateSubject(ctx context.Context, token string, id string, req domain.UpdateSubjectRequest) error {
	return c.callJSON(ctx, token, http.MethodPut, "/api/v1/academic/subjects/"+url.PathEscape(id), req, nil, nil)
}

// ListSubjectsWithArchived returns every subject of the school, archived ones included (their
// ArchivedAt is set), via GET /api/v1/academic/subjects?archived=include. Only the academic setup page
// lists archived subjects; pickers use ListSubjects.
func (c *GatewayClient) ListSubjectsWithArchived(ctx context.Context, token string) ([]domain.Subject, error) {
	var subjects []domain.Subject
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/academic/subjects?archived=include", nil, &subjects, nil); err != nil {
		return nil, err
	}
	return subjects, nil
}

// ArchiveSubject archives a subject via POST /api/v1/academic/subjects/:id/archive. Nothing is
// removed: it leaves the pickers and new academic uses are refused until it is restored.
func (c *GatewayClient) ArchiveSubject(ctx context.Context, token string, id string) error {
	return c.callJSON(ctx, token, http.MethodPost, "/api/v1/academic/subjects/"+url.PathEscape(id)+"/archive", nil, nil, nil)
}

// RestoreSubject makes an archived subject active again via POST /api/v1/academic/subjects/:id/restore.
func (c *GatewayClient) RestoreSubject(ctx context.Context, token string, id string) error {
	return c.callJSON(ctx, token, http.MethodPost, "/api/v1/academic/subjects/"+url.PathEscape(id)+"/restore", nil, nil, nil)
}
