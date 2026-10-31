package domain

import (
	"errors"
	"strings"
	"time"
)

var (
	ErrClassNotFound        = errors.New("class not found")
	ErrSectionNotFound      = errors.New("section not found")
	ErrInvalidClassCode     = errors.New("class code and name are required")
	ErrInvalidSectionName   = errors.New("section name is required")
	ErrInvalidCapacity      = errors.New("section capacity must be greater than zero")
	ErrDuplicateClassCode   = errors.New("class code already exists for this school")
	ErrDuplicateSectionName = errors.New("section name already exists for this class")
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
	return nil
}

// Validate validates section attributes
func (s *Section) Validate() error {
	if strings.TrimSpace(s.Name) == "" {
		return ErrInvalidSectionName
	}
	if strings.TrimSpace(s.ClassID) == "" {
		return errors.New("class ID is required")
	}
	if s.Capacity <= 0 {
		return ErrInvalidCapacity
	}
	return nil
}
