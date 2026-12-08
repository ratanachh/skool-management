package service

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/member/domain"
)

// -------------------------------------------------------------
// Performance Reviews
// -------------------------------------------------------------

func (s *MemberService) CreateReview(ctx context.Context, schoolID string, staffID string, dto CreateReviewDTO) (*domain.PerformanceReview, error) {
	_, err := s.repo.GetStaff(ctx, schoolID, staffID)
	if err != nil {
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
