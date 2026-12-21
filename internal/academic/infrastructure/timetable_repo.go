package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
)

// -------------------------------------------------------------
// Timetable Periods (Bell Schedule)
// -------------------------------------------------------------

func (r *PostgresAcademicRepository) CreatePeriod(ctx context.Context, period *domain.TimetablePeriod) error {
	query := `
		INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time, type, day_of_week, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`
	_, err := r.db.Exec(ctx, query,
		period.ID, period.SchoolID, period.Name, period.PeriodNumber,
		period.StartTime, period.EndTime, string(period.Type), string(period.DayOfWeek),
		period.CreatedAt, period.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert timetable period: %w", err)
	}
	return nil
}

func (r *PostgresAcademicRepository) GetPeriod(ctx context.Context, schoolID string, id string) (*domain.TimetablePeriod, error) {
	query := `
		SELECT id, school_id, name, period_number, start_time, end_time, type, day_of_week, created_at, updated_at
		FROM timetable_periods
		WHERE id = $1 AND school_id = $2
	`
	var p domain.TimetablePeriod
	var pType, pDay string
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&p.ID, &p.SchoolID, &p.Name, &p.PeriodNumber, &p.StartTime, &p.EndTime,
		&pType, &pDay, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrPeriodNotFound
		}
		return nil, fmt.Errorf("failed to get timetable period: %w", err)
	}
	p.Type = domain.PeriodType(pType)
	p.DayOfWeek = domain.DayOfWeek(pDay)
	return &p, nil
}

func (r *PostgresAcademicRepository) ListPeriods(ctx context.Context, schoolID string, dayOfWeek string) ([]*domain.TimetablePeriod, error) {
	query := `
		SELECT id, school_id, name, period_number, start_time, end_time, type, day_of_week, created_at, updated_at
		FROM timetable_periods
		WHERE school_id = $1
		  AND (day_of_week = $2 OR day_of_week = 'ALL' OR $2 = '' OR $2 = 'ALL')
		ORDER BY period_number ASC, start_time ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, dayOfWeek)
	if err != nil {
		return nil, fmt.Errorf("failed to query timetable periods: %w", err)
	}
	defer rows.Close()

	var list []*domain.TimetablePeriod
	for rows.Next() {
		var p domain.TimetablePeriod
		var pType, pDay string
		if err := rows.Scan(
			&p.ID, &p.SchoolID, &p.Name, &p.PeriodNumber, &p.StartTime, &p.EndTime,
			&pType, &pDay, &p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, err
		}
		p.Type = domain.PeriodType(pType)
		p.DayOfWeek = domain.DayOfWeek(pDay)
		list = append(list, &p)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) UpdatePeriod(ctx context.Context, period *domain.TimetablePeriod) error {
	query := `
		UPDATE timetable_periods
		SET name = $2, period_number = $3, start_time = $4, end_time = $5, type = $6, day_of_week = $7, updated_at = NOW()
		WHERE id = $1 AND school_id = $8
	`
	tag, err := r.db.Exec(ctx, query,
		period.ID, period.Name, period.PeriodNumber, period.StartTime, period.EndTime,
		string(period.Type), string(period.DayOfWeek), period.SchoolID,
	)
	if err != nil {
		return fmt.Errorf("failed to update timetable period: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrPeriodNotFound
	}
	return nil
}

func (r *PostgresAcademicRepository) DeletePeriod(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM timetable_periods WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed to delete timetable period: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrPeriodNotFound
	}
	return nil
}

// -------------------------------------------------------------
// Timetable Slots & Conflict Resolution
// -------------------------------------------------------------

func (r *PostgresAcademicRepository) CreateSlot(ctx context.Context, slot *domain.TimetableSlot) error {
	query := `
		INSERT INTO timetable_slots (
			id, school_id, academic_year_id, academic_term_id, class_id, section_id,
			subject_id, teacher_id, period_id, day_of_week, room_number, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
	`
	var termID, sectionID, teacherID, roomNumber *string
	if slot.AcademicTermID != "" {
		termID = &slot.AcademicTermID
	}
	if slot.SectionID != "" {
		sectionID = &slot.SectionID
	}
	if slot.TeacherID != "" {
		teacherID = &slot.TeacherID
	}
	if slot.RoomNumber != "" {
		roomNumber = &slot.RoomNumber
	}

	_, err := r.db.Exec(ctx, query,
		slot.ID, slot.SchoolID, slot.AcademicYearID, termID,
		slot.ClassID, sectionID, slot.SubjectID, teacherID,
		slot.PeriodID, string(slot.DayOfWeek), roomNumber,
		slot.CreatedAt, slot.UpdatedAt,
	)
	if err != nil {
		if conflict := slotConflictFor(err); conflict != nil {
			return conflict
		}
		return fmt.Errorf("failed to insert timetable slot: %w", err)
	}
	return nil
}

// slotConflictFor maps a violation of one of the slot unique indexes (migration 000005) to the
// clash error the conflict check would have given, or returns nil.
func slotConflictFor(err error) error {
	constraint, ok := uniqueViolation(err)
	if !ok {
		return nil
	}
	switch constraint {
	case "uq_timetable_slots_teacher":
		return domain.ErrTeacherConflict
	case "uq_timetable_slots_room":
		return domain.ErrRoomConflict
	case "uq_timetable_slots_class":
		return domain.ErrClassSlotConflict
	default:
		return nil
	}
}

func (r *PostgresAcademicRepository) GetSlot(ctx context.Context, schoolID string, id string) (*domain.TimetableSlot, error) {
	query := `
		SELECT 
			ts.id, ts.school_id, ts.academic_year_id, COALESCE(ts.academic_term_id, ''),
			ts.class_id, c.name, COALESCE(ts.section_id, ''), COALESCE(sec.name, ''),
			ts.subject_id, sub.code, sub.name, sub.name_km, COALESCE(ts.teacher_id, ''),
			ts.period_id, p.name, p.period_number, p.start_time, p.end_time,
			ts.day_of_week, COALESCE(ts.room_number, ''), ts.created_at, ts.updated_at
		FROM timetable_slots ts
		INNER JOIN classes c ON ts.class_id = c.id
		LEFT JOIN sections sec ON ts.section_id = sec.id
		INNER JOIN subjects sub ON ts.subject_id = sub.id
		INNER JOIN timetable_periods p ON ts.period_id = p.id
		WHERE ts.id = $1 AND ts.school_id = $2
	`
	var s domain.TimetableSlot
	var dayStr string
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&s.ID, &s.SchoolID, &s.AcademicYearID, &s.AcademicTermID,
		&s.ClassID, &s.ClassName, &s.SectionID, &s.SectionName,
		&s.SubjectID, &s.SubjectCode, &s.SubjectName, &s.SubjectNameKm, &s.TeacherID,
		&s.PeriodID, &s.PeriodName, &s.PeriodNumber, &s.StartTime, &s.EndTime,
		&dayStr, &s.RoomNumber, &s.CreatedAt, &s.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrSlotNotFound
		}
		return nil, fmt.Errorf("failed to get timetable slot: %w", err)
	}
	s.DayOfWeek = domain.DayOfWeek(dayStr)
	return &s, nil
}

// slotColumns selects a timetable slot with its class, section, subject and period names, in the
// order scanSlots reads them. Queries append their own WHERE and ORDER BY.
const slotColumns = `
		SELECT 
			ts.id, ts.school_id, ts.academic_year_id, COALESCE(ts.academic_term_id, ''),
			ts.class_id, c.name, COALESCE(ts.section_id, ''), COALESCE(sec.name, ''),
			ts.subject_id, sub.code, sub.name, sub.name_km, COALESCE(ts.teacher_id, ''),
			ts.period_id, p.name, p.period_number, p.start_time, p.end_time,
			ts.day_of_week, COALESCE(ts.room_number, ''), ts.created_at, ts.updated_at
		FROM timetable_slots ts
		INNER JOIN classes c ON ts.class_id = c.id
		LEFT JOIN sections sec ON ts.section_id = sec.id
		INNER JOIN subjects sub ON ts.subject_id = sub.id
		INNER JOIN timetable_periods p ON ts.period_id = p.id
`

func (r *PostgresAcademicRepository) ListSlots(ctx context.Context, schoolID string, classID string, sectionID string, teacherID string, dayOfWeek string) ([]*domain.TimetableSlot, error) {
	query := slotColumns + `
		WHERE ts.school_id = $1
		  AND (ts.class_id = $2 OR $2 = '')
		  AND (ts.section_id = $3 OR $3 = '' OR ts.section_id IS NULL)
		  AND (ts.teacher_id = $4 OR $4 = '')
		  AND (ts.day_of_week = $5 OR $5 = '')
		ORDER BY p.period_number ASC, p.start_time ASC
	`
	return r.querySlots(ctx, query, schoolID, classID, sectionID, teacherID, dayOfWeek)
}

// ListSlotsByPeriod lists the slots of school schoolID booked in period periodID, ordered by day and ID.
func (r *PostgresAcademicRepository) ListSlotsByPeriod(ctx context.Context, schoolID string, periodID string) ([]*domain.TimetableSlot, error) {
	query := slotColumns + `
		WHERE ts.school_id = $1 AND ts.period_id = $2
		ORDER BY ts.day_of_week ASC, ts.id ASC
	`
	return r.querySlots(ctx, query, schoolID, periodID)
}

func (r *PostgresAcademicRepository) querySlots(ctx context.Context, query string, args ...any) ([]*domain.TimetableSlot, error) {
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query timetable slots: %w", err)
	}
	defer rows.Close()

	var list []*domain.TimetableSlot
	for rows.Next() {
		var s domain.TimetableSlot
		var dayStr string
		if err := rows.Scan(
			&s.ID, &s.SchoolID, &s.AcademicYearID, &s.AcademicTermID,
			&s.ClassID, &s.ClassName, &s.SectionID, &s.SectionName,
			&s.SubjectID, &s.SubjectCode, &s.SubjectName, &s.SubjectNameKm, &s.TeacherID,
			&s.PeriodID, &s.PeriodName, &s.PeriodNumber, &s.StartTime, &s.EndTime,
			&dayStr, &s.RoomNumber, &s.CreatedAt, &s.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("failed to scan timetable slot: %w", err)
		}
		s.DayOfWeek = domain.DayOfWeek(dayStr)
		list = append(list, &s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read timetable slots: %w", err)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) DeleteSlot(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM timetable_slots WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed to delete timetable slot: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrSlotNotFound
	}
	return nil
}

// overlappingPeriodSQL joins a slot (ts) to its period and keeps it only when that period's times
// overlap those of the period asked about ($3), both in school $1. Two periods clash when one starts
// before the other ends, compared as times of day, so 08:30-09:20 clashes with 08:00-08:50 although
// they are different periods.
// sameYearAndTermSQL keeps a slot (ts) only when it is in the academic year asked about ($Y) and
// could run at the same time as the term asked about ($T): a whole-year slot, or a booking for the
// whole year, overlaps every term; two different terms do not.
const sameYearAndTermSQL = `
			AND ts.academic_year_id = $Y AND (ts.academic_term_id IS NULL OR $T = '' OR ts.academic_term_id = $T)`

// yearAndTerm is sameYearAndTermSQL with the year and term as parameters $year and $term.
func yearAndTerm(year int, term int) string {
	return strings.NewReplacer("$Y", fmt.Sprintf("$%d", year), "$T", fmt.Sprintf("$%d", term)).Replace(sameYearAndTermSQL)
}

const overlappingPeriodSQL = `
			INNER JOIN timetable_periods p ON p.id = ts.period_id AND p.school_id = ts.school_id
			INNER JOIN timetable_periods asked ON asked.id = $3 AND asked.school_id = $1
				AND p.start_time::time < asked.end_time::time AND asked.start_time::time < p.end_time::time`

// CheckSlotConflict looks for a slot of the school on the day, in the same academic year and a term
// that can run at the same time, whose period overlaps periodID in time and that has the same
// teacher, the same room, or the same class (a whole-class slot clashes with any of its sections).
// Call it after LockSchoolKey(domain.TimetableDayKey(day)) so that the check and the booking that
// follows are serialized.
func (r *PostgresAcademicRepository) CheckSlotConflict(ctx context.Context, schoolID string, academicYearID string, academicTermID string, dayOfWeek string, periodID string, teacherID string, roomNumber string, classID string, sectionID string, excludeSlotID string) (*domain.SlotConflict, error) {
	// 1. Check Teacher Conflict
	if teacherID != "" {
		var existingClass, existingSection string
		qTeacher := `
			SELECT c.name, COALESCE(sec.name, '')
			FROM timetable_slots ts` + overlappingPeriodSQL + `
			INNER JOIN classes c ON ts.class_id = c.id
			LEFT JOIN sections sec ON ts.section_id = sec.id
			WHERE ts.school_id = $1 AND ts.day_of_week = $2
			  AND ts.teacher_id = $4 AND (ts.id != $5 OR $5 = '')` + yearAndTerm(6, 7) + `
			LIMIT 1
		`
		err := r.db.QueryRow(ctx, qTeacher, schoolID, dayOfWeek, periodID, teacherID, excludeSlotID, academicYearID, academicTermID).Scan(&existingClass, &existingSection)
		if err == nil {
			msg := fmt.Sprintf("Teacher is already assigned to %s %s on %s in this period", existingClass, existingSection, dayOfWeek)
			return &domain.SlotConflict{HasConflict: true, ConflictType: "TEACHER", Message: msg}, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("failed checking teacher conflict: %w", err)
		}
	}

	// 2. Check Room Conflict
	if roomNumber != "" {
		var existingClass, existingSection string
		qRoom := `
			SELECT c.name, COALESCE(sec.name, '')
			FROM timetable_slots ts` + overlappingPeriodSQL + `
			INNER JOIN classes c ON ts.class_id = c.id
			LEFT JOIN sections sec ON ts.section_id = sec.id
			WHERE ts.school_id = $1 AND ts.day_of_week = $2
			  AND ts.room_number = $4 AND (ts.id != $5 OR $5 = '')` + yearAndTerm(6, 7) + `
			LIMIT 1
		`
		err := r.db.QueryRow(ctx, qRoom, schoolID, dayOfWeek, periodID, roomNumber, excludeSlotID, academicYearID, academicTermID).Scan(&existingClass, &existingSection)
		if err == nil {
			msg := fmt.Sprintf("Room %s is already occupied by %s %s on %s in this period", roomNumber, existingClass, existingSection, dayOfWeek)
			return &domain.SlotConflict{HasConflict: true, ConflictType: "ROOM", Message: msg}, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("failed checking room conflict: %w", err)
		}
	}

	// 3. Check Class / Section double-booking
	if classID != "" {
		var existingSubject string
		qClass := `
			SELECT sub.name
			FROM timetable_slots ts` + overlappingPeriodSQL + `
			INNER JOIN subjects sub ON ts.subject_id = sub.id
			WHERE ts.school_id = $1 AND ts.day_of_week = $2
			  AND ts.class_id = $4 AND (ts.section_id = $5 OR $5 = '' OR ts.section_id IS NULL)
			  AND (ts.id != $6 OR $6 = '')` + yearAndTerm(7, 8) + `
			LIMIT 1
		`
		err := r.db.QueryRow(ctx, qClass, schoolID, dayOfWeek, periodID, classID, sectionID, excludeSlotID, academicYearID, academicTermID).Scan(&existingSubject)
		if err == nil {
			msg := fmt.Sprintf("Class already has subject '%s' scheduled on %s in this period", existingSubject, dayOfWeek)
			return &domain.SlotConflict{HasConflict: true, ConflictType: "CLASS", Message: msg}, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("failed checking class slot conflict: %w", err)
		}
	}

	return &domain.SlotConflict{HasConflict: false}, nil
}
