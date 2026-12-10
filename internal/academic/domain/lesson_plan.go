package domain

import (
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrLessonPlanNotFound          = apperr.New("lesson plan not found")
	ErrInvalidLessonPlanTitle      = apperr.New("lesson plan title, teacher, subject, class, and academic year are required")
	ErrInvalidCompletionPercentage = apperr.New("completion percentage must be between 0 and 100")
	ErrMaterialNotFound            = apperr.New("study material not found")
	ErrInvalidMaterialTitle        = apperr.New("study material title, file URL, subject, and teacher are required")
	// ErrNotLessonAuthor means a teacher tried to add a lesson plan or study material in another
	// teacher's name, or for a class, section or subject they do not teach.
	ErrNotLessonAuthor = apperr.New("teachers can only add lesson plans and study materials in their own name, for a class and subject they teach")
)

type LessonPlanStatus string

const (
	LessonPlanStatusDraft      LessonPlanStatus = "DRAFT"
	LessonPlanStatusPlanned    LessonPlanStatus = "PLANNED"
	LessonPlanStatusInProgress LessonPlanStatus = "IN_PROGRESS"
	LessonPlanStatusCompleted  LessonPlanStatus = "COMPLETED"
	LessonPlanStatusCancelled  LessonPlanStatus = "CANCELLED"
)

type MaterialType string

const (
	MaterialTypeDocument     MaterialType = "DOCUMENT"
	MaterialTypePresentation MaterialType = "PRESENTATION"
	MaterialTypeWorksheet    MaterialType = "WORKSHEET"
	MaterialTypeVideoLink    MaterialType = "VIDEO_LINK"
	MaterialTypeExternalLink MaterialType = "EXTERNAL_LINK"
)

type MaterialStatus string

const (
	MaterialStatusDraft     MaterialStatus = "DRAFT"
	MaterialStatusPublished MaterialStatus = "PUBLISHED"
	MaterialStatusScheduled MaterialStatus = "SCHEDULED"
)

// LessonPlan represents a structured curriculum lesson unit
type LessonPlan struct {
	ID                   string           `json:"id"`
	SchoolID             string           `json:"school_id"`
	TeacherID            string           `json:"teacher_id"`
	TeacherName          string           `json:"teacher_name,omitempty"`
	AcademicYearID       string           `json:"academic_year_id"`
	ClassID              string           `json:"class_id"`
	ClassName            string           `json:"class_name,omitempty"`
	SectionID            string           `json:"section_id,omitempty"`
	SectionName          string           `json:"section_name,omitempty"`
	SubjectID            string           `json:"subject_id"`
	SubjectName          string           `json:"subject_name,omitempty"`
	Title                string           `json:"title"`
	UnitChapter          string           `json:"unit_chapter,omitempty"`
	Topic                string           `json:"topic,omitempty"`
	LearningObjectives   string           `json:"learning_objectives,omitempty"`
	PlannedActivities    string           `json:"planned_activities,omitempty"`
	ResourcesNeeded      string           `json:"resources_needed,omitempty"`
	DurationPeriods      int              `json:"duration_periods"`
	TargetDate           *time.Time       `json:"target_date,omitempty"`
	CompletedDate        *time.Time       `json:"completed_date,omitempty"`
	Status               LessonPlanStatus `json:"status"`
	CompletionPercentage int              `json:"completion_percentage"` // 0 - 100
	CreatedAt            time.Time        `json:"created_at"`
	UpdatedAt            time.Time        `json:"updated_at"`
}

func (l *LessonPlan) Validate() error {
	if strings.TrimSpace(l.Title) == "" || l.TeacherID == "" || l.SubjectID == "" || l.ClassID == "" || l.AcademicYearID == "" {
		return ErrInvalidLessonPlanTitle
	}
	if l.CompletionPercentage < 0 || l.CompletionPercentage > 100 {
		return ErrInvalidCompletionPercentage
	}
	if l.Status == "" {
		l.Status = LessonPlanStatusPlanned
	}
	if l.DurationPeriods <= 0 {
		l.DurationPeriods = 1
	}
	return nil
}

// StudyMaterial represents a published or scheduled educational digital resource
type StudyMaterial struct {
	ID            string         `json:"id"`
	SchoolID      string         `json:"school_id"`
	TeacherID     string         `json:"teacher_id"`
	TeacherName   string         `json:"teacher_name,omitempty"`
	ClassID       string         `json:"class_id,omitempty"`
	ClassName     string         `json:"class_name,omitempty"`
	SectionID     string         `json:"section_id,omitempty"`
	SectionName   string         `json:"section_name,omitempty"`
	SubjectID     string         `json:"subject_id"`
	SubjectName   string         `json:"subject_name,omitempty"`
	LessonPlanID  string         `json:"lesson_plan_id,omitempty"`
	Title         string         `json:"title"`
	Description   string         `json:"description,omitempty"`
	MaterialType  MaterialType   `json:"material_type"`
	FileURL       string         `json:"file_url"`
	FileSizeBytes int64          `json:"file_size_bytes"`
	MimeType      string         `json:"mime_type,omitempty"`
	UnitChapter   string         `json:"unit_chapter,omitempty"`
	Topic         string         `json:"topic,omitempty"`
	Status        MaterialStatus `json:"status"`
	PublishAt     *time.Time     `json:"publish_at,omitempty"`
	DownloadCount int            `json:"download_count"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
}

func (m *StudyMaterial) Validate() error {
	if strings.TrimSpace(m.Title) == "" || strings.TrimSpace(m.FileURL) == "" || m.SubjectID == "" || m.TeacherID == "" {
		return ErrInvalidMaterialTitle
	}
	if m.MaterialType == "" {
		m.MaterialType = MaterialTypeDocument
	}
	if m.Status == "" {
		m.Status = MaterialStatusPublished
	}
	return nil
}

// VisibleToLearners reports whether students and parents may see the material at now: a PUBLISHED
// material whose publish time (if any) has come, or a SCHEDULED one whose publish time has come.
// DRAFT is never visible. The repository applies the same rule in SQL (study_material_repo.go).
func (m *StudyMaterial) VisibleToLearners(now time.Time) bool {
	switch m.Status {
	case MaterialStatusPublished:
		return m.PublishAt == nil || !m.PublishAt.After(now)
	case MaterialStatusScheduled:
		return m.PublishAt != nil && !m.PublishAt.After(now)
	default:
		return false
	}
}

// SyllabusSubjectProgress summarizes curriculum completion for a subject
type SyllabusSubjectProgress struct {
	SubjectID            string  `json:"subject_id"`
	SubjectName          string  `json:"subject_name"`
	ClassID              string  `json:"class_id"`
	ClassName            string  `json:"class_name"`
	TotalLessonPlans     int     `json:"total_lesson_plans"`
	CompletedLessonPlans int     `json:"completed_lesson_plans"`
	CompletionPercentage float64 `json:"completion_percentage"`
}

// TeacherDashboard aggregates daily schedule, current/upcoming lessons, and curriculum stats
type TeacherDashboard struct {
	TeacherID            string                    `json:"teacher_id"`
	TeacherName          string                    `json:"teacher_name"`
	Date                 string                    `json:"date"`
	DayOfWeek            DayOfWeek                 `json:"day_of_week"`
	TodayPeriods         []TeacherScheduleSlot     `json:"today_periods"`
	CurrentPeriod        *TeacherScheduleSlot      `json:"current_period,omitempty"`
	NextPeriod           *TeacherScheduleSlot      `json:"next_period,omitempty"`
	TotalTodayClasses    int                       `json:"total_today_classes"`
	TotalLessonPlans     int                       `json:"total_lesson_plans"`
	TotalStudyMaterials  int                       `json:"total_study_materials"`
	SyllabusProgress     []SyllabusSubjectProgress `json:"syllabus_progress"`
	PendingUngradedCount int                       `json:"pending_ungraded_count"`
}
