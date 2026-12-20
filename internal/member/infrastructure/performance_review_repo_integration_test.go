package infrastructure_test

import (
	"context"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
)

func TestPostgresPerformanceReviewRepository_SchoolScoping(t *testing.T) {
	repo := newMemberRepo(t)
	ctx := context.Background()
	const schoolA, schoolB = "review-school-a", "review-school-b"
	addStaff(t, repo, "rv-stf-a", schoolA, "", "Science")
	addStaff(t, repo, "rv-stf-a2", schoolA, "", "Arts")
	addStaff(t, repo, "rv-stf-b", schoolB, "", "Science")

	add := func(id string, school string, staffID string, rating int) error {
		now := time.Now()
		return repo.CreateReview(ctx, &domain.PerformanceReview{
			ID: id, SchoolID: school, StaffID: staffID, ReviewDate: now, Rating: rating,
			ReviewerID: "admin", ReviewerName: "Admin", Comments: "comment " + id, Goals: "goal", CreatedAt: now, UpdatedAt: now,
		})
	}
	for _, r := range []struct {
		id, school, staff string
	}{{"rv-a1", schoolA, "rv-stf-a"}, {"rv-a2", schoolA, "rv-stf-a2"}, {"rv-b1", schoolB, "rv-stf-b"}} {
		if err := add(r.id, r.school, r.staff, 4); err != nil {
			t.Fatalf("CreateReview(%s): %v", r.id, err)
		}
	}

	tests := []struct {
		name    string
		school  string
		staffID string
		wantIDs []string
	}{
		{name: "one staff member's reviews", school: schoolA, staffID: "rv-stf-a", wantIDs: []string{"rv-a1"}},
		{name: "the whole school", school: schoolA, staffID: "", wantIDs: []string{"rv-a1", "rv-a2"}},
		{name: "another school's staff shows nothing", school: schoolA, staffID: "rv-stf-b"},
		{name: "blank school shows nothing", school: "", staffID: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list, err := repo.ListReviews(ctx, tt.school, tt.staffID)
			if err != nil {
				t.Fatalf("ListReviews: %v", err)
			}
			got := map[string]bool{}
			for _, r := range list {
				got[r.ID] = true
				if r.SchoolID != tt.school {
					t.Errorf("review %s of school %s listed for %s", r.ID, r.SchoolID, tt.school)
				}
			}
			if len(got) != len(tt.wantIDs) {
				t.Errorf("got %v, want %v", got, tt.wantIDs)
			}
			for _, id := range tt.wantIDs {
				if !got[id] {
					t.Errorf("missing %s", id)
				}
			}
		})
	}

	t.Run("a rating outside one to five is refused by the database", func(t *testing.T) {
		if err := add("rv-bad", schoolA, "rv-stf-a", 9); err == nil {
			t.Errorf("CreateReview accepted rating 9")
		}
	})
}
