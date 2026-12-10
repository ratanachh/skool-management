package service

import (
	"context"
	"fmt"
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

func (s *AcademicService) CreateAcademicYear(ctx context.Context, schoolID string, dto CreateAcademicYearDTO) (*domain.AcademicYear, error) {
	year := &domain.AcademicYear{
		ID:        uuid.New().String(),
		SchoolID:  schoolID,
		Name:      strings.TrimSpace(dto.Name),
		StartDate: dto.StartDate,
		EndDate:   dto.EndDate,
		IsCurrent: dto.IsCurrent,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	if err := year.Validate(); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
		if err := txRepo.CreateAcademicYear(ctx, year); err != nil {
			return err
		}
		if dto.IsCurrent {
			if err := txRepo.SetActiveAcademicYear(ctx, schoolID, year.ID); err != nil {
				return err
			}
		}
		return s.publish(ctx, tx, domain.EventAcademicYearCreated, schoolID, domain.AcademicYearChangedPayload{
			AcademicYearID: year.ID, SchoolID: schoolID, Name: year.Name, IsCurrent: dto.IsCurrent,
		})
	})
	if err != nil {
		return nil, err
	}
	return year, nil
}

func (s *AcademicService) SetActiveAcademicYear(ctx context.Context, schoolID string, yearID string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error {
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
		if err := txRepo.LockParents(ctx, schoolID, domain.ParentRefs{AcademicYearID: term.AcademicYearID}); err != nil {
			return err
		}
		// One term change per year at a time, so that two terms created together are each checked
		// against the other.
		if err := txRepo.LockSchoolKey(ctx, schoolID, domain.AcademicTermsKey(term.AcademicYearID)); err != nil {
			return err
		}
		if err := checkTermFits(ctx, txRepo, term); err != nil {
			return err
		}
		if err := txRepo.CreateAcademicTerm(ctx, term); err != nil {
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
// term of that year. Run it in the transaction, after LockSchoolKey(AcademicTermsKey).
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
