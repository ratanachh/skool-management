package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

var (
	// ErrNotFound is returned when a requested portal resource is not found (404).
	ErrNotFound = errors.New("portal resource not found")
	// ErrUnavailable is returned when the gateway or upstream service is unavailable (503/502).
	ErrUnavailable = errors.New("portal service unavailable")
)

// IsNotFound reports whether err represents a 404 Not Found response from the gateway.
func IsNotFound(err error) bool {
	if errors.Is(err, ErrNotFound) {
		return true
	}
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound
}

// IsUnavailable reports whether err represents a 503 or 502 unavailable response.
func IsUnavailable(err error) bool {
	if errors.Is(err, ErrUnavailable) {
		return true
	}
	var apiErr *APIError
	return errors.As(err, &apiErr) && (apiErr.Status == http.StatusServiceUnavailable || apiErr.Status == http.StatusBadGateway)
}

func mapPortalError(err error) error {
	if err == nil {
		return nil
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Status {
		case http.StatusNotFound:
			return fmt.Errorf("%w: %w", ErrNotFound, apiErr)
		case http.StatusServiceUnavailable, http.StatusBadGateway:
			return fmt.Errorf("%w: %w", ErrUnavailable, apiErr)
		}
	}
	return err
}

// --- Parent Portal Client Methods (api-contract 3.5) ---

// ListMyChildren returns the allow-listed profiles of all children linked to the authenticated guardian.
func (c *GatewayClient) ListMyChildren(ctx context.Context, token string) ([]domain.PortalStudent, error) {
	children := make([]domain.PortalStudent, 0)
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/parent/children", nil, &children, nil); err != nil {
		return nil, mapPortalError(err)
	}
	return children, nil
}

// GetMyChild returns the allow-listed profile for one linked child.
func (c *GatewayClient) GetMyChild(ctx context.Context, token string, studentID string) (*domain.PortalStudent, error) {
	var child domain.PortalStudent
	path := "/api/v1/parent/children/" + url.PathEscape(studentID)
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &child, nil); err != nil {
		return nil, mapPortalError(err)
	}
	return &child, nil
}

// GetChildAttendance returns attendance summary and history records for a linked child.
func (c *GatewayClient) GetChildAttendance(ctx context.Context, token string, studentID string, filter domain.AttendanceRange) (*domain.PortalAttendanceView, error) {
	var view domain.PortalAttendanceView
	q := url.Values{}
	if filter.StartDate != "" {
		q.Set("start_date", filter.StartDate)
	}
	if filter.EndDate != "" {
		q.Set("end_date", filter.EndDate)
	}
	path := "/api/v1/parent/children/" + url.PathEscape(studentID) + "/attendance"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &view, nil); err != nil {
		return nil, mapPortalError(err)
	}
	return &view, nil
}

// ListChildHomework returns assigned homework and submission status for a linked child.
func (c *GatewayClient) ListChildHomework(ctx context.Context, token string, studentID string) ([]domain.PortalHomeworkItem, error) {
	items := make([]domain.PortalHomeworkItem, 0)
	path := "/api/v1/parent/children/" + url.PathEscape(studentID) + "/homework"
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &items, nil); err != nil {
		return nil, mapPortalError(err)
	}
	return items, nil
}

// ListChildExams returns published exams for a linked child's class.
func (c *GatewayClient) ListChildExams(ctx context.Context, token string, studentID string) ([]domain.PortalExam, error) {
	exams := make([]domain.PortalExam, 0)
	path := "/api/v1/parent/children/" + url.PathEscape(studentID) + "/exams"
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &exams, nil); err != nil {
		return nil, mapPortalError(err)
	}
	return exams, nil
}

// GetChildExamResults returns recorded marks for a linked child on a published exam.
func (c *GatewayClient) GetChildExamResults(ctx context.Context, token string, studentID string, examID string) ([]domain.PortalExamResult, error) {
	results := make([]domain.PortalExamResult, 0)
	path := "/api/v1/parent/children/" + url.PathEscape(studentID) + "/exams/" + url.PathEscape(examID) + "/results"
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &results, nil); err != nil {
		return nil, mapPortalError(err)
	}
	return results, nil
}

// GetChildReportCard returns the official report card for a linked child on a published exam.
func (c *GatewayClient) GetChildReportCard(ctx context.Context, token string, studentID string, examID string) (*domain.PortalReportCard, error) {
	var card domain.PortalReportCard
	path := "/api/v1/parent/children/" + url.PathEscape(studentID) + "/report-cards/" + url.PathEscape(examID)
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &card, nil); err != nil {
		return nil, mapPortalError(err)
	}
	return &card, nil
}

// ListChildInvoices returns the allow-listed invoices for a linked child.
func (c *GatewayClient) ListChildInvoices(ctx context.Context, token string, studentID string) ([]domain.PortalInvoice, error) {
	invoices := make([]domain.PortalInvoice, 0)
	path := "/api/v1/parent/children/" + url.PathEscape(studentID) + "/invoices"
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &invoices, nil); err != nil {
		return nil, mapPortalError(err)
	}
	return invoices, nil
}

// GetChildInvoice returns a single allow-listed invoice for a linked child.
func (c *GatewayClient) GetChildInvoice(ctx context.Context, token string, studentID string, invoiceID string) (*domain.PortalInvoice, error) {
	var inv domain.PortalInvoice
	path := "/api/v1/parent/children/" + url.PathEscape(studentID) + "/invoices/" + url.PathEscape(invoiceID)
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &inv, nil); err != nil {
		return nil, mapPortalError(err)
	}
	return &inv, nil
}

// --- Student Portal Client Methods (api-contract 3.5) ---

// GetMyStudentProfile returns the authenticated student's own allow-listed profile.
func (c *GatewayClient) GetMyStudentProfile(ctx context.Context, token string) (*domain.PortalStudent, error) {
	var student domain.PortalStudent
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/student/me", nil, &student, nil); err != nil {
		return nil, mapPortalError(err)
	}
	return &student, nil
}

// GetMyAttendance returns attendance summary and day-by-day logs for the authenticated student.
func (c *GatewayClient) GetMyAttendance(ctx context.Context, token string, filter domain.AttendanceRange) (*domain.PortalAttendanceView, error) {
	var view domain.PortalAttendanceView
	q := url.Values{}
	if filter.StartDate != "" {
		q.Set("start_date", filter.StartDate)
	}
	if filter.EndDate != "" {
		q.Set("end_date", filter.EndDate)
	}
	path := "/api/v1/student/attendance"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &view, nil); err != nil {
		return nil, mapPortalError(err)
	}
	return &view, nil
}

// ListMyHomework lists homework assigned to the authenticated student's class with submission status.
func (c *GatewayClient) ListMyHomework(ctx context.Context, token string) ([]domain.PortalHomeworkItem, error) {
	items := make([]domain.PortalHomeworkItem, 0)
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/student/homework", nil, &items, nil); err != nil {
		return nil, mapPortalError(err)
	}
	return items, nil
}

// GetMySubmission returns the student's submission and grading feedback for one assignment.
func (c *GatewayClient) GetMySubmission(ctx context.Context, token string, assignmentID string) (*domain.PortalSubmission, error) {
	var sub domain.PortalSubmission
	path := "/api/v1/student/homework/" + url.PathEscape(assignmentID) + "/submission"
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &sub, nil); err != nil {
		return nil, mapPortalError(err)
	}
	return &sub, nil
}

// ListMyExams returns published exams for the authenticated student's class.
func (c *GatewayClient) ListMyExams(ctx context.Context, token string) ([]domain.PortalExam, error) {
	exams := make([]domain.PortalExam, 0)
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/student/exams", nil, &exams, nil); err != nil {
		return nil, mapPortalError(err)
	}
	return exams, nil
}

// GetMyExamResults returns recorded marks for the authenticated student on a published exam.
func (c *GatewayClient) GetMyExamResults(ctx context.Context, token string, examID string) ([]domain.PortalExamResult, error) {
	results := make([]domain.PortalExamResult, 0)
	path := "/api/v1/student/exams/" + url.PathEscape(examID) + "/results"
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &results, nil); err != nil {
		return nil, mapPortalError(err)
	}
	return results, nil
}

// GetMyReportCard returns the official report card for the authenticated student on a published exam.
func (c *GatewayClient) GetMyReportCard(ctx context.Context, token string, examID string) (*domain.PortalReportCard, error) {
	var card domain.PortalReportCard
	path := "/api/v1/student/report-cards/" + url.PathEscape(examID)
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &card, nil); err != nil {
		return nil, mapPortalError(err)
	}
	return &card, nil
}

// ListMyInvoices returns the student's allow-listed invoices.
func (c *GatewayClient) ListMyInvoices(ctx context.Context, token string) ([]domain.PortalInvoice, error) {
	invoices := make([]domain.PortalInvoice, 0)
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/student/invoices", nil, &invoices, nil); err != nil {
		return nil, mapPortalError(err)
	}
	return invoices, nil
}
