package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

const announcementsPath = "/api/v1/announcements"

// ListNotices returns the notices the signed-in user may read in their school, newest first, via
// GET /api/v1/announcements. The notification service decides the audience from the token.
func (c *GatewayClient) ListNotices(ctx context.Context, token string) ([]domain.Notice, error) {
	var notices []domain.Notice
	if err := c.callJSON(ctx, token, http.MethodGet, announcementsPath, nil, &notices, nil); err != nil {
		return nil, err
	}
	return notices, nil
}

// GetNotice returns one notice the signed-in user may read via GET /api/v1/announcements/{id}.
func (c *GatewayClient) GetNotice(ctx context.Context, token string, id string) (*domain.Notice, error) {
	var notice domain.Notice
	if err := c.callJSON(ctx, token, http.MethodGet, announcementsPath+"/"+url.PathEscape(id), nil, &notice, nil); err != nil {
		return nil, err
	}
	return &notice, nil
}

// CreateNotice posts a notice (school admin only) via POST /api/v1/announcements.
func (c *GatewayClient) CreateNotice(ctx context.Context, token string, req domain.CreateNoticeRequest) (*domain.Notice, error) {
	var notice domain.Notice
	if err := c.callJSON(ctx, token, http.MethodPost, announcementsPath, req, &notice, nil); err != nil {
		return nil, err
	}
	return &notice, nil
}

// UpdateNotice changes a notice's title, message and audience (school admin only) via
// PUT /api/v1/announcements/{id}.
func (c *GatewayClient) UpdateNotice(ctx context.Context, token string, id string, req domain.UpdateNoticeRequest) error {
	return c.callJSON(ctx, token, http.MethodPut, announcementsPath+"/"+url.PathEscape(id), req, nil, nil)
}

// DeleteNotice deletes a notice (school admin only) via DELETE /api/v1/announcements/{id}.
func (c *GatewayClient) DeleteNotice(ctx context.Context, token string, id string) error {
	return c.callJSON(ctx, token, http.MethodDelete, announcementsPath+"/"+url.PathEscape(id), nil, nil, nil)
}
