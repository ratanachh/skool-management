package domain

import (
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrSubjectNotFound       = apperr.New("subject not found")
	ErrDuplicateSubjectCode  = apperr.New("subject code already exists for this school")
	ErrInvalidSubjectCode    = apperr.New("subject code and name are required")
	ErrInvalidMarksThreshold = apperr.New("invalid marks: maximum marks must be greater than or equal to pass marks, and pass marks cannot be negative")
	ErrInvalidCreditHours    = apperr.New("credit hours and weekly periods must be positive")
	ErrMappingNotFound       = apperr.New("curriculum mapping not found")
)

type SubjectType string

const (
	SubjectTypeCore            SubjectType = "CORE"
	SubjectTypeElective        SubjectType = "ELECTIVE"
	SubjectTypeExtraCurricular SubjectType = "EXTRA_CURRICULAR"
	SubjectTypeLanguage        SubjectType = "LANGUAGE"
)

// Subject represents an educational subject or course in the catalog
type Subject struct {
	ID            string      `json:"id"`
	SchoolID      string      `json:"school_id"`
	Code          string      `json:"code"` // e.g. "MATH-101"
	Name          string      `json:"name"` // e.g. "Mathematics"
	Type          SubjectType `json:"type"` // CORE, ELECTIVE, etc.
	CreditHours   float64     `json:"credit_hours"`
	WeeklyPeriods int         `json:"weekly_periods"`
	PassMarks     float64     `json:"pass_marks"` // e.g. 50.0
	MaxMarks      float64     `json:"max_marks"`  // e.g. 100.0
	Description   string      `json:"description,omitempty"`
	CreatedAt     time.Time   `json:"created_at"`
	UpdatedAt     time.Time   `json:"updated_at"`
}

// ClassSubjectMapping connects a subject to a class/section with an assigned designated teacher
type ClassSubjectMapping struct {
	ID          string    `json:"id"`
	SchoolID    string    `json:"school_id"`
	ClassID     string    `json:"class_id"`
	ClassName   string    `json:"class_name,omitempty"`
	SectionID   *string   `json:"section_id,omitempty"`
	SectionName string    `json:"section_name,omitempty"`
	SubjectID   string    `json:"subject_id"`
	SubjectCode string    `json:"subject_code,omitempty"`
	SubjectName string    `json:"subject_name,omitempty"`
	TeacherID   *string   `json:"teacher_id,omitempty"`
	TeacherName string    `json:"teacher_name,omitempty"`
	IsElective  bool      `json:"is_elective"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Validate validates subject constraints
func (s *Subject) Validate() error {
	if strings.TrimSpace(s.Code) == "" || strings.TrimSpace(s.Name) == "" {
		return ErrInvalidSubjectCode
	}
	if s.PassMarks < 0 || s.MaxMarks < s.PassMarks {
		return ErrInvalidMarksThreshold
	}
	if s.CreditHours <= 0 || s.WeeklyPeriods <= 0 {
		return ErrInvalidCreditHours
	}
	return checkLengths(field{"code", s.Code, maxCodeLen}, field{"name", s.Name, maxNameLen},
		field{"type", string(s.Type), maxCodeLen}, field{"description", s.Description, maxTextLen})
}

// ValidateCodeName checks the fields a subject edit replaces: a code and a name, within their lengths.
func (s *Subject) ValidateCodeName() error {
	if strings.TrimSpace(s.Code) == "" || strings.TrimSpace(s.Name) == "" {
		return ErrInvalidSubjectCode
	}
	return checkLengths(field{"code", s.Code, maxCodeLen}, field{"name", s.Name, maxNameLen})
}
