package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
)

// -------------------------------------------------------------
// Academic Years & Terms
// -------------------------------------------------------------

func (s *AcademicService) ListAcademicYears(ctx context.Context, schoolID string) ([]*domain.AcademicYear, error) {
	return s.repo.ListAcademicYears(ctx, schoolID)
}

func (s *AcademicService) GetAcademicYear(ctx context.Context, schoolID string, id string) (*domain.AcademicYear, error) {
	return s.repo.GetAcademicYear(ctx, schoolID, id)
}

func (s *AcademicService) GetActiveAcademicYear(ctx context.Context, schoolID string) (*domain.AcademicYear, error) {
	return s.repo.GetActiveAcademicYear(ctx, schoolID)
}

// CreateAcademicYear saves a year, and the terms sent with it, in one transaction under the calendar
// lock. Checks, in order: the year's name and dates, each term's name and dates, at most one current
// term, terms inside the year, the year name, year overlap, terms overlapping each other. The first
// failure answers and nothing is written.
func (s *AcademicService) CreateAcademicYear(ctx context.Context, schoolID string, dto CreateAcademicYearDTO) (*domain.AcademicYear, error) {
	now := time.Now()
	year := &domain.AcademicYear{
		ID:        uuid.New().String(),
		SchoolID:  schoolID,
		Name:      strings.TrimSpace(dto.Name),
		StartDate: dto.StartDate,
		EndDate:   dto.EndDate,
		IsCurrent: dto.IsCurrent,
		CreatedAt: now,
		UpdatedAt: now,
	}

	if err := year.Validate(); err != nil {
		return nil, err
	}
	terms, err := newYearTerms(year, dto.Terms, now)
	if err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := lockCalendar(ctx, txRepo, schoolID); err != nil {
			return err
		}
		if err := checkYearFree(ctx, txRepo, year); err != nil {
			return err
		}
		if err := checkTermsApart(terms); err != nil {
			return err
		}
		if err := insertAcademicYear(ctx, txRepo, year); err != nil {
			return err
		}
		for _, term := range termsByID(terms) {
			if err := insertAcademicTerm(ctx, txRepo, term); err != nil {
				return err
			}
		}
		if err := s.publish(ctx, tx, domain.EventAcademicYearCreated, schoolID, domain.AcademicYearChangedPayload{
			AcademicYearID: year.ID, SchoolID: schoolID, Name: year.Name, IsCurrent: dto.IsCurrent,
		}); err != nil {
			return err
		}
		for _, term := range termsByID(terms) {
			if err := s.publish(ctx, tx, domain.EventAcademicTermCreated, schoolID, domain.AcademicTermCreatedPayload{
				AcademicTermID: term.ID, SchoolID: schoolID, AcademicYearID: year.ID, Name: term.Name,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(terms) > 0 {
		year.Terms = terms
	}
	return year, nil
}

// newYearTerms builds and checks the terms sent with a new year, in start date order: their count,
// each term's name and dates, at most one current term, each inside the year. Overlap between them
// is checked later (checkTermsApart), after the year's own conflicts, to keep the check order.
func newYearTerms(year *domain.AcademicYear, dtos []CreateYearTermDTO, now time.Time) ([]*domain.AcademicTerm, error) {
	if len(dtos) > domain.MaxTermsPerYear {
		return nil, domain.ErrTooManyTerms
	}
	terms := make([]*domain.AcademicTerm, 0, len(dtos))
	current := 0
	for _, dto := range dtos {
		term := &domain.AcademicTerm{
			ID:             uuid.New().String(),
			SchoolID:       year.SchoolID,
			AcademicYearID: year.ID,
			Name:           strings.TrimSpace(dto.Name),
			StartDate:      dto.StartDate,
			EndDate:        dto.EndDate,
			ExamStartDate:  dto.ExamStartDate,
			ExamEndDate:    dto.ExamEndDate,
			IsCurrent:      dto.IsCurrent,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		if err := term.Validate(); err != nil {
			return nil, err
		}
		if term.IsCurrent {
			current++
		}
		terms = append(terms, term)
	}
	if current > 1 {
		return nil, domain.ErrOneCurrentTerm
	}
	for _, term := range terms {
		if !term.FitsIn(year) {
			return nil, domain.ErrTermOutsideYear
		}
	}
	sort.SliceStable(terms, func(i, j int) bool { return terms[i].StartDate.Before(terms[j].StartDate) })
	return terms, nil
}

// checkYearFree refuses a new year whose name another year of the school has (trimmed,
// case-insensitive), then one that shares a day with another year of the school. Run it in the
// transaction, after lockCalendar, so it sees every year the previous calendar writer committed.
func checkYearFree(ctx context.Context, repo domain.AcademicRepository, year *domain.AcademicYear) error {
	years, err := repo.ListAcademicYears(ctx, year.SchoolID)
	if err != nil {
		return fmt.Errorf("list the school's years: %w", err)
	}
	for _, other := range years {
		if other.ID != year.ID && other.SameName(year) {
			return domain.ErrDuplicateAcademicYear
		}
	}
	for _, other := range years {
		if other.ID != year.ID && other.Overlaps(year) {
			return domain.ErrYearOverlap
		}
	}
	return nil
}

// checkTermsApart refuses terms sent together that share a day.
func checkTermsApart(terms []*domain.AcademicTerm) error {
	for i, term := range terms {
		for _, other := range terms[i+1:] {
			if term.Overlaps(other) {
				return domain.ErrTermOverlap
			}
		}
	}
	return nil
}

// termsByID returns the terms in ascending ID order, the order calendar writers write rows in.
func termsByID(terms []*domain.AcademicTerm) []*domain.AcademicTerm {
	sorted := append([]*domain.AcademicTerm(nil), terms...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	return sorted
}

func (s *AcademicService) SetActiveAcademicYear(ctx context.Context, schoolID string, yearID string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := lockCalendar(ctx, txRepo, schoolID); err != nil {
			return err
		}
		if err := txRepo.SetActiveAcademicYear(ctx, schoolID, yearID); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventAcademicYearActivated, schoolID, domain.AcademicYearChangedPayload{
			AcademicYearID: yearID, SchoolID: schoolID, IsCurrent: true,
		})
	})
}

func (s *AcademicService) ListAcademicTerms(ctx context.Context, schoolID string, academicYearID string) ([]*domain.AcademicTerm, error) {
	return s.repo.ListAcademicTerms(ctx, schoolID, academicYearID)
}

func (s *AcademicService) CreateAcademicTerm(ctx context.Context, schoolID string, dto CreateTermDTO) (*domain.AcademicTerm, error) {
	term := &domain.AcademicTerm{
		ID:             uuid.New().String(),
		SchoolID:       schoolID,
		AcademicYearID: dto.AcademicYearID,
		Name:           strings.TrimSpace(dto.Name),
		StartDate:      dto.StartDate,
		EndDate:        dto.EndDate,
		ExamStartDate:  dto.ExamStartDate,
		ExamEndDate:    dto.ExamEndDate,
		IsCurrent:      dto.IsCurrent,
		CreatedAt:      time.Now(),
		UpdatedAt:      time.Now(),
	}

	if err := term.Validate(); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		// The calendar lock comes before the year's parent lock, so that two terms created together
		// are each checked against the other and only the last one stays current.
		if err := lockCalendar(ctx, txRepo, schoolID); err != nil {
			return err
		}
		if err := txRepo.LockParents(ctx, schoolID, domain.ParentRefs{AcademicYearID: term.AcademicYearID}); err != nil {
			return err
		}
		if err := checkTermFits(ctx, txRepo, term); err != nil {
			return err
		}
		if err := insertAcademicTerm(ctx, txRepo, term); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventAcademicTermCreated, schoolID, domain.AcademicTermCreatedPayload{
			AcademicTermID: term.ID, SchoolID: schoolID, AcademicYearID: term.AcademicYearID, Name: term.Name,
		})
	})
	if err != nil {
		return nil, err
	}
	return term, nil
}

// checkTermFits refuses a term that lies outside its academic year or shares a day with another
// term of that year. Run it in the transaction, after lockCalendar.
func checkTermFits(ctx context.Context, repo domain.AcademicRepository, term *domain.AcademicTerm) error {
	year, err := repo.GetAcademicYear(ctx, term.SchoolID, term.AcademicYearID)
	if err != nil {
		return err
	}
	if !term.FitsIn(year) {
		return domain.ErrTermOutsideYear
	}
	terms, err := repo.ListAcademicTerms(ctx, term.SchoolID, term.AcademicYearID)
	if err != nil {
		return fmt.Errorf("list the year's terms: %w", err)
	}
	for _, other := range terms {
		if other.ID != term.ID && term.Overlaps(other) {
			return domain.ErrTermOverlap
		}
	}
	return nil
}

// lockCalendar takes the school's calendar lock (domain.CalendarKey). Every writer of years and terms
// calls it first in its transaction, before any other lock.
func lockCalendar(ctx context.Context, txRepo domain.AcademicRepository, schoolID string) error {
	if err := txRepo.LockSchoolKey(ctx, schoolID, domain.CalendarKey); err != nil {
		return fmt.Errorf("lock the school calendar: %w", err)
	}
	return nil
}

// insertAcademicYear clears the school's current year before inserting a current one, so the school
// never has two (the last write wins). Run it under lockCalendar, in the same transaction.
func insertAcademicYear(ctx context.Context, txRepo domain.AcademicRepository, year *domain.AcademicYear) error {
	if year.IsCurrent {
		if err := txRepo.ClearCurrentAcademicYear(ctx, year.SchoolID); err != nil {
			return err
		}
	}
	return txRepo.CreateAcademicYear(ctx, year)
}

// insertAcademicTerm clears the year's current term before inserting a current one, so a year never
// has two (the last write wins). The school's current term is the current term of its current year.
// Run it under lockCalendar, in the same transaction.
func insertAcademicTerm(ctx context.Context, txRepo domain.AcademicRepository, term *domain.AcademicTerm) error {
	if term.IsCurrent {
		if err := txRepo.ClearCurrentAcademicTerm(ctx, term.SchoolID, term.AcademicYearID); err != nil {
			return err
		}
	}
	return txRepo.CreateAcademicTerm(ctx, term)
}
