package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// GetMyTeacherDashboard fetches the signed-in teacher's daily overview via GET /api/v1/academic/teachers/me/dashboard.
func (c *GatewayClient) GetMyTeacherDashboard(ctx context.Context, token string, date string) (*domain.TeacherDashboard, error) {
	path := "/api/v1/academic/teachers/me/dashboard"
	if date != "" {
		path += "?date=" + url.QueryEscape(date)
	}
	var out domain.TeacherDashboard
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &out, nil); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetMyTeacherScope fetches the signed-in teacher's assigned classes and subjects via GET /api/v1/academic/teachers/me/scope.
func (c *GatewayClient) GetMyTeacherScope(ctx context.Context, token string) (*domain.TeacherScopeView, error) {
	var out domain.TeacherScopeView
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/academic/teachers/me/scope", nil, &out, nil); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetMyTeacherSchedule fetches the signed-in teacher's weekly timetable via GET /api/v1/academic/timetable/teachers/me.
func (c *GatewayClient) GetMyTeacherSchedule(ctx context.Context, token string, date string) (*domain.TeacherSchedule, error) {
	path := "/api/v1/academic/timetable/teachers/me"
	if date != "" {
		path += "?date=" + url.QueryEscape(date)
	}
	var out domain.TeacherSchedule
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &out, nil); err != nil {
		return nil, err
	}
	return &out, nil
}
