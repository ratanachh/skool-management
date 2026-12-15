package client

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Teacher attendance grid gateway calls.

// GetAttendanceRoster reads a section's register via GET /api/v1/attendance/roster. section_id is
// always sent, empty for a class with no sections.
func (c *GatewayClient) GetAttendanceRoster(ctx context.Context, token string, q domain.AttendanceRosterQuery) (*domain.AttendanceRoster, error) {
	query := url.Values{"class_id": {q.ClassID}, "section_id": {q.SectionID}}
	for key, value := range map[string]string{"date": q.Date, "mode": q.Mode, "period_id": q.PeriodID, "subject_id": q.SubjectID} {
		if value != "" {
			query.Set(key, value)
		}
	}
	var roster domain.AttendanceRoster
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/attendance/roster?"+query.Encode(), nil, &roster, nil); err != nil {
		return nil, err
	}
	return &roster, nil
}

// RecordAttendanceBatch saves one register via POST /api/v1/attendance/batch.
func (c *GatewayClient) RecordAttendanceBatch(ctx context.Context, token string, req domain.AttendanceBatchRequest) (*domain.AttendanceBatchResult, error) {
	var result domain.AttendanceBatchResult
	if err := c.callJSON(ctx, token, http.MethodPost, "/api/v1/attendance/batch", req, &result, nil); err != nil {
		return nil, err
	}
	return &result, nil
}

// RefusalReason returns the reason code the API gave for a refusal (data.reason), "" when none.
func RefusalReason(err error) string {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Reason
	}
	return ""
}
