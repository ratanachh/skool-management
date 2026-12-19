package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
	// The school's zone is loaded by name; the binary must not depend on the host's zoneinfo.
	_ "time/tzdata"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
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
	repo     domain.AttendanceRepository
	txs      AttendanceTxRunner
	outbox   OutboxAppender
	scope    *TeacherScopeResolver
	calendar *AttendanceCalendar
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

// UseCalendar sets the school calendar that decides "today" and the date window.
// cmd/assessment-service always sets one; without one (unit tests of other rules) dates are not
// limited and "today" is the server's.
func (s *AttendanceService) UseCalendar(calendar *AttendanceCalendar) *AttendanceService {
	s.calendar = calendar
	return s
}

// today is the school's local date, YYYY-MM-DD.
func (s *AttendanceService) today(ctx context.Context, schoolID string) string {
	if s.calendar == nil {
		return time.Now().Format("2006-01-02")
	}
	return s.calendar.Today(ctx, schoolID)
}

// checkDate applies the date window for the caller's role, when a calendar is set, and returns the
// window (empty without a calendar).
func (s *AttendanceService) checkDate(ctx context.Context, caller Caller, date string) (DateWindow, error) {
	if s.calendar == nil {
		return DateWindow{}, nil
	}
	return s.calendar.CheckDate(ctx, caller.SchoolID, caller.Role, date)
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
		dto.Date = s.today(ctx, schoolID)
	}
	if dto.AttendanceMode == "" {
		dto.AttendanceMode = domain.ModeDaily
	}
	dto.AttendanceMode = domain.NormalizeAttendanceMode(dto.AttendanceMode)
	if !domain.IsValidAttendanceMode(dto.AttendanceMode) {
		return nil, domain.ErrInvalidAttendanceMode
	}
	// section_id "" is a class with no sections (contract I2-C3); checked against the class below.
	if dto.ClassID == "" {
		return nil, domain.ErrInvalidClassOrSection
	}
	if len(dto.Records) == 0 && !dto.MarkAllPresent {
		return nil, domain.ErrEmptyAttendanceBatch
	}
	if dto.AttendanceMode == domain.ModeDaily && dto.PeriodID != "" {
		return nil, domain.ErrDailyWithPeriod
	}
	if _, err := s.checkDate(ctx, caller, dto.Date); err != nil {
		return nil, err
	}

	// A scope failure is domain.ErrScopeUnavailable (503), never an allow.
	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, err
	}
	dto.TakenByTeacherID = scope.StaffID()
	if dto.SectionID == "" {
		// Only a class with no sections may be recorded without one (contract I2-C3).
		sections, err := s.scope.StudentSections(ctx, schoolID, dto.ClassID)
		if err != nil {
			return nil, err
		}
		if classHasSections(sections) {
			return nil, domain.ErrSectionRequired
		}
	}
	if !scope.IsAdmin() {
		if dto.AttendanceMode == domain.ModePeriod && dto.SubjectID == "" {
			return nil, domain.ErrPeriodSubjectRequired
		}
		if !scope.CanTakeAttendance(dto.ClassID, dto.SectionID, dto.AttendanceMode, dto.SubjectID) {
			return nil, domain.ErrOutOfScope
		}
		if dto.AttendanceMode == domain.ModePeriod {
			// A teacher's period record is always checked against the slot, so it needs its period.
			if dto.PeriodID == "" {
				return nil, domain.ErrPeriodIDRequired
			}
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

// ListAttendanceRecords returns the records the caller may read (domain.Scope.CanReadAttendance).
// A teacher who names a class they hold no grant in, or a section they may not read, gets
// domain.ErrClassNotFound.
func (s *AttendanceService) ListAttendanceRecords(ctx context.Context, caller Caller, classID string, sectionID string, date string, periodID string) ([]*domain.AttendanceRecord, error) {
	// A scope failure is domain.ErrScopeUnavailable (503), never an allow.
	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, err
	}
	if !scope.IsAdmin() && ((classID != "" && !scope.CanSeeClass(classID)) || (sectionID != "" && !scope.CanSeeSection(classID, sectionID))) {
		return nil, domain.ErrClassNotFound
	}
	records, err := s.repo.ListAttendanceRecords(ctx, caller.SchoolID, classID, sectionID, date, periodID)
	if err != nil {
		return nil, fmt.Errorf("list attendance records: %w", err)
	}
	if scope.IsAdmin() {
		return records, nil
	}
	return readableRecords(scope, records), nil
}

// readableRecords keeps the records the scope may read.
func readableRecords(scope domain.Scope, records []*domain.AttendanceRecord) []*domain.AttendanceRecord {
	out := make([]*domain.AttendanceRecord, 0, len(records))
	for _, rec := range records {
		if scope.CanReadAttendance(rec.ClassID, rec.SectionID, rec.AttendanceMode, rec.SubjectID) {
			out = append(out, rec)
		}
	}
	return out
}

// GetStudentAttendanceHistory returns the raw day-by-day attendance log for a single student within
// a date range, used by the Student/Parent Portal to render a monthly attendance calendar breakdown.
func (s *AttendanceService) GetStudentAttendanceHistory(ctx context.Context, schoolID string, studentID string, startDate string, endDate string) ([]*domain.AttendanceRecord, error) {
	if studentID == "" {
		return nil, domain.ErrInvalidStudentID
	}
	return s.repo.GetStudentAttendanceHistory(ctx, schoolID, studentID, startDate, endDate)
}

// GetStudentAttendanceStats returns a pupil's attendance statistics from the records the caller may
// read. A teacher who may read none of the pupil's records gets domain.ErrStudentNotFound.
func (s *AttendanceService) GetStudentAttendanceStats(ctx context.Context, caller Caller, studentID string, startDate string, endDate string) (*domain.StudentAttendanceStats, error) {
	if studentID == "" {
		return nil, domain.ErrInvalidStudentID
	}
	// A scope failure is domain.ErrScopeUnavailable (503), never an allow.
	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, err
	}
	history, err := s.repo.GetStudentAttendanceHistory(ctx, caller.SchoolID, studentID, startDate, endDate)
	if err != nil {
		return nil, fmt.Errorf("student attendance history: %w", err)
	}
	if !scope.IsAdmin() {
		history = readableRecords(scope, history)
		if len(history) == 0 {
			return nil, domain.ErrStudentNotFound
		}
	}
	return attendanceStats(studentID, history), nil
}

// studentAttendanceStats is the portal's read: PortalService has already applied its own-child and
// self rules, so every record of the pupil counts.
func (s *AttendanceService) studentAttendanceStats(ctx context.Context, schoolID string, studentID string, startDate string, endDate string) (*domain.StudentAttendanceStats, error) {
	if studentID == "" {
		return nil, domain.ErrInvalidStudentID
	}
	history, err := s.repo.GetStudentAttendanceHistory(ctx, schoolID, studentID, startDate, endDate)
	if err != nil {
		return nil, err
	}
	return attendanceStats(studentID, history), nil
}

// attendanceStats counts a pupil's records.
func attendanceStats(studentID string, history []*domain.AttendanceRecord) *domain.StudentAttendanceStats {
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
	}
}

// GetSchoolAttendanceSummary returns a school's attendance for date (YYYY-MM-DD), per section and in
// total. The caller names the date because "today" depends on the school's timezone. A teacher sees
// only the sections they may read (domain.Scope.CanSeeSection), and the total of those.
func (s *AttendanceService) GetSchoolAttendanceSummary(ctx context.Context, caller Caller, date string) (*domain.SchoolAttendanceSummary, error) {
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return nil, domain.ErrInvalidAttendanceDate
	}
	// A scope failure is domain.ErrScopeUnavailable (503), never an allow.
	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, err
	}
	var sections []*domain.AttendanceSummary
	if scope.IsAdmin() {
		sections, err = s.repo.ListSectionAttendanceSummaries(ctx, caller.SchoolID, date)
		if err != nil {
			return nil, fmt.Errorf("section attendance summaries: %w", err)
		}
	}
	if !scope.IsAdmin() {
		// A teacher's sections count only the records they may read, so they are built here.
		records, err := s.readableAttendance(ctx, scope, caller.SchoolID, "", "", date)
		if err != nil {
			return nil, err
		}
		visible := make([]*domain.AttendanceSummary, 0)
		for _, section := range daySectionSummaries(caller.SchoolID, date, records) {
			if scope.CanSeeSection(section.ClassID, section.SectionID) {
				visible = append(visible, section)
			}
		}
		sections = visible
	}

	summary := &domain.SchoolAttendanceSummary{
		Date:     date,
		Total:    domain.AttendanceSummary{SchoolID: caller.SchoolID, Date: date},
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

// GetSectionAttendanceSummary returns one class section's attendance for date (default today). A
// teacher who may not read the section gets domain.ErrClassNotFound.
func (s *AttendanceService) GetSectionAttendanceSummary(ctx context.Context, caller Caller, classID string, sectionID string, date string) (*domain.AttendanceSummary, error) {
	// A scope failure is domain.ErrScopeUnavailable (503), never an allow.
	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, err
	}
	if !scope.CanSeeSection(classID, sectionID) {
		return nil, domain.ErrClassNotFound
	}
	if date == "" {
		date = time.Now().Format("2006-01-02")
	}
	if scope.IsAdmin() {
		return s.repo.GetSectionAttendanceSummary(ctx, caller.SchoolID, classID, sectionID, date)
	}
	records, err := s.readableAttendance(ctx, scope, caller.SchoolID, classID, sectionID, date)
	if err != nil {
		return nil, err
	}
	return sectionSummary(caller.SchoolID, classID, sectionID, date, records), nil
}

// GetLowAttendanceAlerts lists pupils under threshold percent attendance in the sections the caller
// may read. A teacher who names a class or section they may not read gets domain.ErrClassNotFound.
func (s *AttendanceService) GetLowAttendanceAlerts(ctx context.Context, caller Caller, classID string, sectionID string, threshold float64) ([]*domain.LowAttendanceAlert, error) {
	if threshold <= 0 {
		threshold = 75.0
	}
	// A scope failure is domain.ErrScopeUnavailable (503), never an allow.
	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, err
	}
	if !scope.IsAdmin() && ((classID != "" && !scope.CanSeeClass(classID)) || (sectionID != "" && !scope.CanSeeSection(classID, sectionID))) {
		return nil, domain.ErrClassNotFound
	}
	if scope.IsAdmin() {
		alerts, err := s.repo.GetLowAttendanceStudents(ctx, caller.SchoolID, classID, sectionID, threshold)
		if err != nil {
			return nil, fmt.Errorf("low attendance students: %w", err)
		}
		return alerts, nil
	}
	// A teacher's alerts count only the records they may read, so they are built here.
	records, err := s.readableAttendance(ctx, scope, caller.SchoolID, classID, sectionID, "")
	if err != nil {
		return nil, err
	}
	alerts := lowAttendanceAlerts(records, threshold)
	out := make([]*domain.LowAttendanceAlert, 0, len(alerts))
	for _, alert := range alerts {
		if scope.CanSeeSection(alert.ClassID, alert.SectionID) {
			out = append(out, alert)
		}
	}
	return out, nil
}

// readableAttendance returns the records of the class section (any when "") on date (any when "")
// that a non-admin scope may read. With no class it reads only the classes the scope holds a grant
// in: records of other classes are never readable.
func (s *AttendanceService) readableAttendance(ctx context.Context, scope domain.Scope, schoolID string, classID string, sectionID string, date string) ([]*domain.AttendanceRecord, error) {
	classIDs := []string{classID}
	if classID == "" {
		classIDs = scope.ClassIDs()
	}
	var records []*domain.AttendanceRecord
	for _, id := range classIDs {
		list, err := s.repo.ListAttendanceRecords(ctx, schoolID, id, sectionID, date, "")
		if err != nil {
			return nil, fmt.Errorf("list attendance records: %w", err)
		}
		records = append(records, readableRecords(scope, list)...)
	}
	return records, nil
}

// countStatus adds one record's status to the summary's counts.
func countStatus(summary *domain.AttendanceSummary, status domain.AttendanceStatus) {
	summary.TotalStudents++
	switch status {
	case domain.StatusPresent:
		summary.PresentCount++
	case domain.StatusAbsent:
		summary.AbsentCount++
	case domain.StatusLate:
		summary.LateCount++
	case domain.StatusExcused:
		summary.ExcusedCount++
	case domain.StatusHalfDay:
		summary.HalfDayCount++
	}
}

// sectionSummary counts every given record, as the repository's section summary counts every
// record of the section that day.
func sectionSummary(schoolID string, classID string, sectionID string, date string, records []*domain.AttendanceRecord) *domain.AttendanceSummary {
	summary := &domain.AttendanceSummary{SchoolID: schoolID, ClassID: classID, SectionID: sectionID, Date: date}
	for _, rec := range records {
		countStatus(summary, rec.Status)
	}
	summary.CalculatePercentage()
	return summary
}

// daySectionSummaries summarises one day's records per section, counting each pupil once: their
// DAILY record if there is one, otherwise their earliest PERIOD record (the repository's
// ListSectionAttendanceSummaries rule). Sections are ordered by class, then section.
func daySectionSummaries(schoolID string, date string, records []*domain.AttendanceRecord) []*domain.AttendanceSummary {
	type pupilKey struct{ classID, sectionID, studentID string }
	chosen := make(map[pupilKey]*domain.AttendanceRecord)
	var order []pupilKey
	for _, rec := range records {
		key := pupilKey{rec.ClassID, rec.SectionID, rec.StudentID}
		cur, ok := chosen[key]
		if !ok {
			chosen[key] = rec
			order = append(order, key)
			continue
		}
		if dayRecordFirst(rec, cur) {
			chosen[key] = rec
		}
	}
	type sectionKey struct{ classID, sectionID string }
	bySection := make(map[sectionKey]*domain.AttendanceSummary)
	var sections []*domain.AttendanceSummary
	for _, key := range order {
		sk := sectionKey{key.classID, key.sectionID}
		summary, ok := bySection[sk]
		if !ok {
			summary = &domain.AttendanceSummary{SchoolID: schoolID, ClassID: key.classID, SectionID: key.sectionID, Date: date}
			bySection[sk] = summary
			sections = append(sections, summary)
		}
		countStatus(summary, chosen[key].Status)
	}
	for _, summary := range sections {
		summary.CalculatePercentage()
	}
	sort.Slice(sections, func(i, j int) bool {
		if sections[i].ClassID != sections[j].ClassID {
			return sections[i].ClassID < sections[j].ClassID
		}
		return sections[i].SectionID < sections[j].SectionID
	})
	return sections
}

// dayRecordFirst reports whether a counts for its pupil's day before b: a DAILY record first, then
// the earliest created, then the lower ID.
func dayRecordFirst(a *domain.AttendanceRecord, b *domain.AttendanceRecord) bool {
	aDaily, bDaily := a.AttendanceMode == domain.ModeDaily, b.AttendanceMode == domain.ModeDaily
	if aDaily != bDaily {
		return aDaily
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	return a.ID < b.ID
}

// lowAttendanceAlerts groups the records per pupil and section and lists the pupils whose share of
// PRESENT or LATE records is under threshold percent, lowest first (the repository's
// GetLowAttendanceStudents rule).
func lowAttendanceAlerts(records []*domain.AttendanceRecord, threshold float64) []*domain.LowAttendanceAlert {
	type pupilKey struct{ studentID, classID, sectionID string }
	type tally struct{ total, absent, present int }
	tallies := make(map[pupilKey]*tally)
	var order []pupilKey
	for _, rec := range records {
		key := pupilKey{rec.StudentID, rec.ClassID, rec.SectionID}
		t, ok := tallies[key]
		if !ok {
			t = &tally{}
			tallies[key] = t
			order = append(order, key)
		}
		t.total++
		switch rec.Status {
		case domain.StatusAbsent:
			t.absent++
		case domain.StatusPresent, domain.StatusLate:
			t.present++
		}
	}
	alerts := make([]*domain.LowAttendanceAlert, 0)
	for _, key := range order {
		t := tallies[key]
		pct := float64(t.present) / float64(t.total) * 100
		if pct >= threshold {
			continue
		}
		alert := &domain.LowAttendanceAlert{
			StudentID:            key.studentID,
			ClassID:              key.classID,
			SectionID:            key.sectionID,
			AttendancePercentage: math.Round(pct*100) / 100,
			AbsentDays:           t.absent,
			TotalDays:            t.total,
			AlertLevel:           "WARNING",
		}
		if alert.AttendancePercentage < 75.0 {
			alert.AlertLevel = "CRITICAL"
		}
		alerts = append(alerts, alert)
	}
	sort.SliceStable(alerts, func(i, j int) bool {
		return alerts[i].AttendancePercentage < alerts[j].AttendancePercentage
	})
	return alerts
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

// classHasSections reports whether any pupil of the class is in a section.
func classHasSections(sections map[string]string) bool {
	for _, section := range sections {
		if section != "" {
			return true
		}
	}
	return false
}

// -------------------------------------------------------------
// School calendar: "today" and the date window
// -------------------------------------------------------------

// RegionalSource reads the time zone a school saved (pkg/tenantclient.Client).
type RegionalSource interface {
	GetRegional(ctx context.Context, tenantID string) (*tenantclient.Regional, error)
}

// AcademicYearSource reads a school's current academic year (pkg/academicclient.Client).
type AcademicYearSource interface {
	CurrentYear(ctx context.Context, schoolID string) (*academicclient.CurrentYear, error)
}

// FallbackSchoolZone is the zone used when a school saved none, saved one that does not load, or
// tenant-service cannot answer: never UTC.
const FallbackSchoolZone = "Asia/Phnom_Penh"

// schoolZoneTTL bounds how long a school's zone is cached: display/business data, not authorisation.
const schoolZoneTTL = 5 * time.Minute

type cachedZone struct {
	location *time.Location
	expires  time.Time
}

// AttendanceCalendar decides a school's "today" in the zone it saved and the dates each role may
// record attendance for.
type AttendanceCalendar struct {
	regional RegionalSource
	years    AcademicYearSource
	now      func() time.Time
	timeout  time.Duration
	fallback *time.Location

	mu    sync.Mutex
	zones map[string]cachedZone
}

// NewAttendanceCalendar builds the calendar. A nil regional source uses the fallback zone; a nil year
// source refuses every SCHOOL_ADMIN date (503), as an unreachable academic-service does.
func NewAttendanceCalendar(regional RegionalSource, years AcademicYearSource) *AttendanceCalendar {
	fallback, err := time.LoadLocation(FallbackSchoolZone)
	if err != nil {
		// Embedded by time/tzdata, so this cannot fail; keep a fixed UTC+7 rather than UTC regardless.
		fallback = time.FixedZone(FallbackSchoolZone, 7*60*60)
	}
	return &AttendanceCalendar{
		regional: regional,
		years:    years,
		now:      time.Now,
		timeout:  ScopeLookupTimeout,
		fallback: fallback,
		zones:    map[string]cachedZone{},
	}
}

// WithClock returns the calendar with another clock (tests).
func (c *AttendanceCalendar) WithClock(now func() time.Time) *AttendanceCalendar {
	c.now = now
	return c
}

// schoolLocation returns the school's saved zone, cached for schoolZoneTTL. A failed lookup, no saved
// zone or one that does not load gives the fallback, logged once per school per cache period; it never
// fails the request (it is not a security check).
func (c *AttendanceCalendar) schoolLocation(ctx context.Context, schoolID string) *time.Location {
	now := c.now()
	c.mu.Lock()
	if cached, ok := c.zones[schoolID]; ok && now.Before(cached.expires) {
		c.mu.Unlock()
		return cached.location
	}
	c.mu.Unlock()

	location, reason := c.lookupZone(ctx, schoolID)
	if reason != "" {
		logger.Warn("Using the fallback school time zone",
			zap.String("school_id", schoolID),
			zap.String("zone", FallbackSchoolZone),
			zap.String("reason", reason),
		)
	}
	c.mu.Lock()
	c.zones[schoolID] = cachedZone{location: location, expires: now.Add(schoolZoneTTL)}
	c.mu.Unlock()
	return location
}

// lookupZone asks tenant-service; reason says why the fallback was used, "" when it was not.
func (c *AttendanceCalendar) lookupZone(ctx context.Context, schoolID string) (*time.Location, string) {
	if c.regional == nil {
		return c.fallback, "no tenant client"
	}
	lookupCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	regional, err := c.regional.GetRegional(lookupCtx, schoolID)
	if err != nil || regional == nil {
		return c.fallback, "tenant lookup failed"
	}
	if regional.Timezone == "" {
		return c.fallback, "no saved zone"
	}
	location, err := time.LoadLocation(regional.Timezone)
	if err != nil || regional.Timezone == "Local" {
		return c.fallback, "saved zone does not load"
	}
	return location, ""
}

// Today is the school's local date, YYYY-MM-DD.
func (c *AttendanceCalendar) Today(ctx context.Context, schoolID string) string {
	return c.now().In(c.schoolLocation(ctx, schoolID)).Format("2006-01-02")
}

// DateWindow is the range of dates (YYYY-MM-DD, inclusive) a caller may record attendance for.
type DateWindow struct {
	Min string
	Max string
}

// Window returns role's date window in schoolID: a TEACHER today - 7 .. today; a
// SCHOOL_ADMIN the current academic year up to today. Any other role has none (ErrOutOfScope). A
// school with no current year is ErrNoCurrentAcademicYear (400); a year that cannot be read is
// ErrAcademicYearUnavailable (503).
func (c *AttendanceCalendar) Window(ctx context.Context, schoolID string, role rbac.Role) (DateWindow, error) {
	todayText := c.Today(ctx, schoolID)
	today, err := time.Parse("2006-01-02", todayText)
	if err != nil {
		return DateWindow{}, fmt.Errorf("school date: %w", err)
	}
	switch role {
	case rbac.RoleTeacher:
		return DateWindow{Min: today.AddDate(0, 0, -domain.TeacherAttendanceWindowDays).Format("2006-01-02"), Max: todayText}, nil
	case rbac.RoleSchoolAdmin:
		year, err := c.currentYear(ctx, schoolID)
		if err != nil {
			return DateWindow{}, err
		}
		window := DateWindow{Min: year.StartDate, Max: todayText}
		// YYYY-MM-DD strings compare in date order.
		if year.EndDate < window.Max {
			window.Max = year.EndDate
		}
		return window, nil
	default:
		// Other roles never reach attendance (route guards); give them nothing.
		return DateWindow{}, domain.ErrOutOfScope
	}
}

// CheckDate applies role's window to date (YYYY-MM-DD) and returns the window: no future date for
// anyone (ErrAttendanceFutureDate); before a TEACHER's window ErrAttendanceTooOld; outside a
// SCHOOL_ADMIN's current year ErrAttendanceOutsideYear.
func (c *AttendanceCalendar) CheckDate(ctx context.Context, schoolID string, role rbac.Role, date string) (DateWindow, error) {
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return DateWindow{}, domain.ErrInvalidAttendanceDate
	}
	if date > c.Today(ctx, schoolID) {
		return DateWindow{}, domain.ErrAttendanceFutureDate
	}
	window, err := c.Window(ctx, schoolID, role)
	if err != nil {
		return DateWindow{}, err
	}
	if date < window.Min || date > window.Max {
		if role == rbac.RoleTeacher {
			return DateWindow{}, domain.ErrAttendanceTooOld
		}
		return DateWindow{}, domain.ErrAttendanceOutsideYear
	}
	return window, nil
}

func (c *AttendanceCalendar) currentYear(ctx context.Context, schoolID string) (*academicclient.CurrentYear, error) {
	if c.years == nil {
		return nil, fmt.Errorf("%w: academic year source is not configured", domain.ErrAcademicYearUnavailable)
	}
	lookupCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	year, err := c.years.CurrentYear(lookupCtx, schoolID)
	if errors.Is(err, academicclient.ErrNoCurrentYear) {
		return nil, domain.ErrNoCurrentAcademicYear
	}
	if err != nil || year == nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrAcademicYearUnavailable, err)
	}
	return year, nil
}

// -------------------------------------------------------------
// Roster read (GET /attendance/roster)
// -------------------------------------------------------------

// RosterQuery names one register. SectionID "" is a class with no sections (the handler refuses a
// missing section_id parameter). Date "" is the school's today.
type RosterQuery struct {
	ClassID   string
	SectionID string
	Date      string
	Mode      domain.AttendanceMode
	PeriodID  string
	SubjectID string
}

// RosterStudent is one pupil of the roster: allow-listed fields only.
type RosterStudent struct {
	StudentID   string                  `json:"student_id"`
	DisplayName string                  `json:"display_name"`
	RollNumber  string                  `json:"roll_number"`
	Status      domain.AttendanceStatus `json:"status"`
}

// Roster is a section's active pupils with the saved status of the register, PRESENT when unsaved.
type Roster struct {
	ClassID      string                `json:"class_id"`
	SectionID    string                `json:"section_id"`
	Date         string                `json:"date"`
	Mode         domain.AttendanceMode `json:"mode"`
	PeriodID     string                `json:"period_id"`
	AlreadySaved bool                  `json:"already_saved"`
	// MinDate and MaxDate are the caller's date window, for the page's date picker.
	MinDate  string          `json:"min_date"`
	MaxDate  string          `json:"max_date"`
	Students []RosterStudent `json:"students"`
}

// GetRoster returns the register the grid edits. It applies the batch's rules before reading: the
// date window, the caller's scope (TEACHER: the section and mode, and a period not of another
// teacher), 404 for a class or section with no pupils in the school, 400 for "" on a class that has
// sections. Pupils are the section's active ones (attendsSchool), ordered by roll number then name.
func (s *AttendanceService) GetRoster(ctx context.Context, caller Caller, q RosterQuery) (*Roster, error) {
	schoolID := caller.SchoolID
	if q.ClassID == "" {
		return nil, domain.ErrInvalidClassOrSection
	}
	if q.Date == "" {
		q.Date = s.today(ctx, schoolID)
	}
	if q.Mode == "" {
		q.Mode = domain.ModeDaily
	}
	q.Mode = domain.NormalizeAttendanceMode(q.Mode)
	if !domain.IsValidAttendanceMode(q.Mode) {
		return nil, domain.ErrInvalidAttendanceMode
	}
	if q.Mode == domain.ModeDaily && q.PeriodID != "" {
		return nil, domain.ErrDailyWithPeriod
	}
	window, err := s.checkDate(ctx, caller, q.Date)
	if err != nil {
		return nil, err
	}

	// A scope failure is domain.ErrScopeUnavailable (503), never an allow.
	scope, err := s.scope.resolve(ctx, caller)
	if err != nil {
		return nil, err
	}
	if !scope.IsAdmin() && q.Mode == domain.ModePeriod && q.SubjectID == "" {
		return nil, domain.ErrPeriodSubjectRequired
	}
	students, err := s.scope.ClassStudents(ctx, schoolID, q.ClassID)
	if err != nil {
		return nil, err
	}
	if err := rosterTargetExists(students, q.SectionID); err != nil {
		return nil, err
	}
	if !scope.IsAdmin() {
		if !scope.CanTakeAttendance(q.ClassID, q.SectionID, q.Mode, q.SubjectID) {
			return nil, domain.ErrOutOfScope
		}
		// A PERIOD roster with no period_id is allowed: the web asks it only to learn the date and
		// window before it lists the day's lessons, and a teacher can no longer save that register.
		if q.PeriodID != "" {
			dto := RecordBatchAttendanceDTO{ClassID: q.ClassID, SectionID: q.SectionID, Date: q.Date, PeriodID: q.PeriodID}
			if err := s.checkPeriodSlot(ctx, scope, schoolID, dto); err != nil {
				return nil, err
			}
		}
	}

	pupils := make([]RosterStudent, 0, len(students))
	rolls := make(map[string]int, len(students))
	ids := make([]string, 0, len(students))
	for _, st := range students {
		if st.SectionID != q.SectionID || !attendsSchool(st.Status) {
			continue
		}
		roll := ""
		if st.RollNumber > 0 {
			roll = fmt.Sprintf("%02d", st.RollNumber)
		}
		rolls[st.ID] = st.RollNumber
		pupils = append(pupils, RosterStudent{StudentID: st.ID, DisplayName: st.FullName(), RollNumber: roll, Status: domain.StatusPresent})
		ids = append(ids, st.ID)
	}
	sort.SliceStable(pupils, func(i int, j int) bool {
		ri, rj := rolls[pupils[i].StudentID], rolls[pupils[j].StudentID]
		switch {
		case ri != rj && ri > 0 && rj > 0:
			return ri < rj
		case ri != rj:
			return ri > 0 // pupils with a roll number come first
		case pupils[i].DisplayName != pupils[j].DisplayName:
			return pupils[i].DisplayName < pupils[j].DisplayName
		default:
			return pupils[i].StudentID < pupils[j].StudentID
		}
	})

	saved, err := s.repo.ListRegisterStatuses(ctx, schoolID, q.Date, q.Mode, q.PeriodID, ids)
	if err != nil {
		return nil, fmt.Errorf("failed reading the saved register: %w", err)
	}
	for i := range pupils {
		if status, ok := saved[pupils[i].StudentID]; ok {
			pupils[i].Status = status
		}
	}
	return &Roster{
		ClassID:      q.ClassID,
		SectionID:    q.SectionID,
		Date:         q.Date,
		Mode:         q.Mode,
		PeriodID:     q.PeriodID,
		AlreadySaved: len(saved) > 0,
		MinDate:      window.Min,
		MaxDate:      window.Max,
		Students:     pupils,
	}, nil
}

// attendsSchool reports whether a pupil with member-service status is active: enrolled, promoted or
// retained (or no status). Withdrawn, graduated and suspended pupils are not on the register.
func attendsSchool(status string) bool {
	switch strings.ToUpper(status) {
	case "WITHDRAWN", "GRADUATED", "SUSPENDED":
		return false
	default:
		return true
	}
}

// rosterTargetExists decides from the class's pupils in this school whether the class and section
// exist: no pupils is an unknown class (another school's included), 404; a section none of them is in,
// 404; "" for a class with sections, 400.
func rosterTargetExists(students map[string]memberclient.Student, sectionID string) error {
	hasSections := false
	sectionFound := false
	for _, st := range students {
		if st.SectionID != "" {
			hasSections = true
		}
		if st.SectionID == sectionID {
			sectionFound = true
		}
	}
	if sectionID == "" && hasSections {
		return domain.ErrSectionRequired
	}
	if !sectionFound {
		return domain.ErrClassNotFound
	}
	return nil
}

// Reason codes of attendance refusals, sent as data.reason so the web can show its own localized text
// (and the timetable lookup reasons). The apperr message stays the error text.
const (
	ReasonNoCurrentYear       = academicclient.PeriodNoCurrentYear
	ReasonDateOutsideTerms    = academicclient.PeriodDateOutsideTerms
	ReasonSlotOtherTermOrYear = academicclient.PeriodSlotOtherTermOrYear
	ReasonPeriodUndecided     = "period_undecided"
	ReasonFutureDate          = "future_date"
	ReasonOlderThanWindow     = "older_than_window"
	ReasonOutsideAcademicYear = "outside_academic_year"
	ReasonNoCurrentAcademicYr = "no_current_academic_year"
	ReasonAcademicYearDown    = "academic_year_unavailable"
	ReasonScopeUnavailable    = "scope_unavailable"
	ReasonOutOfScope          = "out_of_scope"
)

// AttendanceRefusalReason is the reason code of an attendance refusal, "" for any other error.
func AttendanceRefusalReason(err error) string {
	switch {
	case errors.Is(err, domain.ErrPeriodNoCurrentYear):
		return ReasonNoCurrentYear
	case errors.Is(err, domain.ErrPeriodDateOutsideTerms):
		return ReasonDateOutsideTerms
	case errors.Is(err, domain.ErrPeriodSlotOtherTermOrYear):
		return ReasonSlotOtherTermOrYear
	case errors.Is(err, domain.ErrPeriodUndecided):
		return ReasonPeriodUndecided
	case errors.Is(err, domain.ErrAttendanceFutureDate):
		return ReasonFutureDate
	case errors.Is(err, domain.ErrAttendanceTooOld):
		return ReasonOlderThanWindow
	case errors.Is(err, domain.ErrAttendanceOutsideYear):
		return ReasonOutsideAcademicYear
	case errors.Is(err, domain.ErrNoCurrentAcademicYear):
		return ReasonNoCurrentAcademicYr
	case errors.Is(err, domain.ErrAcademicYearUnavailable):
		return ReasonAcademicYearDown
	case errors.Is(err, domain.ErrScopeUnavailable):
		return ReasonScopeUnavailable
	case errors.Is(err, domain.ErrOutOfScope):
		return ReasonOutOfScope
	default:
		return ""
	}
}
