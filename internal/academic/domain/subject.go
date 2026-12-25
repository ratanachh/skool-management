package domain

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrSubjectNotFound       = apperr.New("subject not found")
	ErrDuplicateSubjectCode  = apperr.New("subject code already exists for this school")
	ErrInvalidSubjectCode    = apperr.New("subject code and name are required")
	ErrInvalidMarksThreshold = apperr.New("invalid marks: maximum marks must be greater than or equal to pass marks, and pass marks cannot be negative")
	ErrInvalidCreditHours    = apperr.New("credit hours and weekly periods must be positive")
	ErrMappingNotFound       = apperr.New("curriculum mapping not found")
	// ErrDuplicateMapping refuses a second mapping of the same teacher (or of no teacher) to the same
	// subject of the same class or section.
	ErrDuplicateMapping = apperr.New("this teacher is already mapped to that subject of the class or section")
	// ErrNotActiveTeacher refuses a mapping that names a staff member who is not an active teacher of
	// the school: another role, a teacher on leave or gone, or no staff member at all.
	ErrNotActiveTeacher     = apperr.New("teacher must be an active teacher of the school")
	ErrSubjectNameKmTooLong = apperr.New("khmer name must be at most 100 characters")
	// ErrSubjectArchived refuses a new academic use (mapping, slot, lesson plan, study material) of an
	// archived subject. Existing uses stay as they are.
	ErrSubjectArchived = apperr.New("subject is archived")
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
	Code          string      `json:"code"`    // e.g. "MATH-101"
	Name          string      `json:"name"`    // e.g. "Mathematics"
	NameKm        string      `json:"name_km"` // Khmer name, "" when none
	Type          SubjectType `json:"type"`    // CORE, ELECTIVE, etc.
	CreditHours   float64     `json:"credit_hours"`
	WeeklyPeriods int         `json:"weekly_periods"`
	PassMarks     float64     `json:"pass_marks"` // e.g. 50.0
	MaxMarks      float64     `json:"max_marks"`  // e.g. 100.0
	Description   string      `json:"description,omitempty"`
	// ArchivedAt is when the subject was archived, null while it is active. An archived subject keeps
	// every existing use and stays readable, but no new academic record may name it.
	ArchivedAt *time.Time `json:"archived_at"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// ClassSubjectMapping connects a subject to a class/section with an assigned designated teacher
type ClassSubjectMapping struct {
	ID          string  `json:"id"`
	SchoolID    string  `json:"school_id"`
	ClassID     string  `json:"class_id"`
	ClassName   string  `json:"class_name,omitempty"`
	SectionID   *string `json:"section_id,omitempty"`
	SectionName string  `json:"section_name,omitempty"`
	SubjectID   string  `json:"subject_id"`
	SubjectCode string  `json:"subject_code,omitempty"`
	SubjectName string  `json:"subject_name,omitempty"`
	// SubjectNameKm is the subject's Khmer name, "" when it has none.
	SubjectNameKm string    `json:"subject_name_km"`
	TeacherID     *string   `json:"teacher_id,omitempty"`
	TeacherName   string    `json:"teacher_name,omitempty"`
	IsElective    bool      `json:"is_elective"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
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
	if err := s.validateNameKm(); err != nil {
		return err
	}
	return checkLengths(field{"code", s.Code, maxCodeLen}, field{"name", s.Name, maxNameLen},
		field{"type", string(s.Type), maxCodeLen}, field{"description", s.Description, maxTextLen})
}

// validateNameKm refuses a Khmer name longer than subjects.name_km (in characters).
func (s *Subject) validateNameKm() error {
	if utf8.RuneCountInString(s.NameKm) > maxNameLen {
		return ErrSubjectNameKmTooLong
	}
	return nil
}

// ValidateEdit checks the fields a subject edit replaces: a code and a name, within their lengths,
// and the Khmer name's length.
func (s *Subject) ValidateEdit() error {
	if strings.TrimSpace(s.Code) == "" || strings.TrimSpace(s.Name) == "" {
		return ErrInvalidSubjectCode
	}
	if err := s.validateNameKm(); err != nil {
		return err
	}
	return checkLengths(field{"code", s.Code, maxCodeLen}, field{"name", s.Name, maxNameLen})
}
