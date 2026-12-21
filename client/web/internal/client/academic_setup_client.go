package client

import (
	"context"
	"net/http"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Write calls of the school admin academic setup page that no other page makes. Years, terms and
// set-current use the calls of onboarding_client.go.

// CreateSubject creates a subject via POST /api/v1/academic/subjects.
func (c *GatewayClient) CreateSubject(ctx context.Context, token string, req domain.CreateSubjectRequest) error {
	return c.callJSON(ctx, token, http.MethodPost, "/api/v1/academic/subjects", req, nil, nil)
}
