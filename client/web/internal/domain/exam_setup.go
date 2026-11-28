package domain

// Exam setup types for the school admin exam pages (INC2-07). They mirror the assessment-service
// JSON of GET/POST /api/v1/exams, /exams/:id/schedules and /exams/grading-scales.

// Exam statuses the assessment service reports.
const (
	ExamStatusScheduled = "SCHEDULED"
	ExamStatusPublished = "PUBLISHED"
)

// ExamNameMaxLength is the longest exam name the assessment service stores (exams.name VARCHAR(150)).
const ExamNameMaxLength = 150

// ExamTypes are the exam types the backend accepts, in the order the form offers them.
var ExamTypes = []string{"MID_TERM", "FINAL", "QUIZ", "UNIT_TEST"}

// Exam is one examination of a school.
type Exam struct {
	ID             string `json:"id"`
	AcademicYearID string `json:"academic_year_id"`
	TermID         string `json:"term_id,omitempty"`
	Name           string `json:"name"`
	ExamType       string `json:"exam_type"`
	StartDate      string `json:"start_date"` // YYYY-MM-DD
	EndDate        string `json:"end_date"`   // YYYY-MM-DD
	GradingScaleID string `json:"grading_scale_id,omitempty"`
	Status         string `json:"status"`
}

// IsPublished reports whether the exam's results are out, after which setup is read-only.
func (e Exam) IsPublished() bool { return e.Status == ExamStatusPublished }

// SaveExamRequest is the body of POST /exams and PUT /exams/:id. It has no status field: the
// status is never changed through setup (INC2-07 AC4).
type SaveExamRequest struct {
	AcademicYearID string `json:"academic_year_id,omitempty"`
	TermID         string `json:"term_id,omitempty"`
	Name           string `json:"name,omitempty"`
	ExamType       string `json:"exam_type,omitempty"`
	StartDate      string `json:"start_date,omitempty"`
	EndDate        string `json:"end_date,omitempty"`
	GradingScaleID string `json:"grading_scale_id,omitempty"`
}

// ExamSchedule is one (class, subject) paper of an exam. It is always the whole class: exam
// schedules have no section (F-I2-2).
type ExamSchedule struct {
	ID          string  `json:"id"`
	ExamID      string  `json:"exam_id"`
	ClassID     string  `json:"class_id"`
	ClassName   string  `json:"class_name,omitempty"`
	SubjectID   string  `json:"subject_id"`
	SubjectName string  `json:"subject_name,omitempty"`
	ExamDate    string  `json:"exam_date"` // YYYY-MM-DD
	MaxMarks    float64 `json:"max_marks"`
}

// CreateExamScheduleRequest is the body of POST /exams/:id/schedules.
type CreateExamScheduleRequest struct {
	ClassID   string  `json:"class_id"`
	SubjectID string  `json:"subject_id"`
	ExamDate  string  `json:"exam_date"`
	StartTime string  `json:"start_time"`
	EndTime   string  `json:"end_time"`
	MaxMarks  float64 `json:"max_marks"`
}

// GradeRule is one band of a grading scale.
type GradeRule struct {
	MinScore    float64 `json:"min_score"`
	MaxScore    float64 `json:"max_score"`
	Grade       string  `json:"grade"`
	GPAPoint    float64 `json:"gpa_point"`
	Description string  `json:"description,omitempty"`
}

// GradingScale is a school's grading scheme.
type GradingScale struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	ScaleType   string      `json:"scale_type"`
	Description string      `json:"description,omitempty"`
	Rules       []GradeRule `json:"rules"`
	IsDefault   bool        `json:"is_default"`
}

// CreateGradingScaleRequest is the body of POST /exams/grading-scales.
type CreateGradingScaleRequest struct {
	Name      string      `json:"name"`
	ScaleType string      `json:"scale_type"`
	Rules     []GradeRule `json:"rules"`
	IsDefault bool        `json:"is_default"`
}
