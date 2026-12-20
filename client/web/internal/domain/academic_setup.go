package domain

import "time"

// Column sizes of the academic service (academic_years.name, academic_terms.name, subjects.code and
// subjects.name).
const (
	AcademicNameMaxLength = 100
	SubjectCodeMaxLength  = 50
)

// CreateSubjectRequest is the payload of POST /api/v1/academic/subjects from the academic setup page.
// Type, hours and marks keep the backend's defaults.
type CreateSubjectRequest struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// UpdateAcademicYearRequest is the payload of PUT /api/v1/academic/years/:id (api-contract I3-C2). Terms
// holds every existing term of the year, so the year and its terms move together (ADR-006 rule 8(a)).
// It has no is_current field: an edit never changes the current year.
type UpdateAcademicYearRequest struct {
	Name      string                  `json:"name"`
	StartDate time.Time               `json:"start_date"`
	EndDate   time.Time               `json:"end_date"`
	Terms     []UpdateYearTermRequest `json:"terms,omitempty"`
}

// UpdateYearTermRequest is one listed term of a year edit.
type UpdateYearTermRequest struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	StartDate time.Time `json:"start_date"`
	EndDate   time.Time `json:"end_date"`
}

// UpdateAcademicTermRequest is the payload of PUT /api/v1/academic/terms/:id. Exam dates are kept by
// the backend; no page sends them.
type UpdateAcademicTermRequest struct {
	Name      string    `json:"name"`
	StartDate time.Time `json:"start_date"`
	EndDate   time.Time `json:"end_date"`
}

// UpdateSubjectRequest is the payload of PUT /api/v1/academic/subjects/:id.
type UpdateSubjectRequest struct {
	Code string `json:"code"`
	Name string `json:"name"`
}
