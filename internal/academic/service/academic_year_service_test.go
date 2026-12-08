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
