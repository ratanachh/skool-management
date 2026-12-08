package infrastructure_test

import (
	"context"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/infrastructure"
	academicMigrations "github.com/ratanachh/skool-management/migrations/academic"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// ListSubjectsByIDs is tenant-scoped in SQL: asking with school A's tenant for school B's subject
// returns nothing, even when the ID is known.
func TestPostgresListSubjectsByIDs_TenantScoped(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, academicMigrations.MigrationFiles)
	defer cleanup()

	repo, err := infrastructure.NewPostgresAcademicRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAcademicRepository() failed: %v", err)
	}
	now := time.Now().UTC()
	for _, s := range []*domain.Subject{
		{ID: "sub-a-math", SchoolID: "school-a", Code: "MATH", Name: "Mathematics"},
		{ID: "sub-a-sci", SchoolID: "school-a", Code: "SCI", Name: "Science"},
		{ID: "sub-b-math", SchoolID: "school-b", Code: "MATH", Name: "Maths of B"},
	} {
		s.Type, s.CreditHours, s.WeeklyPeriods, s.PassMarks, s.MaxMarks = domain.SubjectTypeCore, 1, 1, 40, 100
		s.CreatedAt, s.UpdatedAt = now, now
		if err := repo.CreateSubject(ctx, s); err != nil {
			t.Fatalf("CreateSubject(%s): %v", s.ID, err)
		}
	}

	tests := []struct {
		name     string
		schoolID string
		ids      []string
		want     []string
	}{
		{name: "own subjects", schoolID: "school-a", ids: []string{"sub-a-math", "sub-a-sci"}, want: []string{"sub-a-math", "sub-a-sci"}},
		{name: "another school's subject is not returned", schoolID: "school-a", ids: []string{"sub-b-math"}, want: nil},
		{name: "mixed ids keep only the tenant's", schoolID: "school-a", ids: []string{"sub-a-math", "sub-b-math", "missing"}, want: []string{"sub-a-math"}},
		{name: "school B sees only its own", schoolID: "school-b", ids: []string{"sub-a-math", "sub-b-math"}, want: []string{"sub-b-math"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := repo.ListSubjectsByIDs(ctx, tt.schoolID, tt.ids)
			if err != nil {
				t.Fatalf("ListSubjectsByIDs: %v", err)
			}
			if got == nil {
				t.Fatal("got nil, want a non-nil list")
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %d subjects, want %v", len(got), tt.want)
			}
			for i, s := range got {
				if s.SchoolID != tt.schoolID {
					t.Errorf("subject %s belongs to %s, want %s", s.ID, s.SchoolID, tt.schoolID)
				}
				if s.ID != tt.want[i] {
					t.Errorf("subject[%d] = %s, want %s", i, s.ID, tt.want[i])
				}
			}
		})
	}
}
