package infrastructure

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
)

var _ domain.TeacherScopeRepository = (*PostgresAcademicRepository)(nil)

// ListTeacherGrants returns staffID's grants in schoolID (ADR-004 §1): class-subject mappings,
// sections they head, and timetable slots of the school's current academic year only. Every
// table is filtered by school_id, and each joined row must belong to the same school.
func (r *PostgresAcademicRepository) ListTeacherGrants(ctx context.Context, schoolID string, staffID string) ([]domain.TeacherGrant, error) {
	if schoolID == "" || staffID == "" {
		return nil, nil
	}
	query := `
		SELECT m.class_id, COALESCE(m.section_id, ''), m.subject_id, 'mapping'
		FROM class_subject_mappings m
		WHERE m.school_id = $1 AND m.teacher_id = $2
		UNION
		SELECT s.class_id, s.id, '', 'head_teacher'
		FROM sections s
		WHERE s.school_id = $1 AND s.head_teacher_id = $2
		UNION
		SELECT ts.class_id, COALESCE(ts.section_id, ''), ts.subject_id, 'timetable'
		FROM timetable_slots ts
		INNER JOIN academic_years ay ON ay.id = ts.academic_year_id AND ay.school_id = $1
		WHERE ts.school_id = $1 AND ts.teacher_id = $2 AND ay.is_current = TRUE
	`
	rows, err := r.db.Query(ctx, query, schoolID, staffID)
	if err != nil {
		return nil, fmt.Errorf("failed to query teacher grants: %w", err)
	}
	defer rows.Close()

	var grants []domain.TeacherGrant
	for rows.Next() {
		var g domain.TeacherGrant
		var source string
		if err := rows.Scan(&g.ClassID, &g.SectionID, &g.SubjectID, &source); err != nil {
			return nil, fmt.Errorf("failed to scan teacher grant: %w", err)
		}
		g.Source = domain.GrantSource(source)
		grants = append(grants, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read teacher grants: %w", err)
	}
	return grants, nil
}

// ListSectionIDsByClass returns the section IDs of each of classIDs in schoolID.
func (r *PostgresAcademicRepository) ListSectionIDsByClass(ctx context.Context, schoolID string, classIDs []string) (map[string][]string, error) {
	out := make(map[string][]string, len(classIDs))
	if schoolID == "" || len(classIDs) == 0 {
		return out, nil
	}
	query := `
		SELECT class_id, id
		FROM sections
		WHERE school_id = $1 AND class_id = ANY($2)
		ORDER BY class_id, id
	`
	rows, err := r.db.Query(ctx, query, schoolID, classIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to query class sections: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var classID, sectionID string
		if err := rows.Scan(&classID, &sectionID); err != nil {
			return nil, fmt.Errorf("failed to scan class section: %w", err)
		}
		out[classID] = append(out[classID], sectionID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read class sections: %w", err)
	}
	return out, nil
}

// LookupPeriodSlots implements domain.TeacherScopeRepository. Every joined row must belong to schoolID.
func (r *PostgresAcademicRepository) LookupPeriodSlots(ctx context.Context, schoolID string, periodID string, classID string, sectionID string, date time.Time) (*domain.PeriodSlots, error) {
	out := &domain.PeriodSlots{Slots: []domain.PeriodSlot{}}
	if schoolID == "" || periodID == "" || classID == "" {
		return out, nil
	}
	if err := r.db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM timetable_periods WHERE id = $1 AND school_id = $2)`, periodID, schoolID,
	).Scan(&out.PeriodExists); err != nil {
		return nil, fmt.Errorf("failed to query timetable period: %w", err)
	}
	if !out.PeriodExists {
		return out, nil
	}
	query := `
		SELECT COALESCE(ts.teacher_id, '')
		FROM timetable_slots ts
		INNER JOIN academic_years ay ON ay.id = ts.academic_year_id AND ay.school_id = $1
		LEFT JOIN academic_terms at ON at.id = ts.academic_term_id AND at.school_id = $1
		WHERE ts.school_id = $1 AND ts.period_id = $2 AND ts.class_id = $3
		  AND (COALESCE(ts.section_id, '') = '' OR ts.section_id = $4)
		  AND UPPER(ts.day_of_week) IN ($5, 'ALL')
		  AND ay.is_current = TRUE
		  AND (at.id IS NULL OR $6::date BETWEEN at.start_date AND at.end_date)
		ORDER BY ts.id
	`
	day := strings.ToUpper(date.Weekday().String())
	rows, err := r.db.Query(ctx, query, schoolID, periodID, classID, sectionID, day, date.Format("2006-01-02"))
	if err != nil {
		return nil, fmt.Errorf("failed to query period slots: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var slot domain.PeriodSlot
		if err := rows.Scan(&slot.TeacherID); err != nil {
			return nil, fmt.Errorf("failed to scan period slot: %w", err)
		}
		out.Slots = append(out.Slots, slot)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read period slots: %w", err)
	}
	return out, nil
}
