package domain

import "time"

// Column sizes of the academic service (academic_years, academic_terms, subjects).
const (
	AcademicNameMaxLength = 100
	SubjectCodeMaxLength  = 50
)

// NewAcademicYear is the payload of POST /api/v1/academic/years from the academic setup page. It has
// no is_current: the current year changes only through the confirmed "Set as current" action.
type NewAcademicYear struct {
	Name      string    `json:"name"`
	StartDate time.Time `json:"start_date"`
	EndDate   time.Time `json:"end_date"`
}

// NewAcademicTerm is the payload of POST /api/v1/academic/terms from the academic setup page. It has
// no is_current: the backend does not clear the previous current term when a term is created.
type NewAcademicTerm struct {
	AcademicYearID string    `json:"academic_year_id"`
	Name           string    `json:"name"`
	StartDate      time.Time `json:"start_date"`
	EndDate        time.Time `json:"end_date"`
}

// NewSubject is the payload of POST /api/v1/academic/subjects. Type, hours and marks keep the
// backend's defaults. The backend has no Khmer name field.
type NewSubject struct {
	Code string `json:"code"`
	Name string `json:"name"`
}
