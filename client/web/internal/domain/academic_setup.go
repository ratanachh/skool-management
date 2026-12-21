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
