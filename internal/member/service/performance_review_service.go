package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
)

// -------------------------------------------------------------
// Performance Reviews
// -------------------------------------------------------------

// CreateReview records a performance review of staffID. The reviewer is dto.ReviewerID, which
// the handler sets to the caller; nobody may review their own staff record (domain.ErrSelfDecision).
func (s *MemberService) CreateReview(ctx context.Context, schoolID string, staffID string, dto CreateReviewDTO) (*domain.PerformanceReview, error) {
	if dto.ReviewerID == "" {
		return nil, apperr.New("the reviewer is required")
	}
	subject, err := s.repo.GetStaff(ctx, schoolID, staffID)
	if err != nil {
		return nil, err
	}
	if subject.UserID != "" && subject.UserID == dto.ReviewerID {
		return nil, domain.ErrSelfDecision
	}
	dto.ReviewerName = ""
	reviewer, err := s.repo.GetStaffByUserID(ctx, schoolID, dto.ReviewerID)
	switch {
	case err == nil:
		dto.ReviewerName = strings.TrimSpace(reviewer.FirstName + " " + reviewer.LastName)
	case !errors.Is(err, domain.ErrStaffNotFound):
		return nil, err
	}

	if dto.ReviewDate.IsZero() {
		dto.ReviewDate = time.Now()
	}

	review := &domain.PerformanceReview{
		ID:           uuid.New().String(),
		SchoolID:     schoolID,
		StaffID:      staffID,
		ReviewDate:   dto.ReviewDate,
		Rating:       dto.Rating,
		ReviewerID:   dto.ReviewerID,
		ReviewerName: dto.ReviewerName,
		Comments:     dto.Comments,
		Goals:        dto.Goals,
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	}

	if err := review.Validate(); err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.CreateReview(ctx, review); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStaffReviewCreated, schoolID, domain.StaffReviewCreatedPayload{
			ReviewID: review.ID, StaffID: staffID, Rating: review.Rating, ReviewerID: review.ReviewerID,
		})
	})
	if err != nil {
		return nil, err
	}
	return review, nil
}

func (s *MemberService) ListReviews(ctx context.Context, schoolID string, staffID string) ([]*domain.PerformanceReview, error) {
	return s.repo.ListReviews(ctx, schoolID, staffID)
}
