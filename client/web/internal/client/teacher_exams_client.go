package client

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Teacher exam marksheet and publish gateway calls (INC2-08).

// ListTeacherExams returns exams with at least one schedule in the caller's scope via GET /api/v1/exams/mine.
func (c *GatewayClient) ListTeacherExams(ctx context.Context, token string, status string, academicYearID string) ([]domain.TeacherExamSummary, error) {
	query := url.Values{}
	if status != "" {
		query.Set("status", status)
	}
	if academicYearID != "" {
		query.Set("academic_year_id", academicYearID)
	}
	path := "/api/v1/exams/mine"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	var exams []domain.TeacherExamSummary
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &exams, nil); err != nil {
		return nil, err
	}
	return exams, nil
}

// GetExamMarksheet returns visible schedules, pupils, and publish availability via GET /api/v1/exams/:id/marksheet.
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

// RecordBatchMarksheet saves marks for one exam schedule via POST /api/v1/exams/:id/marksheet.
func (c *GatewayClient) RecordBatchMarksheet(ctx context.Context, token string, examID string, req domain.BatchMarksheetRequest) (*domain.BatchMarksheetResponse, error) {
	path := "/api/v1/exams/" + url.PathEscape(examID) + "/marksheet"
	var resp domain.BatchMarksheetResponse
	if err := c.callJSON(ctx, token, http.MethodPost, path, req, &resp, nil); err != nil {
		return nil, err
	}
	return &resp, nil
}

// PublishExam publishes an exam's results via POST /api/v1/exams/:id/publish.
func (c *GatewayClient) PublishExam(ctx context.Context, token string, examID string) (*domain.Exam, error) {
	path := "/api/v1/exams/" + url.PathEscape(examID) + "/publish"
	var exam domain.Exam
	if err := c.callJSON(ctx, token, http.MethodPost, path, struct{}{}, &exam, nil); err != nil {
		return nil, err
	}
	return &exam, nil
}

// IsForbidden reports whether err represents a 403 Forbidden response from the gateway.
func IsForbidden(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusForbidden
}

// IsServerError reports whether err represents a 5xx response from the gateway or an upstream failure.
func IsServerError(err error) bool {
	if IsUnavailable(err) {
		return true
	}
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status >= http.StatusInternalServerError
}
