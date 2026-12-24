package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Calls of the school admin's bell schedule page over the academic service's
// /api/v1/academic/timetable/periods routes. Every rule (time order, overlap, a period with lessons)
// is the backend's; a refusal keeps its status and message for the page to show.

const timetablePeriodsPath = "/api/v1/academic/timetable/periods"

// ListTimetablePeriods returns every period of the school, ordered by number then start time.
func (c *GatewayClient) ListTimetablePeriods(ctx context.Context, token string) ([]domain.TimetablePeriod, error) {
	var periods []domain.TimetablePeriod
	if err := c.callJSON(ctx, token, http.MethodGet, timetablePeriodsPath, nil, &periods, nil); err != nil {
		return nil, err
	}
	return periods, nil
}

// CreateTimetablePeriod adds a period via POST /api/v1/academic/timetable/periods.
func (c *GatewayClient) CreateTimetablePeriod(ctx context.Context, token string, req domain.TimetablePeriodRequest) error {
	return c.callJSON(ctx, token, http.MethodPost, timetablePeriodsPath, req, nil, nil)
}

// UpdateTimetablePeriod changes a period via PUT /api/v1/academic/timetable/periods/:id.
func (c *GatewayClient) UpdateTimetablePeriod(ctx context.Context, token string, id string, req domain.TimetablePeriodRequest) error {
	return c.callJSON(ctx, token, http.MethodPut, timetablePeriodsPath+"/"+url.PathEscape(id), req, nil, nil)
}

// DeleteTimetablePeriod removes a period via DELETE /api/v1/academic/timetable/periods/:id. The
// backend refuses a period that lessons are booked in.
func (c *GatewayClient) DeleteTimetablePeriod(ctx context.Context, token string, id string) error {
	return c.callJSON(ctx, token, http.MethodDelete, timetablePeriodsPath+"/"+url.PathEscape(id), nil, nil, nil)
}
