package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Write calls of the school admin academic setup page that no other page makes. Creating years, terms and
// set-current use the calls of onboarding_client.go.

// CreateSubject creates a subject via POST /api/v1/academic/subjects.
func (c *GatewayClient) CreateSubject(ctx context.Context, token string, req domain.CreateSubjectRequest) error {
	return c.callJSON(ctx, token, http.MethodPost, "/api/v1/academic/subjects", req, nil, nil)
}

// UpdateAcademicYear changes a year's name and dates, with its listed terms, via
// PUT /api/v1/academic/years/:id.
func (c *GatewayClient) UpdateAcademicYear(ctx context.Context, token string, id string, req domain.UpdateAcademicYearRequest) error {
	return c.callJSON(ctx, token, http.MethodPut, "/api/v1/academic/years/"+url.PathEscape(id), req, nil, nil)
}

// UpdateAcademicTerm changes a term's name and dates via PUT /api/v1/academic/terms/:id.
func (c *GatewayClient) UpdateAcademicTerm(ctx context.Context, token string, id string, req domain.UpdateAcademicTermRequest) error {
	return c.callJSON(ctx, token, http.MethodPut, "/api/v1/academic/terms/"+url.PathEscape(id), req, nil, nil)
}

// UpdateSubject changes a subject's code and name via PUT /api/v1/academic/subjects/:id.
func (c *GatewayClient) UpdateSubject(ctx context.Context, token string, id string, req domain.UpdateSubjectRequest) error {
	return c.callJSON(ctx, token, http.MethodPut, "/api/v1/academic/subjects/"+url.PathEscape(id), req, nil, nil)
}
