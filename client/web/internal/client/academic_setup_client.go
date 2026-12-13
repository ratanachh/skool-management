package client

import (
	"context"
	"net/http"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Write calls of the school admin academic setup page. The backend offers no update or delete for
// years, terms and subjects.

// AddAcademicYear creates a year, not current, via POST /api/v1/academic/years.
func (c *GatewayClient) AddAcademicYear(ctx context.Context, token string, req domain.NewAcademicYear) error {
	return c.callJSON(ctx, token, http.MethodPost, "/api/v1/academic/years", req, nil, nil)
}

// AddAcademicTerm creates a term of a year, not current, via POST /api/v1/academic/terms.
func (c *GatewayClient) AddAcademicTerm(ctx context.Context, token string, req domain.NewAcademicTerm) error {
	return c.callJSON(ctx, token, http.MethodPost, "/api/v1/academic/terms", req, nil, nil)
}

// AddSubject creates a subject via POST /api/v1/academic/subjects. A code the school already uses is
// a 409.
func (c *GatewayClient) AddSubject(ctx context.Context, token string, req domain.NewSubject) error {
	return c.callJSON(ctx, token, http.MethodPost, "/api/v1/academic/subjects", req, nil, nil)
}
