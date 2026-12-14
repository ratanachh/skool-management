package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

type BatchStudentStatusDTO struct {
	StudentID    string                  `json:"student_id"`
	Status       domain.AttendanceStatus `json:"status"`
	ArrivalTime  string                  `json:"arrival_time,omitempty"`  // e.g. "08:15"
	ExcuseReason string                  `json:"excuse_reason,omitempty"` // e.g. "Medical appointment"
	Remarks      string                  `json:"remarks,omitempty"`
}

type RecordBatchAttendanceDTO struct {
	ClassID        string                `json:"class_id"`
	SectionID      string                `json:"section_id"`
	Date           string                `json:"date"` // YYYY-MM-DD
	AttendanceMode domain.AttendanceMode `json:"attendance_mode"`
	PeriodID       string                `json:"period_id,omitempty"`
	SubjectID      string                `json:"subject_id,omitempty"`
	// Ignored: the recorder is set from the token's staff ID (ADR-004 §5); the field
	// stays one increment for old clients, then goes.
	TakenByTeacherID string                  `json:"taken_by_teacher_id,omitempty"`
	MarkAllPresent   bool                    `json:"mark_all_present,omitempty"`
	Records          []BatchStudentStatusDTO `json:"records"`
}

type BatchAttendanceResult struct {
	ClassID            string  `json:"class_id"`
	SectionID          string  `json:"section_id"`
	Date               string  `json:"date"`
	TotalProcessed     int     `json:"total_processed"`
	PresentCount       int     `json:"present_count"`
	AbsentCount        int     `json:"absent_count"`
	LateCount          int     `json:"late_count"`
	ExcusedCount       int     `json:"excused_count"`
	HalfDayCount       int     `json:"half_day_count"`
	AttendanceRate     float64 `json:"attendance_rate"`
	ParentAlertsQueued int     `json:"parent_alerts_queued"`
}

type AttendanceService struct {
	repo   domain.AttendanceRepository
	txs    AttendanceTxRunner
	outbox OutboxAppender
	scope  *TeacherScopeResolver
}

func NewAttendanceService(repo domain.AttendanceRepository, txs AttendanceTxRunner, outboxStore OutboxAppender) *AttendanceService {
	return &AttendanceService{
		repo:   repo,
		txs:    txs,
		outbox: outboxStore,
	}
}

// UseTeacherScope sets the teacher-scope resolver. Without one, TEACHER writes fail closed.
func (s *AttendanceService) UseTeacherScope(scope *TeacherScopeResolver) *AttendanceService {
	s.scope = scope
	return s
}

// checkPeriodSlot rejects a period whose lesson in the class section on the date is another
// teacher's (ADR-004 §2). It runs before the transaction.
func (s *AttendanceService) checkPeriodSlot(ctx context.Context, scope domain.Scope, schoolID string, dto RecordBatchAttendanceDTO) error {
	// Strict, because the weekday decides the slot: no other spelling PostgreSQL accepts may pass.
	if _, err := time.Parse("2006-01-02", dto.Date); err != nil {
		return domain.ErrInvalidAttendanceDate
	}
	teachers, err := s.scope.PeriodTeachers(ctx, schoolID, dto.PeriodID, dto.ClassID, dto.SectionID, dto.Date)
	if IsPeriodUndecided(err) {
		// IDs only (FU-I2-24 AC7): no names, no pupil data.
		logger.Warn("Refused period attendance: the timetable cannot decide the period",
			zap.String("school_id", schoolID),
			zap.String("staff_id", scope.StaffID()),
			zap.String("period_id", dto.PeriodID),
			zap.String("class_id", dto.ClassID),
			zap.String("section_id", dto.SectionID),
			zap.String("date", dto.Date),
			zap.String("reason", periodUndecidedReason(err)),
		)
		return err
	}
	if err != nil {
		return err
	}
	if !scope.CanTakePeriod(teachers) {
		return domain.ErrOutOfScope
	}
	return nil
}

// RecordBatchAttendance processes homeroom daily or period-wise attendance for a whole class/section.
// A TEACHER may record only for a section they may take attendance for (ADR-004 §2), and only for
// pupils of that section; the recorder is always the caller's staff ID from the token, never the
// body. A period_id must name a period that is free in the section or the caller's own slot, and a
// teacher's PERIOD record is never overwritten by another teacher. The scope is resolved before the
// transaction, and any miss rejects the whole batch.
func (s *AttendanceService) RecordBatchAttendance(ctx context.Context, caller Caller, dto RecordBatchAttendanceDTO) (*BatchAttendanceResult, error) {
	schoolID := caller.SchoolID
	if dto.Date == "" {
		dto.Date = time.Now().Format("2006-01-02")
	}
	if dto.AttendanceMode == "" {
		dto.AttendanceMode = domain.ModeDaily
	}
	dto.AttendanceMode = domain.NormalizeAttendanceMode(dto.AttendanceMode)
	if !domain.IsValidAttendanceMode(dto.AttendanceMode) {
		return nil, domain.ErrInvalidAttendanceMode
	}
	if dto.ClassID == "" || dto.SectionID == "" {
		return nil, domain.ErrInvalidClassOrSection
	}
	if len(dto.Records) == 0 && !dto.MarkAllPresent {
		return nil, domain.ErrEmptyAttendanceBatch
	}
	if dto.AttendanceMode == domain.ModeDaily && dto.PeriodID != "" {
		return nil, domain.ErrDailyWithPeriod
	}

	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, err
	}
	dto.TakenByTeacherID = scope.StaffID()
	if !scope.IsAdmin() {
		if dto.AttendanceMode == domain.ModePeriod && dto.SubjectID == "" {
			return nil, domain.ErrPeriodSubjectRequired
		}
		if !scope.CanTakeAttendance(dto.ClassID, dto.SectionID, dto.AttendanceMode, dto.SubjectID) {
			return nil, domain.ErrOutOfScope
		}
		if dto.PeriodID != "" {
			if err := s.checkPeriodSlot(ctx, scope, schoolID, dto); err != nil {
				return nil, err
			}
		}
		sections, err := s.scope.StudentSections(ctx, schoolID, dto.ClassID)
		if err != nil {
			return nil, err
		}
		for _, entry := range dto.Records {
			if section, ok := sections[entry.StudentID]; !ok || section != dto.SectionID {
				return nil, domain.ErrStudentNotInClass
			}
		}
	}

	var entities []*domain.AttendanceRecord
	var present, absent, late, excused, halfDay int
	var absentStudentIDs, lateStudentIDs []string
	storedStatus := make(map[string]domain.AttendanceStatus, len(dto.Records))
	var studentOrder []string

	for _, entry := range dto.Records {
		status := entry.Status
		if dto.MarkAllPresent && status == "" {
			status = domain.StatusPresent
		}
		if status == "" {
			status = domain.StatusPresent
		}
		if !domain.IsValidAttendanceStatus(status) {
			return nil, fmt.Errorf("invalid status '%s' for student %s: %w", status, entry.StudentID, domain.ErrInvalidAttendanceStatus)
		}

		rec := &domain.AttendanceRecord{
			ID:               uuid.New().String(),
			SchoolID:         schoolID,
			StudentID:        entry.StudentID,
			ClassID:          dto.ClassID,
			SectionID:        dto.SectionID,
			Date:             dto.Date,
			AttendanceMode:   dto.AttendanceMode,
			PeriodID:         dto.PeriodID,
			SubjectID:        dto.SubjectID,
			TakenByTeacherID: dto.TakenByTeacherID,
			Status:           status,
			ArrivalTime:      entry.ArrivalTime,
			ExcuseReason:     entry.ExcuseReason,
			Remarks:          entry.Remarks,
			CreatedAt:        time.Now(),
			UpdatedAt:        time.Now(),
		}

		if err := rec.Validate(); err != nil {
			return nil, err
		}

		entities = append(entities, rec)

		if _, seen := storedStatus[entry.StudentID]; !seen {
			studentOrder = append(studentOrder, entry.StudentID)
		}
		storedStatus[entry.StudentID] = status

		switch status {
		case domain.StatusPresent:
			present++
		case domain.StatusAbsent:
			absent++
		case domain.StatusLate:
			late++
		case domain.StatusExcused:
			excused++
		case domain.StatusHalfDay:
			halfDay++
		}
	}

	// The repository upserts row by row, so a student listed more than once is stored with their
	// last status: the event lists are built from that, never from an earlier entry.
	for _, studentID := range studentOrder {
		switch storedStatus[studentID] {
		case domain.StatusAbsent:
			absentStudentIDs = append(absentStudentIDs, studentID)
		case domain.StatusLate:
			lateStudentIDs = append(lateStudentIDs, studentID)
		}
	}

	recordedAt := time.Now().UTC()
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AttendanceRepository, tx pgx.Tx) error {
		if err := txRepo.UpsertBatchAttendance(ctx, entities); err != nil {
			return err
		}
		return publishAttendanceRecordedEvents(ctx, s.outbox, tx, domain.AttendanceRecordedPayload{
			SchoolID:         schoolID,
			ClassID:          dto.ClassID,
			SectionID:        dto.SectionID,
			Date:             dto.Date,
			AttendanceMode:   domain.AttendanceMode(strings.ToUpper(string(dto.AttendanceMode))),
			PeriodID:         dto.PeriodID,
			TotalProcessed:   len(entities),
			AbsentCount:      len(absentStudentIDs),
			AbsentStudentIDs: absentStudentIDs,
			LateStudentIDs:   lateStudentIDs,
			RecordedAt:       recordedAt,
		})
	})
	if err != nil {
		return nil, err
	}

	// Calculate rate
	total := len(entities)
	rate := 0.0
	if total > 0 {
		effectivePresent := float64(present) + float64(late) + (float64(halfDay) * 0.5)
		rate = (effectivePresent / float64(total)) * 100.0
	}

	// Trigger simulated parent alerts for unexcused absences
	parentAlerts := 0
	if absent > 0 {
		parentAlerts = absent
		logger.Info("Queued automated parent absence alerts",
			zap.String("school_id", schoolID),
			zap.String("class_id", dto.ClassID),
			zap.String("section_id", dto.SectionID),
			zap.Int("absent_count", absent),
		)
	}

	return &BatchAttendanceResult{
		ClassID:            dto.ClassID,
		SectionID:          dto.SectionID,
		Date:               dto.Date,
		TotalProcessed:     total,
		PresentCount:       present,
		AbsentCount:        absent,
		LateCount:          late,
		ExcusedCount:       excused,
		HalfDayCount:       halfDay,
		AttendanceRate:     rate,
		ParentAlertsQueued: parentAlerts,
	}, nil
}

func (s *AttendanceService) ListAttendanceRecords(ctx context.Context, schoolID string, classID string, sectionID string, date string, periodID string) ([]*domain.AttendanceRecord, error) {
	return s.repo.ListAttendanceRecords(ctx, schoolID, classID, sectionID, date, periodID)
}

// GetStudentAttendanceHistory returns the raw day-by-day attendance log for a single student within
// a date range, used by the Student/Parent Portal to render a monthly attendance calendar breakdown.
func (s *AttendanceService) GetStudentAttendanceHistory(ctx context.Context, schoolID string, studentID string, startDate string, endDate string) ([]*domain.AttendanceRecord, error) {
	if studentID == "" {
		return nil, domain.ErrInvalidStudentID
	}
	return s.repo.GetStudentAttendanceHistory(ctx, schoolID, studentID, startDate, endDate)
}

func (s *AttendanceService) GetStudentAttendanceStats(ctx context.Context, schoolID string, studentID string, startDate string, endDate string) (*domain.StudentAttendanceStats, error) {
	if studentID == "" {
		return nil, domain.ErrInvalidStudentID
	}

	history, err := s.repo.GetStudentAttendanceHistory(ctx, schoolID, studentID, startDate, endDate)
	if err != nil {
		return nil, err
	}

	var present, absent, late, excused int
	for _, rec := range history {
		switch rec.Status {
		case domain.StatusPresent:
			present++
		case domain.StatusAbsent:
			absent++
		case domain.StatusLate:
			late++
		case domain.StatusExcused:
			excused++
		}
	}

	total := len(history)
	pct := 0.0
	if total > 0 {
		effectivePresent := float64(present) + float64(late)
		pct = (effectivePresent / float64(total)) * 100.0
	}

	isHighRisk := total >= 5 && pct < 75.0

	return &domain.StudentAttendanceStats{
		StudentID:            studentID,
		TotalDaysRecorded:    total,
		PresentDays:          present,
		AbsentDays:           absent,
		LateDays:             late,
		ExcusedDays:          excused,
		AttendancePercentage: pct,
		IsHighRisk:           isHighRisk,
	}, nil
}

// GetSchoolAttendanceSummary returns a school's attendance for date (YYYY-MM-DD), per section and in
// total. The caller names the date because "today" depends on the school's timezone.
func (s *AttendanceService) GetSchoolAttendanceSummary(ctx context.Context, schoolID string, date string) (*domain.SchoolAttendanceSummary, error) {
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return nil, domain.ErrInvalidAttendanceDate
	}
	sections, err := s.repo.ListSectionAttendanceSummaries(ctx, schoolID, date)
	if err != nil {
		return nil, err
	}

	summary := &domain.SchoolAttendanceSummary{
		Date:     date,
		Total:    domain.AttendanceSummary{SchoolID: schoolID, Date: date},
		Sections: sections,
	}
	for _, section := range sections {
		summary.Total.TotalStudents += section.TotalStudents
		summary.Total.PresentCount += section.PresentCount
		summary.Total.AbsentCount += section.AbsentCount
		summary.Total.LateCount += section.LateCount
		summary.Total.ExcusedCount += section.ExcusedCount
		summary.Total.HalfDayCount += section.HalfDayCount
	}
	summary.Total.CalculatePercentage()
	return summary, nil
}

func (s *AttendanceService) GetSectionAttendanceSummary(ctx context.Context, schoolID string, classID string, sectionID string, date string) (*domain.AttendanceSummary, error) {
	if date == "" {
		date = time.Now().Format("2006-01-02")
	}
	return s.repo.GetSectionAttendanceSummary(ctx, schoolID, classID, sectionID, date)
}

func (s *AttendanceService) GetLowAttendanceAlerts(ctx context.Context, schoolID string, classID string, sectionID string, threshold float64) ([]*domain.LowAttendanceAlert, error) {
	if threshold <= 0 {
		threshold = 75.0
	}
	return s.repo.GetLowAttendanceStudents(ctx, schoolID, classID, sectionID, threshold)
}

const maxEventBatchIDs = 2000

// publishAttendanceRecordedEvents splits absent and late student IDs across multiple events when
// their combined count exceeds maxEventBatchIDs so each message stays well under NATS's 1 MB limit.
func publishAttendanceRecordedEvents(ctx context.Context, outboxStore OutboxAppender, tx pgx.Tx, base domain.AttendanceRecordedPayload) error {
	absent := base.AbsentStudentIDs
	late := base.LateStudentIDs
	if len(absent)+len(late) <= maxEventBatchIDs {
		return publishAssessmentEvent(ctx, outboxStore, tx, domain.EventAttendanceRecorded, base.SchoolID, base)
	}
	for len(absent) > 0 || len(late) > 0 {
		chunk := base
		remaining := maxEventBatchIDs

		takeAbsent := min(len(absent), remaining)
		chunk.AbsentStudentIDs = absent[:takeAbsent]
		absent = absent[takeAbsent:]
		remaining -= takeAbsent

		takeLate := min(len(late), remaining)
		chunk.LateStudentIDs = late[:takeLate]
		late = late[takeLate:]

		if err := publishAssessmentEvent(ctx, outboxStore, tx, domain.EventAttendanceRecorded, base.SchoolID, chunk); err != nil {
			return err
		}
	}
	return nil
}
