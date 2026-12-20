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
// It answers in the order of the decision table (decision 009 section 3): an unknown period; no
// current year (cannot decide); no slot of the period for the class section and weekday in any year
// or term (free); a date outside every term of the current year (cannot decide); the current year's
// slots whose term, if any, covers the date (decided); otherwise slots only of another year or term
// (cannot decide). A lookup that cannot decide never answers an empty, "free" slot list.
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
	// One statement, so the four answers come from one snapshot. A term counts only when it belongs
	// to the school and to the slot's own year; a year with no terms is covered by its own dates.
	query := `
		WITH cur AS (
			SELECT ay.id, ay.start_date, ay.end_date
			FROM academic_years ay
			WHERE ay.school_id = $1 AND ay.is_current = TRUE
		), cand AS (
			SELECT ts.id, COALESCE(ts.teacher_id, '') AS teacher_id, ts.academic_year_id, ts.academic_term_id
			FROM timetable_slots ts
			WHERE ts.school_id = $1 AND ts.period_id = $2 AND ts.class_id = $3
			  AND (COALESCE(ts.section_id, '') = '' OR ts.section_id = $4)
			  AND UPPER(ts.day_of_week) IN ($5, 'ALL')
		)
		SELECT
			EXISTS (SELECT 1 FROM cur),
			EXISTS (SELECT 1 FROM cand),
			EXISTS (
				SELECT 1 FROM cur
				WHERE EXISTS (
					SELECT 1 FROM academic_terms t
					WHERE t.school_id = $1 AND t.academic_year_id = cur.id AND $6::date BETWEEN t.start_date AND t.end_date
				) OR (
					NOT EXISTS (SELECT 1 FROM academic_terms t WHERE t.school_id = $1 AND t.academic_year_id = cur.id)
					AND $6::date BETWEEN cur.start_date AND cur.end_date
				)
			),
			COALESCE((
				SELECT array_agg(c.teacher_id ORDER BY c.id)
				FROM cand c
				INNER JOIN cur ON cur.id = c.academic_year_id
				LEFT JOIN academic_terms at
				  ON at.id = c.academic_term_id AND at.school_id = $1 AND at.academic_year_id = c.academic_year_id
				WHERE c.academic_term_id IS NULL OR $6::date BETWEEN at.start_date AND at.end_date
			), '{}'::text[])
	`
	day := strings.ToUpper(date.Weekday().String())
	var hasCurrentYear, hasAnySlot, dateInTerm bool
	var teachers []string
	if err := r.db.QueryRow(ctx, query, schoolID, periodID, classID, sectionID, day, date.Format("2006-01-02")).
		Scan(&hasCurrentYear, &hasAnySlot, &dateInTerm, &teachers); err != nil {
		return nil, fmt.Errorf("failed to query period slots: %w", err)
	}
	switch {
	case !hasCurrentYear:
		out.Undecided = domain.PeriodNoCurrentYear
	case !hasAnySlot:
		// Free: no year or term holds a slot of this period here.
	case !dateInTerm:
		out.Undecided = domain.PeriodDateOutsideTerms
	case len(teachers) == 0:
		out.Undecided = domain.PeriodSlotOtherTermOrYear
	default:
		for _, teacherID := range teachers {
			out.Slots = append(out.Slots, domain.PeriodSlot{TeacherID: teacherID})
		}
	}
	return out, nil
}
