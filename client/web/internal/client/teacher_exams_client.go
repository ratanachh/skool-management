package client

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// IsForbidden reports whether err represents a 403 Forbidden response from the gateway.
func IsForbidden(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusForbidden
}

// IsValidationError reports whether err represents a 400 or 422 validation response from the gateway.
func IsValidationError(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && (apiErr.Status == http.StatusBadRequest || apiErr.Status == http.StatusUnprocessableEntity)
}

// ListTeacherExams returns exams with at least one schedule in the caller's G1 scope (GET /api/v1/exams/mine).
func (c *GatewayClient) ListTeacherExams(ctx context.Context, token string, status string, academicYearID string) ([]domain.TeacherExamSummary, error) {
	q := url.Values{}
	if status != "" {
		q.Set("status", status)
	}
	if academicYearID != "" {
		q.Set("academic_year_id", academicYearID)
	}
	path := "/api/v1/exams/mine"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var list []domain.TeacherExamSummary
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &list, nil); err != nil {
		return nil, err
	}
	return list, nil
}

// GetExamMarksheet loads the exam's visible schedules, pupils, saved marks, and publish availability.
func (c *GatewayClient) GetExamMarksheet(ctx context.Context, token string, examID string, scheduleID string) (*domain.ExamMarksheetView, error) {
	path := "/api/v1/exams/" + url.PathEscape(examID) + "/marksheet"
	if scheduleID != "" {
		path += "?schedule_id=" + url.QueryEscape(scheduleID)
	}
	var view domain.ExamMarksheetView
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &view, nil); err != nil {
		return nil, err
	}
	return &view, nil
}

// SaveExamMarksheet saves marks for one exam schedule via POST /api/v1/exams/:id/marksheet.
func (c *GatewayClient) SaveExamMarksheet(ctx context.Context, token string, examID string, req domain.SaveMarksheetRequest) error {
	path := "/api/v1/exams/" + url.PathEscape(examID) + "/marksheet"
	return c.callJSON(ctx, token, http.MethodPost, path, req, nil, nil)
}

// PublishExam publishes an exam's results via POST /api/v1/exams/:id/publish.
func (c *GatewayClient) PublishExam(ctx context.Context, token string, examID string) (*domain.Exam, error) {
	var exam domain.Exam
	path := "/api/v1/exams/" + url.PathEscape(examID) + "/publish"
	if err := c.callJSON(ctx, token, http.MethodPost, path, nil, &exam, nil); err != nil {
		return nil, err
	}
	return &exam, nil
}
