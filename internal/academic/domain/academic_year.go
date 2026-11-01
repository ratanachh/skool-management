package domain

import (
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrInvalidDateRange      = apperr.New("invalid date range: end date must be after start date")
	ErrInvalidExamDateRange  = apperr.New("invalid exam date range: exam end date must be after exam start date")
	ErrAcademicYearNotFound  = apperr.New("academic year not found")
	ErrAcademicTermNotFound  = apperr.New("academic term not found")
	ErrActiveYearRequired    = apperr.New("school must have at least one active academic year")
	ErrDuplicateAcademicYear = apperr.New("academic year with this name already exists for the school")
)

// AcademicYear represents a full school calendar session
type AcademicYear struct {
	ID        string    `json:"id"`
	SchoolID  string    `json:"school_id"`
	Name      string    `json:"name"` // e.g. "2025-2026"
	StartDate time.Time `json:"start_date"`
	EndDate   time.Time `json:"end_date"`
	IsCurrent bool      `json:"is_current"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AcademicTerm represents a semester or term within an academic year
type AcademicTerm struct {
	ID             string     `json:"id"`
	SchoolID       string     `json:"school_id"`
	AcademicYearID string     `json:"academic_year_id"`
	Name           string     `json:"name"` // e.g. "Term 1", "Semester 1"
	StartDate      time.Time  `json:"start_date"`
	EndDate        time.Time  `json:"end_date"`
	ExamStartDate  *time.Time `json:"exam_start_date,omitempty"`
	ExamEndDate    *time.Time `json:"exam_end_date,omitempty"`
	IsCurrent      bool       `json:"is_current"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// Validate checks date ordering on an academic year
func (y *AcademicYear) Validate() error {
	if strings.TrimSpace(y.Name) == "" {
		return apperr.New("academic year name is required")
	}
	if !y.EndDate.After(y.StartDate) {
		return ErrInvalidDateRange
	}
	return nil
}

// Validate checks date ordering and exam windows on a term
func (t *AcademicTerm) Validate() error {
	if strings.TrimSpace(t.Name) == "" {
		return apperr.New("term name is required")
	}
	if strings.TrimSpace(t.AcademicYearID) == "" {
		return apperr.New("academic year ID is required")
	}
	if !t.EndDate.After(t.StartDate) {
		return ErrInvalidDateRange
	}
	if t.ExamStartDate != nil && t.ExamEndDate != nil {
		if !t.ExamEndDate.After(*t.ExamStartDate) {
			return ErrInvalidExamDateRange
		}
	}
	return nil
}
