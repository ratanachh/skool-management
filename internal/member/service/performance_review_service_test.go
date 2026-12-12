package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/service"
)

func TestMemberService_CreateReview(t *testing.T) {
	ctx := context.Background()
	const schoolID, otherSchool = "tenant-greenwood-uuid-001", "tenant-riverside-uuid-002"
	repo := newMockMemberRepository()
	svc := newMemberServiceForTest(repo)
	staff, err := svc.CreateStaff(ctx, schoolID, service.CreateStaffDTO{FirstName: "Rev", LastName: "Iewed", Email: "rev@example.com"})
	if err != nil {
		t.Fatalf("CreateStaff: %v", err)
	}
	foreign, err := svc.CreateStaff(ctx, otherSchool, service.CreateStaffDTO{FirstName: "Far", LastName: "Away", Email: "far@example.com"})
	if err != nil {
		t.Fatalf("CreateStaff: %v", err)
	}
	reviewDay := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name     string
		school   string
		staffID  string
		dto      service.CreateReviewDTO
		wantErr  error
		wantDate time.Time
	}{
		{name: "a review with a date keeps it", school: schoolID, staffID: staff.ID, dto: service.CreateReviewDTO{Rating: 4, ReviewDate: reviewDay, Comments: "good"}, wantDate: reviewDay},
		{name: "a review without a date is dated today", school: schoolID, staffID: staff.ID, dto: service.CreateReviewDTO{Rating: 3}},
		{name: "rating out of range", school: schoolID, staffID: staff.ID, dto: service.CreateReviewDTO{Rating: 0}, wantErr: domain.ErrInvalidReviewRating},
		{name: "unknown staff member", school: schoolID, staffID: "stf-missing", dto: service.CreateReviewDTO{Rating: 3}, wantErr: domain.ErrStaffNotFound},
		{name: "another school's staff member", school: schoolID, staffID: foreign.ID, dto: service.CreateReviewDTO{Rating: 3}, wantErr: domain.ErrStaffNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			review, err := svc.CreateReview(ctx, tt.school, tt.staffID, withReviewer(tt.dto))
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				return
			}
			if review.SchoolID != tt.school || review.StaffID != tt.staffID || review.ID == "" {
				t.Errorf("review = %+v", review)
			}
			if !tt.wantDate.IsZero() && !review.ReviewDate.Equal(tt.wantDate) {
				t.Errorf("review date = %v, want %v", review.ReviewDate, tt.wantDate)
			}
			if tt.wantDate.IsZero() && time.Since(review.ReviewDate) > time.Minute {
				t.Errorf("review date = %v, want today", review.ReviewDate)
			}
		})
	}

	t.Run("reviews list per staff member and school", func(t *testing.T) {
		list, err := svc.ListReviews(ctx, schoolID, staff.ID)
		if err != nil || len(list) != 2 {
			t.Errorf("ListReviews = %d, %v; want 2", len(list), err)
		}
		if list, _ := svc.ListReviews(ctx, otherSchool, staff.ID); len(list) != 0 {
			t.Errorf("another school lists %d reviews of this staff member", len(list))
		}
	})
}

func TestMemberService_CreateReviewPublishesOneEvent(t *testing.T) {
	ctx := context.Background()
	repo := newMockMemberRepository()
	appender := &mockOutboxAppender{}
	svc := service.NewMemberService(repo, &mockTxRunner{repo: repo}, appender)
	staff, err := svc.CreateStaff(ctx, "sch", service.CreateStaffDTO{FirstName: "A", LastName: "B", Email: "a@b.c"})
	if err != nil {
		t.Fatalf("CreateStaff: %v", err)
	}
	before := len(appender.events())
	if _, err := svc.CreateReview(ctx, "sch", staff.ID, service.CreateReviewDTO{ReviewerID: "test-admin", Rating: 5}); err != nil {
		t.Fatalf("CreateReview: %v", err)
	}
	events := appender.events()[before:]
	if len(events) != 1 || events[0].Type != domain.EventStaffReviewCreated {
		t.Errorf("events = %+v, want one %s", events, domain.EventStaffReviewCreated)
	}
}
