package domain

import (
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrClassNotFound        = apperr.New("class not found")
	ErrSectionNotFound      = apperr.New("section not found")
	ErrInvalidClassCode     = apperr.New("class code and name are required")
	ErrInvalidSectionName   = apperr.New("section name is required")
	ErrInvalidCapacity      = apperr.New("section capacity must be greater than zero")
	ErrDuplicateClassCode   = apperr.New("class code already exists for this school")
	ErrDuplicateSectionName = apperr.New("section name already exists for this class")
)

// GradeClass represents a grade level / standard class tier (e.g. Grade 10, Kindergarten)
type GradeClass struct {
	ID          string    `json:"id"`
	SchoolID    string    `json:"school_id"`
	Name        string    `json:"name"`        // e.g. "Grade 10"
	Code        string    `json:"code"`        // e.g. "G10"
	GradeLevel  int       `json:"grade_level"` // e.g. 10
	Description string    `json:"description,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Section represents a distinct cohort / division of a grade class (e.g. Grade 10 - Section A)
type Section struct {
	ID            string    `json:"id"`
	SchoolID      string    `json:"school_id"`
	ClassID       string    `json:"class_id"`
	Name          string    `json:"name"`     // e.g. "Section A"
	Capacity      int       `json:"capacity"` // e.g. 35
	RoomNumber    string    `json:"room_number,omitempty"`
	HeadTeacherID string    `json:"head_teacher_id,omitempty"` // Homeroom Teacher User ID
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Validate validates grade class attributes
func (c *GradeClass) Validate() error {
	if strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.Code) == "" {
		return ErrInvalidClassCode
	}
	return checkLengths(field{"code", c.Code, maxCodeLen}, field{"name", c.Name, maxNameLen},
		field{"description", c.Description, maxTextLen})
}

// Validate validates section attributes
func (s *Section) Validate() error {
	if strings.TrimSpace(s.Name) == "" {
		return ErrInvalidSectionName
	}
	if strings.TrimSpace(s.ClassID) == "" {
		return apperr.New("class ID is required")
	}
	if s.Capacity <= 0 {
		return ErrInvalidCapacity
	}
	return checkLengths(field{"name", s.Name, maxShortNameLen}, field{"room_number", s.RoomNumber, maxShortNameLen})
}
