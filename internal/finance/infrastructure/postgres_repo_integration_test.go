package infrastructure_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/infrastructure"
	financeMigrations "github.com/ratanachh/skool-management/migrations/finance"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

const (
	schoolA = "tenant-greenwood-uuid-001"
	schoolB = "tenant-riverside-uuid-002"
	yearID  = "year-2026"
)

// TestMain stops the package's shared PostgreSQL container once its tests have run.
func TestMain(m *testing.M) { testutil.Main(m) }

// newTestRepo returns a repository on a fresh, migrated PostgreSQL database.
func newTestRepo(t *testing.T) *infrastructure.PostgresFinanceRepository {
	t.Helper()
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, financeMigrations.MigrationFiles)
	t.Cleanup(cleanup)
	repo, err := infrastructure.NewPostgresFinanceRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresFinanceRepository() error: %v", err)
	}
	return repo
}

// day returns midnight UTC of the given date, matching how a DATE column reads back.
func day(year int, month time.Month, d int) time.Time {
	return time.Date(year, month, d, 0, 0, 0, 0, time.UTC)
}

// newInvoice builds a valid PENDING invoice of one 1000.00 tuition line for schoolID.
func newInvoice(id string, schoolID string, studentID string, period string) *domain.Invoice {
	now := time.Now()
	inv := &domain.Invoice{
		ID: id, SchoolID: schoolID, StudentID: studentID, StudentName: "Alex Morgan",
		ClassID: "cls-g10", ClassName: "Grade 10", GuardianName: "Robert Morgan", GuardianPhone: "+1-555-0192",
		AcademicYearID: yearID, PeriodLabel: period, IssueDate: day(2026, 9, 1), DueDate: day(2026, 9, 15),
		Status:    domain.InvoiceStatusPending,
		LineItems: []domain.InvoiceLineItem{{FeeHeadType: domain.FeeHeadTuition, Description: "Tuition", Amount: 1000}},
		CreatedAt: now, UpdatedAt: now,
	}
	inv.RecalculateTotals()
	return inv
}

func mustCreateInvoice(t *testing.T, repo *infrastructure.PostgresFinanceRepository, inv *domain.Invoice) {
	t.Helper()
	if err := repo.CreateInvoice(context.Background(), inv); err != nil {
		t.Fatalf("CreateInvoice(%s) error: %v", inv.ID, err)
	}
}

func TestNewPostgresFinanceRepository_RejectsANilPool(t *testing.T) {
	t.Parallel()
	if _, err := infrastructure.NewPostgresFinanceRepository(nil); err == nil {
		t.Fatal("NewPostgresFinanceRepository(nil) returned no error")
	}
}

func TestPostgresFinanceRepository_RunInTx(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	errBoom := errors.New("boom")

	tests := []struct {
		name       string
		id         string
		fnErr      error
		wantStored bool
	}{
		{name: "commits every write when fn succeeds", id: "inv-commit", wantStored: true},
		{name: "rolls back every write and returns fn's error", id: "inv-rollback", fnErr: errBoom, wantStored: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv := newInvoice(tt.id, schoolA, "std-"+tt.id, "Term 1")
			err := repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error {
				if tx == nil {
					t.Error("RunInTx handed fn a nil transaction")
				}
				if err := txRepo.CreateInvoice(ctx, inv); err != nil {
					return err
				}
				inv.AmountPaid = 400
				inv.RecalculateTotals()
				if err := txRepo.UpdateInvoice(ctx, inv); err != nil {
					return err
				}
				return tt.fnErr
			})
			if !errors.Is(err, tt.fnErr) {
				t.Fatalf("RunInTx() error = %v, want %v", err, tt.fnErr)
			}
			got, getErr := repo.GetInvoice(ctx, schoolA, tt.id)
			if stored := getErr == nil; stored != tt.wantStored {
				t.Fatalf("invoice stored = %v, want %v (get error: %v)", stored, tt.wantStored, getErr)
			}
			if tt.wantStored && (got.AmountPaid != 400 || got.AmountDue != 600 || len(got.LineItems) != 1) {
				t.Errorf("committed invoice paid=%v due=%v items=%d, want 400, 600, 1", got.AmountPaid, got.AmountDue, len(got.LineItems))
			}
		})
	}
}
