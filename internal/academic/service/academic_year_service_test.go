package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
)

func TestAcademicService_AcademicYearFlow(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Create Academic Year
	start := time.Date(2025, 9, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	yearDTO := service.CreateAcademicYearDTO{
		Name:      "2025-2026 Academic Year",
		StartDate: start,
		EndDate:   end,
		IsCurrent: true,
	}

	year, err := svc.CreateAcademicYear(ctx, schoolID, yearDTO)
	if err != nil {
		t.Fatalf("CreateAcademicYear() failed: %v", err)
	}

	if year.Name != "2025-2026 Academic Year" {
		t.Errorf("Expected year name '2025-2026 Academic Year', got '%s'", year.Name)
	}

	// 2. Active Year check
	activeYear, err := svc.GetActiveAcademicYear(ctx, schoolID)
	if err != nil || activeYear.ID != year.ID {
		t.Fatalf("Expected active year %s, got %v (err: %v)", year.ID, activeYear, err)
	}

	// 3. Unhappy flow: End date before start date
	invalidYearDTO := service.CreateAcademicYearDTO{
		Name:      "Invalid Year",
		StartDate: end,
		EndDate:   start, // Reversed
	}
	_, err = svc.CreateAcademicYear(ctx, schoolID, invalidYearDTO)
	if !errors.Is(err, domain.ErrInvalidDateRange) {
		t.Errorf("Expected ErrInvalidDateRange, got %v", err)
	}
}

// Every calendar writer takes the school's calendar lock, and only that key.
func TestCalendarWritersTakeTheCalendarLock(t *testing.T) {
	t.Parallel()
	day := func(s string) time.Time {
		d, _ := time.Parse("2006-01-02", s)
		return d
	}
	tests := []struct {
		name  string
		write func(ctx context.Context, svc *service.AcademicService, yearID string) error
	}{
		{"create year", func(ctx context.Context, svc *service.AcademicService, _ string) error {
			_, err := svc.CreateAcademicYear(ctx, "s", service.CreateAcademicYearDTO{Name: "New", StartDate: day("2030-01-01"), EndDate: day("2030-12-31")})
			return err
		}},
		{"create term", func(ctx context.Context, svc *service.AcademicService, yearID string) error {
			_, err := svc.CreateAcademicTerm(ctx, "s", service.CreateTermDTO{AcademicYearID: yearID, Name: "T", StartDate: day("2026-09-01"), EndDate: day("2026-12-31")})
			return err
		}},
		{"set-active", func(ctx context.Context, svc *service.AcademicService, yearID string) error {
			return svc.SetActiveAcademicYear(ctx, "s", yearID)
		}},
		{"demo seed", func(ctx context.Context, svc *service.AcademicService, _ string) error {
			return svc.SyncInitialAcademicStructures(ctx, "seed")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockAcademicRepository()
			repo.years["y"] = &domain.AcademicYear{ID: "y", SchoolID: "s", Name: "Y", StartDate: day("2026-09-01"), EndDate: day("2027-08-31")}
			if err := tt.write(context.Background(), newAcademicServiceForTest(repo), "y"); err != nil {
				t.Fatal(err)
			}
			if len(repo.lockedKeys) != 1 || repo.lockedKeys[0] != domain.CalendarKey {
				t.Errorf("locked %v, want [%s]", repo.lockedKeys, domain.CalendarKey)
			}
		})
	}
}

// Creating a current year or term clears the one before it, in the same scope only: a school has one
// current year, and each year one current term.
func TestCreateCurrent_ClearsThePreviousCurrentInItsScope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	day := func(s string) time.Time {
		d, _ := time.Parse("2006-01-02", s)
		return d
	}
	repo := newMockAcademicRepository()
	repo.years["old"] = &domain.AcademicYear{ID: "old", SchoolID: "s", Name: "Old", StartDate: day("2025-09-01"), EndDate: day("2026-08-31"), IsCurrent: true}
	repo.years["other"] = &domain.AcademicYear{ID: "other", SchoolID: "other", Name: "Other", StartDate: day("2025-09-01"), EndDate: day("2026-08-31"), IsCurrent: true}
	repo.terms["old-t"] = &domain.AcademicTerm{ID: "old-t", SchoolID: "s", AcademicYearID: "old", Name: "T", StartDate: day("2025-09-01"), EndDate: day("2025-12-31"), IsCurrent: true}
	svc := newAcademicServiceForTest(repo)

	year, err := svc.CreateAcademicYear(ctx, "s", service.CreateAcademicYearDTO{Name: "New", StartDate: day("2026-09-01"), EndDate: day("2027-08-31"), IsCurrent: true})
	if err != nil {
		t.Fatal(err)
	}
	first, err := svc.CreateAcademicTerm(ctx, "s", service.CreateTermDTO{AcademicYearID: year.ID, Name: "T1", StartDate: day("2026-09-01"), EndDate: day("2026-12-31"), IsCurrent: true})
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.CreateAcademicTerm(ctx, "s", service.CreateTermDTO{AcademicYearID: year.ID, Name: "T2", StartDate: day("2027-01-01"), EndDate: day("2027-04-30"), IsCurrent: true})
	if err != nil {
		t.Fatal(err)
	}

	for id, want := range map[string]bool{"old": false, year.ID: true, "other": true} {
		if got := repo.years[id].IsCurrent; got != want {
			t.Errorf("year %s current = %v, want %v", id, got, want)
		}
	}
	for id, want := range map[string]bool{"old-t": true, first.ID: false, second.ID: true} {
		if got := repo.terms[id].IsCurrent; got != want {
			t.Errorf("term %s current = %v, want %v", id, got, want)
		}
	}
}

// Set-active of an unknown or another school's year is not found and leaves every current year as it was.
func TestSetActiveAcademicYear_UnknownOrForeignIDChangesNothing(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"missing", "other-year"} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			repo := newMockAcademicRepository()
			repo.years["mine"] = &domain.AcademicYear{ID: "mine", SchoolID: "s", IsCurrent: true}
			repo.years["other-year"] = &domain.AcademicYear{ID: "other-year", SchoolID: "other", IsCurrent: true}
			err := newAcademicServiceForTest(repo).SetActiveAcademicYear(context.Background(), "s", id)
			if !errors.Is(err, domain.ErrAcademicYearNotFound) {
				t.Errorf("err = %v, want not found", err)
			}
			if !repo.years["mine"].IsCurrent || !repo.years["other-year"].IsCurrent {
				t.Error("a current year was cleared")
			}
		})
	}
}
