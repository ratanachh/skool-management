package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/infrastructure"
	"github.com/ratanachh/skool-management/internal/finance/service"
	financeMigrations "github.com/ratanachh/skool-management/migrations/finance"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// concurrentEditors is how many updates race for the same row in each case below.
const concurrentEditors = 8

// TestFeeService_ConcurrentUpdatesNeverLoseADeactivation races one update that deactivates a row
// against several that rename it and leave is_active out, against real Postgres. Each update reads
// the row under SELECT ... FOR UPDATE inside its transaction, so the renames that commit after
// the deactivation build on it: the row always ends inactive.
func TestFeeService_ConcurrentUpdatesNeverLoseADeactivation(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, financeMigrations.MigrationFiles)
	defer cleanup()
	repo, err := infrastructure.NewPostgresFinanceRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresFinanceRepository() failed: %v", err)
	}
	fees := service.NewFeeService(repo, repo, outbox.NewStore())
	const schoolID = "tenant-fee-concurrency-001"
	warmPool(t, pool, 2*concurrentEditors)
	inactive := false

	tests := []struct {
		name   string
		seed   func(t *testing.T) string
		update func(id string, deactivate bool) error
		active func(t *testing.T, id string) bool
	}{
		{
			name: "fee structure",
			seed: func(t *testing.T) string {
				t.Helper()
				fs, err := fees.CreateFeeStructure(ctx, schoolID, service.CreateFeeStructureDTO{
					AcademicYearID: "year-2026", Name: "Tuition", FeeHeadType: domain.FeeHeadTuition, Amount: 500, Cycle: domain.FeeCycleTermly,
				})
				if err != nil {
					t.Fatalf("CreateFeeStructure() error: %v", err)
				}
				return fs.ID
			},
			update: func(id string, deactivate bool) error {
				dto := service.UpdateFeeStructureDTO{Name: "Tuition " + uuid.NewString()[:4], FeeHeadType: domain.FeeHeadTuition, Amount: 500, Cycle: domain.FeeCycleTermly, DueDayOffset: 14}
				if deactivate {
					dto.IsActive = &inactive
				}
				_, err := fees.UpdateFeeStructure(ctx, schoolID, id, dto)
				return err
			},
			active: func(t *testing.T, id string) bool {
				t.Helper()
				fs, err := repo.GetFeeStructure(ctx, schoolID, id)
				if err != nil {
					t.Fatalf("GetFeeStructure() error: %v", err)
				}
				return fs.IsActive
			},
		},
		{
			name: "student discount",
			seed: func(t *testing.T) string {
				t.Helper()
				d, err := fees.CreateStudentDiscount(ctx, schoolID, service.CreateStudentDiscountDTO{
					StudentID: "std-" + uuid.NewString()[:8], Name: "Merit", Type: domain.DiscountTypePercentage, Value: 10, Reason: domain.DiscountReasonMerit,
				})
				if err != nil {
					t.Fatalf("CreateStudentDiscount() error: %v", err)
				}
				return d.ID
			},
			update: func(id string, deactivate bool) error {
				dto := service.UpdateStudentDiscountDTO{Name: "Merit " + uuid.NewString()[:4], Type: domain.DiscountTypePercentage, Value: 10, Reason: domain.DiscountReasonMerit}
				if deactivate {
					dto.IsActive = &inactive
				}
				_, err := fees.UpdateStudentDiscount(ctx, schoolID, id, dto)
				return err
			},
			active: func(t *testing.T, id string) bool {
				t.Helper()
				d, err := repo.GetStudentDiscount(ctx, schoolID, id)
				if err != nil {
					t.Fatalf("GetStudentDiscount() error: %v", err)
				}
				return d.IsActive
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := tt.seed(t)
			// Editor 0 deactivates; the rest rename. Give the renames a head start on their reads.
			errs := runConcurrently(concurrentEditors, func(i int) error {
				if i == 0 {
					time.Sleep(time.Millisecond)
					return tt.update(id, true)
				}
				return tt.update(id, false)
			})
			for i, err := range errs {
				if err != nil {
					t.Fatalf("update %d error: %v", i, err)
				}
			}
			if tt.active(t, id) {
				t.Errorf("the %s is still active after %d concurrent updates; a rename wrote back the is_active it read before the deactivation", tt.name, concurrentEditors)
			}
		})
	}
}
