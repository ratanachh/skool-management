package domain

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
