package infrastructure

import (
	"context"
	"fmt"

	"github.com/ratanachh/skool-management/internal/member/domain"
)

// -------------------------------------------------------------
// Performance Reviews
// -------------------------------------------------------------

func (r *PostgresMemberRepository) CreateReview(ctx context.Context, review *domain.PerformanceReview) error {
	query := `
		INSERT INTO staff_reviews (
			id, school_id, staff_id, review_date, rating, reviewer_id, reviewer_name,
			comments, goals, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	`
	var reviewerID *string
	if review.ReviewerID != "" {
		reviewerID = &review.ReviewerID
	}

	_, err := r.db.Exec(ctx, query,
		review.ID, review.SchoolID, review.StaffID, review.ReviewDate,
		review.Rating, reviewerID, review.ReviewerName, review.Comments,
		review.Goals, review.CreatedAt, review.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert performance review: %w", err)
	}
	return nil
}

func (r *PostgresMemberRepository) ListReviews(ctx context.Context, schoolID string, staffID string) ([]*domain.PerformanceReview, error) {
	query := `
		SELECT 
			id, school_id, staff_id, review_date, rating, COALESCE(reviewer_id, ''),
			COALESCE(reviewer_name, ''), COALESCE(comments, ''), COALESCE(goals, ''),
			created_at, updated_at
		FROM staff_reviews
		WHERE school_id = $1
		  AND (staff_id = $2 OR $2 = '')
		ORDER BY review_date DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, staffID)
	if err != nil {
		return nil, fmt.Errorf("failed to list performance reviews: %w", err)
	}
	defer rows.Close()

	var list []*domain.PerformanceReview
	for rows.Next() {
		var pr domain.PerformanceReview
		if err := rows.Scan(
			&pr.ID, &pr.SchoolID, &pr.StaffID, &pr.ReviewDate, &pr.Rating,
			&pr.ReviewerID, &pr.ReviewerName, &pr.Comments, &pr.Goals,
			&pr.CreatedAt, &pr.UpdatedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, &pr)
	}
	return list, nil
}
