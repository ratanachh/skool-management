package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
)

// -------------------------------------------------------------
// Timetable Periods (Bell Schedule)
// -------------------------------------------------------------

type CreatePeriodDTO struct {
	Name         string            `json:"name"`
	PeriodNumber int               `json:"period_number"`
	StartTime    string            `json:"start_time"`
	EndTime      string            `json:"end_time"`
	Type         domain.PeriodType `json:"type"`
	DayOfWeek    domain.DayOfWeek  `json:"day_of_week"`
}

type UpdatePeriodDTO struct {
	Name         string            `json:"name"`
	PeriodNumber int               `json:"period_number"`
	StartTime    string            `json:"start_time"`
	EndTime      string            `json:"end_time"`
	Type         domain.PeriodType `json:"type"`
	DayOfWeek    domain.DayOfWeek  `json:"day_of_week"`
}

type AssignSlotDTO struct {
	AcademicYearID string           `json:"academic_year_id"`
	AcademicTermID string           `json:"academic_term_id,omitempty"`
	ClassID        string           `json:"class_id"`
	SectionID      string           `json:"section_id,omitempty"`
	SubjectID      string           `json:"subject_id"`
	TeacherID      string           `json:"teacher_id,omitempty"`
	PeriodID       string           `json:"period_id"`
	DayOfWeek      domain.DayOfWeek `json:"day_of_week"`
	RoomNumber     string           `json:"room_number,omitempty"`
}

func (s *AcademicService) CreatePeriod(ctx context.Context, schoolID string, actorID string, dto CreatePeriodDTO) (*domain.TimetablePeriod, error) {
	if dto.Type == "" {
		dto.Type = domain.PeriodTypeLesson
	}
	if dto.DayOfWeek == "" {
		dto.DayOfWeek = domain.DayAll
	}

	period := &domain.TimetablePeriod{
		ID:           uuid.New().String(),
		SchoolID:     schoolID,
		Name:         dto.Name,
		PeriodNumber: dto.PeriodNumber,
		StartTime:    dto.StartTime,
		EndTime:      dto.EndTime,
		Type:         dto.Type,
		DayOfWeek:    dto.DayOfWeek,
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	}

	if err := period.Validate(); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.LockSchoolKey(ctx, schoolID, domain.TimetablePeriodsKey); err != nil {
			return err
		}
		if err := checkPeriodOverlap(ctx, txRepo, period); err != nil {
			return err
		}
		if err := txRepo.CreatePeriod(ctx, period); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventPeriodCreated, schoolID, domain.PeriodChangedPayload{
			PeriodID: period.ID, SchoolID: schoolID, Name: period.Name,
			ActorUserID: actorID,
		})
	})
	if err != nil {
		return nil, err
	}
	return period, nil
}

func (s *AcademicService) GetPeriod(ctx context.Context, schoolID string, id string) (*domain.TimetablePeriod, error) {
	return s.repo.GetPeriod(ctx, schoolID, id)
}

func (s *AcademicService) ListPeriods(ctx context.Context, schoolID string, dayOfWeek string) ([]*domain.TimetablePeriod, error) {
	return s.repo.ListPeriods(ctx, schoolID, string(domain.NormalizeDayOfWeek(domain.DayOfWeek(dayOfWeek))))
}

// UpdatePeriod replaces the fields the body names (an empty field keeps its value). An edit that
// changes no stored value writes nothing and publishes no event.
func (s *AcademicService) UpdatePeriod(ctx context.Context, schoolID string, actorID string, id string, dto UpdatePeriodDTO) (*domain.TimetablePeriod, error) {
	existing, err := s.repo.GetPeriod(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}

	prev := *existing
	prevStart, prevEnd, prevDay := existing.StartTime, existing.EndTime, existing.DayOfWeek
	if dto.Name != "" {
		existing.Name = dto.Name
	}
	if dto.PeriodNumber > 0 {
		existing.PeriodNumber = dto.PeriodNumber
	}
	if dto.StartTime != "" {
		existing.StartTime = dto.StartTime
	}
	if dto.EndTime != "" {
		existing.EndTime = dto.EndTime
	}
	if dto.Type != "" {
		existing.Type = dto.Type
	}
	if dto.DayOfWeek != "" {
		existing.DayOfWeek = dto.DayOfWeek
	}
	if err := existing.Validate(); err != nil {
		return nil, err
	}
	if existing.SameEdit(&prev) {
		// Nothing stored changes: no write and no update event.
		return &prev, nil
	}
	existing.UpdatedAt = time.Now()

	timeOrDayChanged := existing.StartTime != prevStart || existing.EndTime != prevEnd || existing.DayOfWeek != prevDay
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		var slots []*domain.TimetableSlot
		if timeOrDayChanged {
			var err error
			slots, err = txRepo.ListSlotsByPeriod(ctx, schoolID, id)
			if err != nil {
				return fmt.Errorf("list period slots: %w", err)
			}
			// Every day lock, and the periods lock of the overlap check, is taken up front in one
			// sorted order, so two period writes that share days cannot lock them in opposite orders
			// and deadlock.
			if err := lockDayKeys(ctx, txRepo, schoolID, periodDayKeys(existing.DayOfWeek, slots)); err != nil {
				return err
			}
			if err := checkPeriodOverlap(ctx, txRepo, existing); err != nil {
				return err
			}
		}
		if err := txRepo.UpdatePeriod(ctx, existing); err != nil {
			return err
		}
		if timeOrDayChanged {
			for _, slot := range slots {
				if err := checkSlotConflict(ctx, txRepo, slot, slot.ID); err != nil {
					return err
				}
			}
		}
		return s.publish(ctx, tx, domain.EventPeriodUpdated, schoolID, domain.PeriodChangedPayload{
			PeriodID: existing.ID, SchoolID: schoolID, Name: existing.Name,
			ActorUserID: actorID,
		})
	})
	if err != nil {
		return nil, err
	}
	return existing, nil
}

// periodDayKeys returns the sorted, de-duplicated lock keys that a change of a period on day touches:
// the period's own day, the day of each of its booked slots and the school's periods key.
func periodDayKeys(day domain.DayOfWeek, slots []*domain.TimetableSlot) []string {
	keys := []string{domain.TimetableDayKey(day), domain.TimetablePeriodsKey}
	for _, slot := range slots {
		keys = append(keys, domain.TimetableDayKey(slot.DayOfWeek))
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// lockDayKeys takes each of keys in the order given.
func lockDayKeys(ctx context.Context, repo domain.AcademicRepository, schoolID string, keys []string) error {
	for _, key := range keys {
		if err := repo.LockSchoolKey(ctx, schoolID, key); err != nil {
			return err
		}
	}
	return nil
}

// checkPeriodOverlap refuses period when its times overlap another period of its school on a shared
// day. The caller holds the school's periods lock, so no concurrent write can slip past the check.
func checkPeriodOverlap(ctx context.Context, repo domain.AcademicRepository, period *domain.TimetablePeriod) error {
	others, err := repo.ListPeriods(ctx, period.SchoolID, "")
	if err != nil {
		return fmt.Errorf("list periods: %w", err)
	}
	for _, other := range others {
		if other.ID != period.ID && period.Overlaps(other) {
			return apperr.WithDetail(domain.ErrPeriodOverlap, other.Name)
		}
	}
	return nil
}

// deletePeriodKeys are the lock keys of a period delete: every day a lesson can be booked on, so no
// booking in the period can start while the delete checks for lessons, and the periods key.
func deletePeriodKeys() []string {
	keys := []string{domain.TimetablePeriodsKey}
	for _, day := range []domain.DayOfWeek{
		domain.DayMonday, domain.DayTuesday, domain.DayWednesday, domain.DayThursday,
		domain.DayFriday, domain.DaySaturday, domain.DaySunday,
	} {
		keys = append(keys, domain.TimetableDayKey(day))
	}
	slices.Sort(keys)
	return keys
}

// DeletePeriod removes a period that no lesson is booked in; one with lessons is refused with their
// count (the cascade of the slots' foreign key stays only as a last resort).
func (s *AcademicService) DeletePeriod(ctx context.Context, schoolID string, actorID string, id string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := lockDayKeys(ctx, txRepo, schoolID, deletePeriodKeys()); err != nil {
			return err
		}
		slots, err := txRepo.ListSlotsByPeriod(ctx, schoolID, id)
		if err != nil {
			return fmt.Errorf("list period slots: %w", err)
		}
		if n := len(slots); n > 0 {
			return apperr.WithDetail(domain.ErrPeriodInUse, lessonCount(n))
		}
		if err := txRepo.DeletePeriod(ctx, schoolID, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventPeriodDeleted, schoolID, domain.PeriodChangedPayload{
			PeriodID: id, SchoolID: schoolID,
			ActorUserID: actorID,
		})
	})
}

// -------------------------------------------------------------
// Timetable Slots & Conflict Resolution
// -------------------------------------------------------------

func checkSlotConflict(ctx context.Context, repo domain.AcademicRepository, slot *domain.TimetableSlot, excludeSlotID string) error {
	conflict, err := repo.CheckSlotConflict(ctx, slot.SchoolID, slot.AcademicYearID, slot.AcademicTermID, string(slot.DayOfWeek), slot.PeriodID, slot.TeacherID, slot.RoomNumber, slot.ClassID, slot.SectionID, excludeSlotID)
	if err != nil {
		return fmt.Errorf("failed checking schedule conflicts: %w", err)
	}
	if conflict == nil || !conflict.HasConflict {
		return nil
	}
	switch conflict.ConflictType {
	case "TEACHER":
		return apperr.WithDetail(domain.ErrTeacherConflict, conflict.Message)
	case "ROOM":
		return apperr.WithDetail(domain.ErrRoomConflict, conflict.Message)
	case "CLASS":
		return apperr.WithDetail(domain.ErrClassSlotConflict, conflict.Message)
	default:
		return apperr.Newf("scheduling conflict detected: %s", conflict.Message)
	}
}

func (s *AcademicService) AssignSlot(ctx context.Context, schoolID string, actorID string, dto AssignSlotDTO) (*domain.TimetableSlot, error) {
	if dto.DayOfWeek == "" {
		dto.DayOfWeek = domain.DayMonday
	}

	slot := &domain.TimetableSlot{
		ID:             uuid.New().String(),
		SchoolID:       schoolID,
		AcademicYearID: dto.AcademicYearID,
		AcademicTermID: dto.AcademicTermID,
		ClassID:        dto.ClassID,
		SectionID:      dto.SectionID,
		SubjectID:      dto.SubjectID,
		TeacherID:      dto.TeacherID,
		PeriodID:       dto.PeriodID,
		DayOfWeek:      dto.DayOfWeek,
		RoomNumber:     dto.RoomNumber,
		CreatedAt:      time.Now(),
		UpdatedAt:      time.Now(),
	}

	if err := slot.Validate(); err != nil {
		return nil, err
	}

	if err := s.checkStaff(ctx, schoolID, slot.TeacherID); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		// One booking per school and day at a time: the clash check below and the insert after it
		// must not interleave with another booking's, or both could pass the check.
		if err := txRepo.LockSchoolKey(ctx, schoolID, domain.TimetableDayKey(slot.DayOfWeek)); err != nil {
			return err
		}
		if err := txRepo.LockParents(ctx, schoolID, domain.ParentRefs{
			AcademicYearID: slot.AcademicYearID, TermID: slot.AcademicTermID, ClassID: slot.ClassID,
			SectionID: slot.SectionID, SubjectID: slot.SubjectID, PeriodID: slot.PeriodID,
		}); err != nil {
			return err
		}
		// The conflict check reads only records the parent check has already accepted.
		if err := checkSlotConflict(ctx, txRepo, slot, ""); err != nil {
			return err
		}
		if err := txRepo.CreateSlot(ctx, slot); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventSlotAssigned, schoolID, domain.SlotChangedPayload{
			SlotID: slot.ID, SchoolID: schoolID, ClassID: slot.ClassID, SubjectID: slot.SubjectID, TeacherID: slot.TeacherID,
			ActorUserID: actorID,
		})
	})
	if err != nil {
		return nil, err
	}

	// Return populated slot
	populated, err := s.repo.GetSlot(ctx, schoolID, slot.ID)
	if err == nil {
		return populated, nil
	}
	return slot, nil
}

func (s *AcademicService) GetSlot(ctx context.Context, schoolID string, id string) (*domain.TimetableSlot, error) {
	return s.repo.GetSlot(ctx, schoolID, id)
}

func (s *AcademicService) ListSlots(ctx context.Context, schoolID string, classID string, sectionID string, teacherID string, dayOfWeek string) ([]*domain.TimetableSlot, error) {
	return s.repo.ListSlots(ctx, schoolID, classID, sectionID, teacherID, string(domain.NormalizeDayOfWeek(domain.DayOfWeek(dayOfWeek))))
}

func (s *AcademicService) DeleteSlot(ctx context.Context, schoolID string, actorID string, id string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.DeleteSlot(ctx, schoolID, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventSlotDeleted, schoolID, domain.SlotChangedPayload{
			SlotID: id, SchoolID: schoolID,
			ActorUserID: actorID,
		})
	})
}

// -------------------------------------------------------------
// Schedule Aggregations & Grid Views
// -------------------------------------------------------------

func (s *AcademicService) GetClassTimetableGrid(ctx context.Context, schoolID string, classID string, sectionID string) (*domain.TimetableGrid, error) {
	class, err := s.repo.GetClass(ctx, schoolID, classID)
	if err != nil {
		return nil, fmt.Errorf("class not found: %w", err)
	}

	var sectionName string
	if sectionID != "" {
		sec, secErr := s.repo.GetSection(ctx, schoolID, sectionID)
		if secErr == nil && sec != nil {
			sectionName = sec.Name
		}
	}

	periods, err := s.repo.ListPeriods(ctx, schoolID, "")
	if err != nil {
		return nil, fmt.Errorf("failed fetching periods: %w", err)
	}

	slots, err := s.repo.ListSlots(ctx, schoolID, classID, sectionID, "", "")
	if err != nil {
		return nil, fmt.Errorf("failed fetching timetable slots: %w", err)
	}

	days := []domain.DayOfWeek{
		domain.DayMonday,
		domain.DayTuesday,
		domain.DayWednesday,
		domain.DayThursday,
		domain.DayFriday,
		domain.DaySaturday,
	}

	schedule := make(map[domain.DayOfWeek][]*domain.TimetableSlot)
	for _, d := range days {
		schedule[d] = make([]*domain.TimetableSlot, 0)
	}

	for _, slot := range slots {
		schedule[slot.DayOfWeek] = append(schedule[slot.DayOfWeek], slot)
	}

	return &domain.TimetableGrid{
		ClassID:     classID,
		ClassName:   class.Name,
		SectionID:   sectionID,
		SectionName: sectionName,
		Periods:     periods,
		Days:        days,
		Schedule:    schedule,
	}, nil
}

func (s *AcademicService) GetTeacherSchedule(ctx context.Context, schoolID string, teacherID string) (*domain.TeacherSchedule, error) {
	slots, err := s.repo.ListSlots(ctx, schoolID, "", "", teacherID, "")
	if err != nil {
		return nil, fmt.Errorf("failed fetching teacher timetable slots: %w", err)
	}

	return &domain.TeacherSchedule{
		TeacherID:    teacherID,
		TotalPeriods: len(slots),
		Slots:        slots,
	}, nil
}

// GetTeacherScheduleOn returns the teacher's slots held on date: the date's weekday (or ALL),
// slots of the school's current academic year only, and of those with a term only the ones whose term
// covers the date. Like the period lookup (FU-I2-17), a date in no term of the current year (a year with
// no terms: outside its own dates) has no slots, and so does a school with no current year.
func (s *AcademicService) GetTeacherScheduleOn(ctx context.Context, schoolID string, teacherID string, date time.Time) (*domain.TeacherSchedule, error) {
	schedule, err := s.GetTeacherSchedule(ctx, schoolID, teacherID)
	if err != nil {
		return nil, err
	}
	schedule = FilterScheduleByDate(schedule, date)
	none := &domain.TeacherSchedule{TeacherID: teacherID, Slots: []*domain.TimetableSlot{}}

	year, err := s.repo.GetActiveAcademicYear(ctx, schoolID)
	if errors.Is(err, domain.ErrAcademicYearNotFound) {
		return none, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed reading the current academic year: %w", err)
	}
	terms, err := s.repo.ListAcademicTerms(ctx, schoolID, year.ID)
	if err != nil {
		return nil, fmt.Errorf("failed reading the current year's terms: %w", err)
	}
	day := date.Format("2006-01-02")
	covers := func(start time.Time, end time.Time) bool {
		return start.Format("2006-01-02") <= day && day <= end.Format("2006-01-02")
	}
	covering := make(map[string]bool, len(terms))
	inAnyTerm := false
	for _, term := range terms {
		if term.SchoolID == schoolID && term.AcademicYearID == year.ID && covers(term.StartDate, term.EndDate) {
			covering[term.ID] = true
			inAnyTerm = true
		}
	}
	if (len(terms) > 0 && !inAnyTerm) || (len(terms) == 0 && !covers(year.StartDate, year.EndDate)) {
		return none, nil
	}

	for _, slot := range schedule.Slots {
		if slot.AcademicYearID != year.ID {
			continue
		}
		if slot.AcademicTermID != "" && !covering[slot.AcademicTermID] {
			continue
		}
		none.Slots = append(none.Slots, slot)
	}
	none.TotalPeriods = len(none.Slots)
	return none, nil
}

// lessonCount is the client-facing count of lessons in a refusal: "1 lesson", "3 lessons".
func lessonCount(n int) string {
	if n == 1 {
		return "1 lesson"
	}
	return strconv.Itoa(n) + " lessons"
}
