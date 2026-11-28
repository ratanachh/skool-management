package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Exam setup calls of the school admin exam pages (INC2-07, contract I2-C4). The writes are
// SCHOOL_ADMIN only on the backend (CTO F-5).

// ListExams returns the school's exams via GET /api/v1/exams, optionally filtered by year and term.
func (c *GatewayClient) ListExams(ctx context.Context, token string, academicYearID string, termID string) ([]domain.Exam, error) {
	query := url.Values{}
	if academicYearID != "" {
		query.Set("academic_year_id", academicYearID)
	}
	if termID != "" {
		query.Set("term_id", termID)
	}
	path := "/api/v1/exams"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	var exams []domain.Exam
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &exams, nil); err != nil {
		return nil, err
	}
	return exams, nil
}

// GetExam returns one exam via GET /api/v1/exams/:id.
func (c *GatewayClient) GetExam(ctx context.Context, token string, id string) (*domain.Exam, error) {
	var exam domain.Exam
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/exams/"+url.PathEscape(id), nil, &exam, nil); err != nil {
		return nil, err
	}
	return &exam, nil
}

// CreateExam creates a SCHEDULED exam via POST /api/v1/exams.
func (c *GatewayClient) CreateExam(ctx context.Context, token string, req domain.SaveExamRequest) (*domain.Exam, error) {
	var exam domain.Exam
	if err := c.callJSON(ctx, token, http.MethodPost, "/api/v1/exams", req, &exam, nil); err != nil {
		return nil, err
	}
	return &exam, nil
}

// UpdateExam changes an exam's details or grading scale via PUT /api/v1/exams/:id. Empty fields are
// left unchanged by the backend.
func (c *GatewayClient) UpdateExam(ctx context.Context, token string, id string, req domain.SaveExamRequest) (*domain.Exam, error) {
	var exam domain.Exam
	if err := c.callJSON(ctx, token, http.MethodPut, "/api/v1/exams/"+url.PathEscape(id), req, &exam, nil); err != nil {
		return nil, err
	}
	return &exam, nil
}

// ListExamSchedules returns an exam's (class, subject) papers via GET /api/v1/exams/:id/schedules.
func (c *GatewayClient) ListExamSchedules(ctx context.Context, token string, examID string) ([]domain.ExamSchedule, error) {
	var schedules []domain.ExamSchedule
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/exams/"+url.PathEscape(examID)+"/schedules", nil, &schedules, nil); err != nil {
		return nil, err
	}
	return schedules, nil
}

// CreateExamSchedule adds one whole-class paper via POST /api/v1/exams/:id/schedules. A duplicate
// (class, subject) is a 409.
func (c *GatewayClient) CreateExamSchedule(ctx context.Context, token string, examID string, req domain.CreateExamScheduleRequest) (*domain.ExamSchedule, error) {
	var schedule domain.ExamSchedule
	if err := c.callJSON(ctx, token, http.MethodPost, "/api/v1/exams/"+url.PathEscape(examID)+"/schedules", req, &schedule, nil); err != nil {
		return nil, err
	}
	return &schedule, nil
}

// DeleteExamSchedule removes one paper via DELETE /api/v1/exams/:id/schedules/:scheduleId. Another
// school's or an unknown paper is a 404; a paper with marks is a 409.
func (c *GatewayClient) DeleteExamSchedule(ctx context.Context, token string, examID string, scheduleID string) error {
	return c.callJSON(ctx, token, http.MethodDelete, "/api/v1/exams/"+url.PathEscape(examID)+"/schedules/"+url.PathEscape(scheduleID), nil, nil, nil)
}

// ListGradingScales returns the school's grading scales via GET /api/v1/exams/grading-scales.
func (c *GatewayClient) ListGradingScales(ctx context.Context, token string) ([]domain.GradingScale, error) {
	var scales []domain.GradingScale
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/exams/grading-scales", nil, &scales, nil); err != nil {
		return nil, err
	}
	return scales, nil
}

// CreateGradingScale creates a grading scale via POST /api/v1/exams/grading-scales.
func (c *GatewayClient) CreateGradingScale(ctx context.Context, token string, req domain.CreateGradingScaleRequest) (*domain.GradingScale, error) {
	var scale domain.GradingScale
	if err := c.callJSON(ctx, token, http.MethodPost, "/api/v1/exams/grading-scales", req, &scale, nil); err != nil {
		return nil, err
	}
	return &scale, nil
}
