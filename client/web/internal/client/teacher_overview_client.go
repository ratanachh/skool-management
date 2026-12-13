package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// GetMyTeacherDashboard fetches the calling teacher's dashboard (GET /api/v1/academic/teachers/me/dashboard).
func (c *GatewayClient) GetMyTeacherDashboard(ctx context.Context, token string, date string) (*domain.TeacherDashboard, error) {
	path := "/api/v1/academic/teachers/me/dashboard"
	if date != "" {
		path += "?date=" + url.QueryEscape(date)
	}
	var dash domain.TeacherDashboard
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &dash, nil); err != nil {
		return nil, err
	}
	return &dash, nil
}

// GetMyTeacherSchedule fetches the calling teacher's weekly timetable (GET /api/v1/academic/timetable/teachers/me).
func (c *GatewayClient) GetMyTeacherSchedule(ctx context.Context, token string, date string) (*domain.TeacherSchedule, error) {
	path := "/api/v1/academic/timetable/teachers/me"
	if date != "" {
		path += "?date=" + url.QueryEscape(date)
	}
	var sched domain.TeacherSchedule
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &sched, nil); err != nil {
		return nil, err
	}
	return &sched, nil
}

// GetMyTeacherScope fetches the calling teacher's assigned classes and subjects (GET /api/v1/academic/teachers/me/scope).
func (c *GatewayClient) GetMyTeacherScope(ctx context.Context, token string) (*domain.TeacherScopeView, error) {
	var scope domain.TeacherScopeView
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/academic/teachers/me/scope", nil, &scope, nil); err != nil {
		return nil, err
	}
	return &scope, nil
}
