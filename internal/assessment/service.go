package assessment

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/ratanachh/skool-management/pkg/config"
)

type AttendanceRecord struct {
	ID        string    `json:"id"`
	SchoolID  string    `json:"school_id"`
	StudentID string    `json:"student_id"`
	ClassID   string    `json:"class_id"`
	SectionID string    `json:"section_id"`
	Date      string    `json:"date"` // YYYY-MM-DD
	Status    string    `json:"status"` // PRESENT, ABSENT, LATE, EXCUSED
	Remarks   string    `json:"remarks,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type BatchAttendanceDTO struct {
	SchoolID  string            `json:"school_id"`
	ClassID   string            `json:"class_id"`
	SectionID string            `json:"section_id"`
	Date      string            `json:"date"`
	Records   []StudentStatusDTO `json:"records"`
}

type StudentStatusDTO struct {
	StudentID string `json:"student_id"`
	Status    string `json:"status"`
	Remarks   string `json:"remarks"`
}

type Assignment struct {
	ID          string    `json:"id"`
	SchoolID    string    `json:"school_id"`
	ClassID     string    `json:"class_id"`
	SectionID   string    `json:"section_id"`
	SubjectID   string    `json:"subject_id"`
	TeacherID   string    `json:"teacher_id"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	DueDate     string    `json:"due_date"`
	MaxMarks    int       `json:"max_marks"`
	CreatedAt   time.Time `json:"created_at"`
}

type ExamGrade struct {
	StudentID     string  `json:"student_id"`
	SubjectName   string  `json:"subject_name"`
	Score         float64 `json:"score"`
	MaxScore      float64 `json:"max_score"`
	GradeLetter   string  `json:"grade_letter"`
}

type AssessmentService struct {
	cfg         *config.Config
	attendance  map[string]*AttendanceRecord
	assignments map[string]*Assignment
}

func NewAssessmentService(cfg *config.Config) *AssessmentService {
	s := &AssessmentService{
		cfg:         cfg,
		attendance:  make(map[string]*AttendanceRecord),
		assignments: make(map[string]*Assignment),
	}

	// Seed Sample Assignment
	s.assignments["asgn-1"] = &Assignment{
		ID:          "asgn-1",
		SchoolID:    "tenant-greenwood-uuid-001",
		ClassID:     "cls-g10",
		SectionID:   "sec-10a",
		SubjectID:   "subj-math",
		TeacherID:   "staff-sarah",
		Title:       "Quadratic Equations & Problem Set #4",
		Description: "Complete exercises 1 to 15 from Chapter 4 of the textbook.",
		DueDate:     "2026-08-25",
		MaxMarks:    100,
		CreatedAt:   time.Now(),
	}

	return s
}

// MarkBatchAttendance records attendance for an entire classroom section with high-throughput in-memory speed
func (s *AssessmentService) MarkBatchAttendance(ctx context.Context, dto BatchAttendanceDTO) (int, error) {
	if dto.Date == "" {
		dto.Date = time.Now().Format("2006-01-02")
	}

	absentCount := 0
	for _, entry := range dto.Records {
		key := fmt.Sprintf("%s-%s-%s", dto.SchoolID, entry.StudentID, dto.Date)
		s.attendance[key] = &AttendanceRecord{
			ID:        uuid.New().String(),
			SchoolID:  dto.SchoolID,
			StudentID: entry.StudentID,
			ClassID:   dto.ClassID,
			SectionID: dto.SectionID,
			Date:      dto.Date,
			Status:    entry.Status,
			Remarks:   entry.Remarks,
			CreatedAt: time.Now(),
		}
		if entry.Status == "ABSENT" {
			absentCount++
		}
	}

	return absentCount, nil
}

func (s *AssessmentService) GetAttendanceByDate(ctx context.Context, schoolID, sectionID, date string) ([]*AttendanceRecord, error) {
	var records []*AttendanceRecord
	for _, rec := range s.attendance {
		if rec.SchoolID == schoolID && rec.SectionID == sectionID && rec.Date == date {
			records = append(records, rec)
		}
	}
	return records, nil
}

func (s *AssessmentService) CreateAssignment(ctx context.Context, asgn Assignment) (*Assignment, error) {
	asgn.ID = uuid.New().String()
	asgn.CreatedAt = time.Now()
	s.assignments[asgn.ID] = &asgn
	return &asgn, nil
}

func (s *AssessmentService) ListAssignments(ctx context.Context, schoolID, sectionID string) ([]*Assignment, error) {
	var list []*Assignment
	for _, as := range s.assignments {
		if as.SchoolID == schoolID && (sectionID == "" || as.SectionID == sectionID) {
			list = append(list, as)
		}
	}
	return list, nil
}
