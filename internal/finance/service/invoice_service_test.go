package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
)

// mockTxRunner runs fn against the wrapped mockFinanceRepository with a nil pgx.Tx. It snapshots
// repo state before fn and restores it on error — real rollback semantics — matching how a real
// Postgres transaction behaves, in case any wired method ever comes to depend on it.
type mockTxRunner struct {
	repo *mockFinanceRepository
}

func (r *mockTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.FinanceRepository, tx pgx.Tx) error) error {
	restore := r.repo.snapshot()
	if err := fn(ctx, r.repo, nil); err != nil {
		restore()
		return err
	}
	return nil
}

// mockOutboxAppender records every event a service method appends.
type mockOutboxAppender struct {
	mu       sync.Mutex
	appended []eventbus.Event
}

func (o *mockOutboxAppender) Append(_ context.Context, _ pgx.Tx, evt eventbus.Event) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.appended = append(o.appended, evt)
	return nil
}

// newTxRunner and newOutboxAppender are tiny convenience constructors so call sites read
// `service.NewFeeService(repo, newTxRunner(repo), newOutboxAppender())`.
func newTxRunner(repo *mockFinanceRepository) *mockTxRunner { return &mockTxRunner{repo: repo} }
func newOutboxAppender() *mockOutboxAppender                { return &mockOutboxAppender{} }

// -------------------------------------------------------------
// In-Memory Mock Repository
// -------------------------------------------------------------

type mockFinanceRepository struct {
	mu            sync.RWMutex
	feeStructures map[string]*domain.FeeStructure
	discounts     map[string]*domain.StudentDiscount
	invoices      map[string]*domain.Invoice
	payments      map[string]*domain.Payment
	reminderLogs  map[string]*domain.FeeReminderLog
}

func newMockFinanceRepository() *mockFinanceRepository {
	return &mockFinanceRepository{
		feeStructures: make(map[string]*domain.FeeStructure),
		discounts:     make(map[string]*domain.StudentDiscount),
		invoices:      make(map[string]*domain.Invoice),
		payments:      make(map[string]*domain.Payment),
		reminderLogs:  make(map[string]*domain.FeeReminderLog),
	}
}

// snapshot copies every map's current pointers (not the pointed-to structs — every mutating
// method below already replaces map entries with a fresh copy rather than mutating in place, so
// a shallow map copy is a faithful point-in-time snapshot) and returns a closure that restores
// them, giving mockTxRunner real rollback-on-error semantics.
func (m *mockFinanceRepository) snapshot() func() {
	m.mu.Lock()
	defer m.mu.Unlock()
	feeStructures := make(map[string]*domain.FeeStructure, len(m.feeStructures))
	maps.Copy(feeStructures, m.feeStructures)
	discounts := make(map[string]*domain.StudentDiscount, len(m.discounts))
	maps.Copy(discounts, m.discounts)
	invoices := make(map[string]*domain.Invoice, len(m.invoices))
	maps.Copy(invoices, m.invoices)
	payments := make(map[string]*domain.Payment, len(m.payments))
	maps.Copy(payments, m.payments)
	reminderLogs := make(map[string]*domain.FeeReminderLog, len(m.reminderLogs))
	maps.Copy(reminderLogs, m.reminderLogs)
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.feeStructures = feeStructures
		m.discounts = discounts
		m.invoices = invoices
		m.payments = payments
		m.reminderLogs = reminderLogs
	}
}

func (m *mockFinanceRepository) CreateFeeStructure(ctx context.Context, fs *domain.FeeStructure) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *fs
	m.feeStructures[fs.ID] = &cp
	return nil
}

func (m *mockFinanceRepository) GetFeeStructure(ctx context.Context, schoolID string, id string) (*domain.FeeStructure, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	fs, ok := m.feeStructures[id]
	if !ok || (schoolID != "" && fs.SchoolID != schoolID) {
		return nil, domain.ErrFeeStructureNotFound
	}
	cp := *fs
	return &cp, nil
}

// GetFeeStructureForUpdate takes no row lock in memory; see GetInvoiceForUpdate.
func (m *mockFinanceRepository) GetFeeStructureForUpdate(ctx context.Context, schoolID string, id string) (*domain.FeeStructure, error) {
	return m.GetFeeStructure(ctx, schoolID, id)
}

func (m *mockFinanceRepository) ListFeeStructures(ctx context.Context, schoolID string, academicYearID string, classID string, activeOnly bool) ([]*domain.FeeStructure, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.FeeStructure
	for _, fs := range m.feeStructures {
		if (fs.SchoolID == schoolID || schoolID == "") &&
			(fs.AcademicYearID == academicYearID || academicYearID == "") &&
			(fs.ClassID == classID || classID == "") &&
			(fs.IsActive || !activeOnly) {
			cp := *fs
			list = append(list, &cp)
		}
	}
	return list, nil
}

func (m *mockFinanceRepository) UpdateFeeStructure(ctx context.Context, fs *domain.FeeStructure) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.feeStructures[fs.ID]
	if !ok || (fs.SchoolID != "" && existing.SchoolID != fs.SchoolID) {
		return domain.ErrFeeStructureNotFound
	}
	cp := *fs
	m.feeStructures[fs.ID] = &cp
	return nil
}

func (m *mockFinanceRepository) DeleteFeeStructure(ctx context.Context, schoolID string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	fs, ok := m.feeStructures[id]
	if !ok || (schoolID != "" && fs.SchoolID != schoolID) {
		return domain.ErrFeeStructureNotFound
	}
	delete(m.feeStructures, id)
	return nil
}

func (m *mockFinanceRepository) CreateStudentDiscount(ctx context.Context, d *domain.StudentDiscount) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *d
	m.discounts[d.ID] = &cp
	return nil
}

func (m *mockFinanceRepository) GetStudentDiscount(ctx context.Context, schoolID string, id string) (*domain.StudentDiscount, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	d, ok := m.discounts[id]
	if !ok || (schoolID != "" && d.SchoolID != schoolID) {
		return nil, domain.ErrStudentDiscountNotFound
	}
	cp := *d
	return &cp, nil
}

// GetStudentDiscountForUpdate takes no row lock in memory; see GetInvoiceForUpdate.
func (m *mockFinanceRepository) GetStudentDiscountForUpdate(ctx context.Context, schoolID string, id string) (*domain.StudentDiscount, error) {
	return m.GetStudentDiscount(ctx, schoolID, id)
}

func (m *mockFinanceRepository) ListStudentDiscounts(ctx context.Context, schoolID string, studentID string, activeOnly bool) ([]*domain.StudentDiscount, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.StudentDiscount
	for _, d := range m.discounts {
		if (d.SchoolID == schoolID || schoolID == "") &&
			(d.StudentID == studentID || studentID == "") &&
			(d.IsActive || !activeOnly) {
			cp := *d
			list = append(list, &cp)
		}
	}
	return list, nil
}

func (m *mockFinanceRepository) UpdateStudentDiscount(ctx context.Context, d *domain.StudentDiscount) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.discounts[d.ID]
	if !ok || (d.SchoolID != "" && existing.SchoolID != d.SchoolID) {
		return domain.ErrStudentDiscountNotFound
	}
	cp := *d
	m.discounts[d.ID] = &cp
	return nil
}

func (m *mockFinanceRepository) DeleteStudentDiscount(ctx context.Context, schoolID string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.discounts[id]
	if !ok || (schoolID != "" && d.SchoolID != schoolID) {
		return domain.ErrStudentDiscountNotFound
	}
	delete(m.discounts, id)
	return nil
}

func (m *mockFinanceRepository) CreateInvoice(ctx context.Context, inv *domain.Invoice) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *inv
	m.invoices[inv.ID] = &cp
	return nil
}

// GetInvoiceForUpdate has no row lock to take in memory; mockTxRunner's snapshot/rollback is the
// only transaction behaviour the unit tests need. Locking is proven against real Postgres.
func (m *mockFinanceRepository) GetInvoiceForUpdate(ctx context.Context, schoolID string, id string) (*domain.Invoice, error) {
	return m.GetInvoice(ctx, schoolID, id)
}

func (m *mockFinanceRepository) GetInvoice(ctx context.Context, schoolID string, id string) (*domain.Invoice, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inv, ok := m.invoices[id]
	if !ok || (schoolID != "" && inv.SchoolID != schoolID) {
		return nil, domain.ErrInvoiceNotFound
	}
	cp := *inv
	return &cp, nil
}

func (m *mockFinanceRepository) ListInvoices(ctx context.Context, schoolID string, studentID string, classID string, status string) ([]*domain.Invoice, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Invoice
	for _, inv := range m.invoices {
		if (inv.SchoolID == schoolID || schoolID == "") &&
			(inv.StudentID == studentID || studentID == "") &&
			(inv.ClassID == classID || classID == "") &&
			(string(inv.Status) == status || status == "") {
			cp := *inv
			list = append(list, &cp)
		}
	}
	return list, nil
}

func (m *mockFinanceRepository) UpdateInvoice(ctx context.Context, inv *domain.Invoice) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.invoices[inv.ID]
	if !ok || (inv.SchoolID != "" && existing.SchoolID != inv.SchoolID) {
		return domain.ErrInvoiceNotFound
	}
	cp := *inv
	m.invoices[inv.ID] = &cp
	return nil
}

func (m *mockFinanceRepository) ExistsInvoiceForPeriod(ctx context.Context, schoolID string, studentID string, academicYearID string, periodLabel string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, inv := range m.invoices {
		if inv.SchoolID == schoolID && inv.StudentID == studentID && inv.AcademicYearID == academicYearID && inv.PeriodLabel == periodLabel {
			return true, nil
		}
	}
	return false, nil
}

func (m *mockFinanceRepository) ListOverdueCandidates(ctx context.Context, schoolID string, asOf time.Time) ([]*domain.Invoice, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Invoice
	for _, inv := range m.invoices {
		if (inv.SchoolID == schoolID || schoolID == "") &&
			(inv.Status == domain.InvoiceStatusPending || inv.Status == domain.InvoiceStatusPartiallyPaid || inv.Status == domain.InvoiceStatusOverdue) &&
			inv.AmountDue > 0 {
			cp := *inv
			list = append(list, &cp)
		}
	}
	return list, nil
}

func (m *mockFinanceRepository) ListDefaulters(ctx context.Context, schoolID string, classID string, minDaysOverdue int, asOf time.Time) ([]*domain.DefaulterEntry, error) {
	return nil, nil
}

func (m *mockFinanceRepository) GetCollectionSummary(ctx context.Context, schoolID string, startDate string, endDate string) (*domain.CollectionSummary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	summary := &domain.CollectionSummary{SchoolID: schoolID, StartDate: startDate, EndDate: endDate}
	for _, inv := range m.invoices {
		if inv.SchoolID != schoolID {
			continue
		}
		summary.TotalInvoiced += inv.TotalAmount
		summary.TotalOutstanding += inv.AmountDue
		summary.TotalDiscounts += inv.DiscountTotal
		summary.TotalLateFines += inv.LateFineTotal
		summary.InvoiceCount++
		if inv.Status == domain.InvoiceStatusPaid {
			summary.PaidInvoiceCount++
		}
	}
	for _, p := range m.payments {
		if p.SchoolID == schoolID && p.Status == domain.PaymentStatusConfirmed {
			summary.TotalCollected += p.Amount
			summary.PaymentCount++
		}
	}
	return summary, nil
}

func (m *mockFinanceRepository) CreatePayment(ctx context.Context, p *domain.Payment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *p
	m.payments[p.ID] = &cp
	return nil
}

func (m *mockFinanceRepository) GetPayment(ctx context.Context, schoolID string, id string) (*domain.Payment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.payments[id]
	if !ok || (schoolID != "" && p.SchoolID != schoolID) {
		return nil, domain.ErrPaymentNotFound
	}
	cp := *p
	return &cp, nil
}

func (m *mockFinanceRepository) ListPaymentsByInvoice(ctx context.Context, schoolID string, invoiceID string) ([]*domain.Payment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Payment
	for _, p := range m.payments {
		if (p.SchoolID == schoolID || schoolID == "") && p.InvoiceID == invoiceID {
			cp := *p
			list = append(list, &cp)
		}
	}
	return list, nil
}

func (m *mockFinanceRepository) ListPayments(ctx context.Context, schoolID string, studentID string, startDate string, endDate string) ([]*domain.Payment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Payment
	for _, p := range m.payments {
		if (p.SchoolID == schoolID || schoolID == "") && (p.StudentID == studentID || studentID == "") {
			cp := *p
			list = append(list, &cp)
		}
	}
	return list, nil
}

func (m *mockFinanceRepository) UpdatePaymentStatus(ctx context.Context, schoolID string, id string, status domain.PaymentStatus) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.payments[id]
	if !ok || (schoolID != "" && p.SchoolID != schoolID) {
		return domain.ErrPaymentNotFound
	}
	p.Status = status
	return nil
}

func (m *mockFinanceRepository) CreateReminderLog(ctx context.Context, log *domain.FeeReminderLog) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *log
	m.reminderLogs[log.ID] = &cp
	return nil
}

func (m *mockFinanceRepository) ListReminderLogs(ctx context.Context, schoolID string, invoiceID string) ([]*domain.FeeReminderLog, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.FeeReminderLog
	for _, log := range m.reminderLogs {
		if (log.SchoolID == schoolID || schoolID == "") && log.InvoiceID == invoiceID {
			cp := *log
			list = append(list, &cp)
		}
	}
	return list, nil
}

// -------------------------------------------------------------
// Fake member-service (ListStudents)
// -------------------------------------------------------------

func newFakeMemberService(t *testing.T, students []memberclient.Student) *httptest.Server {
	t.Helper()
	srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": students})
	})
	t.Cleanup(srv.Close)
	return srv
}

const testSchoolID = "tenant-greenwood-uuid-001"

const testAcademicYearID = "year-2026"

func newTestInvoiceService(t *testing.T, repo *mockFinanceRepository, students []memberclient.Student) *service.InvoiceService {
	memberSrv := newFakeMemberService(t, students)
	memberClient := memberclienttest.NewClient(memberSrv.URL)
	return service.NewInvoiceService(repo, memberClient, newTxRunner(repo), newOutboxAppender())
}

func seedFeeStructure(t *testing.T, repo *mockFinanceRepository, fs *domain.FeeStructure) *domain.FeeStructure {
	t.Helper()
	if fs.ID == "" {
		fs.ID = "fs-" + fs.Name
	}
	fs.SchoolID = testSchoolID
	if fs.AcademicYearID == "" {
		fs.AcademicYearID = testAcademicYearID
	}
	now := time.Now()
	fs.CreatedAt, fs.UpdatedAt = now, now
	if err := fs.Validate(); err != nil {
		t.Fatalf("invalid seeded fee structure: %v", err)
	}
	if err := repo.CreateFeeStructure(context.Background(), fs); err != nil {
		t.Fatalf("failed to seed fee structure: %v", err)
	}
	return fs
}

func TestInvoiceService_GenerateBatchInvoices(t *testing.T) {
	t.Run("happy - generates one invoice per student with correct totals", func(t *testing.T) {
		repo := newMockFinanceRepository()
		tuition := seedFeeStructure(t, repo, &domain.FeeStructure{Name: "Tuition", FeeHeadType: domain.FeeHeadTuition, Amount: 500, Cycle: domain.FeeCycleTermly, DueDayOffset: 14})

		students := []memberclient.Student{
			{ID: "std-1", FirstName: "Alex", LastName: "Morgan", ClassID: "cls-g10", ClassName: "Grade 10", GuardianPhone: "+1-555-0100"},
			{ID: "std-2", FirstName: "Jamie", LastName: "Lee", ClassID: "cls-g10", ClassName: "Grade 10", GuardianEmail: "jamie.parent@example.com"},
		}
		svc := newTestInvoiceService(t, repo, students)

		result, err := svc.GenerateBatchInvoices(context.Background(), testSchoolID, service.GenerateBatchInvoicesDTO{
			AcademicYearID:  testAcademicYearID,
			ClassID:         "cls-g10",
			FeeStructureIDs: []string{tuition.ID},
			PeriodLabel:     "Term 1 2026-27",
		})
		if err != nil {
			t.Fatalf("GenerateBatchInvoices() failed: %v", err)
		}
		if len(result.Created) != 2 {
			t.Fatalf("expected 2 invoices created, got %d", len(result.Created))
		}
		for _, inv := range result.Created {
			if inv.TotalAmount != 500 || inv.AmountDue != 500 {
				t.Errorf("expected invoice total/due of 500, got total=%v due=%v", inv.TotalAmount, inv.AmountDue)
			}
			if inv.Status != domain.InvoiceStatusPending {
				t.Errorf("expected new invoice to be PENDING, got %s", inv.Status)
			}
		}
	})

	t.Run("happy - skips a student who already has an invoice for the period", func(t *testing.T) {
		repo := newMockFinanceRepository()
		tuition := seedFeeStructure(t, repo, &domain.FeeStructure{Name: "Tuition", FeeHeadType: domain.FeeHeadTuition, Amount: 500})

		existing := &domain.Invoice{
			ID: "inv-existing", SchoolID: testSchoolID, StudentID: "std-1", AcademicYearID: testAcademicYearID,
			PeriodLabel: "Term 1 2026-27", IssueDate: time.Now(), DueDate: time.Now().AddDate(0, 0, 14),
			LineItems: []domain.InvoiceLineItem{{Amount: 500, NetAmount: 500}}, Status: domain.InvoiceStatusPending,
		}
		if err := repo.CreateInvoice(context.Background(), existing); err != nil {
			t.Fatalf("failed to seed existing invoice: %v", err)
		}

		students := []memberclient.Student{{ID: "std-1", FirstName: "Alex", LastName: "Morgan", ClassID: "cls-g10"}}
		svc := newTestInvoiceService(t, repo, students)

		result, err := svc.GenerateBatchInvoices(context.Background(), testSchoolID, service.GenerateBatchInvoicesDTO{
			AcademicYearID:  testAcademicYearID,
			ClassID:         "cls-g10",
			FeeStructureIDs: []string{tuition.ID},
			PeriodLabel:     "Term 1 2026-27",
		})
		if err != nil {
			t.Fatalf("GenerateBatchInvoices() failed: %v", err)
		}
		if len(result.Created) != 0 || result.SkippedCount != 1 {
			t.Errorf("expected 0 created / 1 skipped, got %d created / %d skipped", len(result.Created), result.SkippedCount)
		}
	})

	t.Run("happy - applies student discount and early-bird discount together", func(t *testing.T) {
		repo := newMockFinanceRepository()
		tuition := seedFeeStructure(t, repo, &domain.FeeStructure{
			Name: "Tuition", FeeHeadType: domain.FeeHeadTuition, Amount: 1000,
			EarlyBirdDiscountPercentage: 10, EarlyBirdDiscountDeadlineDays: 30,
		})

		discount := &domain.StudentDiscount{
			ID: "disc-1", SchoolID: testSchoolID, StudentID: "std-1", Type: domain.DiscountTypePercentage,
			Value: 20, Reason: domain.DiscountReasonMerit, IsActive: true,
		}
		if err := repo.CreateStudentDiscount(context.Background(), discount); err != nil {
			t.Fatalf("failed to seed discount: %v", err)
		}

		students := []memberclient.Student{{ID: "std-1", FirstName: "Alex", LastName: "Morgan", ClassID: "cls-g10"}}
		svc := newTestInvoiceService(t, repo, students)

		result, err := svc.GenerateBatchInvoices(context.Background(), testSchoolID, service.GenerateBatchInvoicesDTO{
			AcademicYearID:  testAcademicYearID,
			ClassID:         "cls-g10",
			FeeStructureIDs: []string{tuition.ID},
			PeriodLabel:     "Term 1 2026-27",
			IssueDate:       time.Now(), // within the 30-day early-bird window
		})
		if err != nil {
			t.Fatalf("GenerateBatchInvoices() failed: %v", err)
		}
		if len(result.Created) != 1 {
			t.Fatalf("expected 1 invoice created, got %d", len(result.Created))
		}
		inv := result.Created[0]
		// 1000 - 10% early-bird (100) = 900 remaining, then -20% merit discount on the 900 = 180.
		// Total discount = 100 + 180 = 280. Net = 720.
		wantDiscount := 280.0
		wantNet := 720.0
		if inv.DiscountTotal != wantDiscount {
			t.Errorf("expected combined discount of %v, got %v", wantDiscount, inv.DiscountTotal)
		}
		if inv.TotalAmount != wantNet {
			t.Errorf("expected net total of %v, got %v", wantNet, inv.TotalAmount)
		}
	})

	t.Run("happy - each percentage discount is rounded to the cent before the next applies", func(t *testing.T) {
		tests := []struct {
			name         string
			amount       float64
			earlyBird    float64
			discount     domain.StudentDiscount
			wantDiscount float64
			wantNet      float64
		}{
			{
				// 10% of 33.35 = 3.335 -> 3.34, leaving 30.01; 50% of 30.01 = 15.005 -> 15.01.
				name: "early-bird then a percentage scholarship", amount: 33.35, earlyBird: 10,
				discount:     domain.StudentDiscount{Type: domain.DiscountTypePercentage, Value: 50},
				wantDiscount: 18.35, wantNet: 15.00,
			},
			{
				// 12.5% of 99.99 = 12.49875 -> 12.50, leaving 87.49; flat 0.30 on top.
				name: "early-bird then a flat discount", amount: 99.99, earlyBird: 12.5,
				discount:     domain.StudentDiscount{Type: domain.DiscountTypeFlat, Value: 0.30},
				wantDiscount: 12.80, wantNet: 87.19,
			},
			{
				// 33.33% of 120.45 = 40.146... -> 40.15, no early-bird.
				name: "a percentage scholarship alone", amount: 120.45,
				discount:     domain.StudentDiscount{Type: domain.DiscountTypePercentage, Value: 33.33},
				wantDiscount: 40.15, wantNet: 80.30,
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				repo := newMockFinanceRepository()
				fs := &domain.FeeStructure{Name: "Tuition", FeeHeadType: domain.FeeHeadTuition, Amount: tt.amount}
				if tt.earlyBird > 0 {
					fs.EarlyBirdDiscountPercentage, fs.EarlyBirdDiscountDeadlineDays = tt.earlyBird, 30
				}
				tuition := seedFeeStructure(t, repo, fs)
				d := tt.discount
				d.ID, d.SchoolID, d.StudentID, d.Reason, d.IsActive = "disc-1", testSchoolID, "std-1", domain.DiscountReasonMerit, true
				if err := repo.CreateStudentDiscount(context.Background(), &d); err != nil {
					t.Fatalf("failed to seed discount: %v", err)
				}
				svc := newTestInvoiceService(t, repo, []memberclient.Student{{ID: "std-1", FirstName: "Alex", LastName: "Morgan", ClassID: "cls-g10"}})

				result, err := svc.GenerateBatchInvoices(context.Background(), testSchoolID, service.GenerateBatchInvoicesDTO{
					AcademicYearID: testAcademicYearID, ClassID: "cls-g10", FeeStructureIDs: []string{tuition.ID},
					PeriodLabel: "Term 1 2026-27", IssueDate: time.Now(),
				})
				if err != nil || len(result.Created) != 1 {
					t.Fatalf("GenerateBatchInvoices() = %v, %v; want one invoice", result, err)
				}
				inv := result.Created[0]
				li := inv.LineItems[0]
				if inv.DiscountTotal != tt.wantDiscount || inv.TotalAmount != tt.wantNet || li.DiscountAmount != tt.wantDiscount || li.NetAmount != tt.wantNet {
					t.Errorf("discount=%v (line %v) total=%v (line net %v); want discount %v and net %v",
						inv.DiscountTotal, li.DiscountAmount, inv.TotalAmount, li.NetAmount, tt.wantDiscount, tt.wantNet)
				}
			})
		}
	})

	t.Run("unhappy - rejects a request with no fee structures", func(t *testing.T) {
		repo := newMockFinanceRepository()
		svc := newTestInvoiceService(t, repo, nil)

		_, err := svc.GenerateBatchInvoices(context.Background(), testSchoolID, service.GenerateBatchInvoicesDTO{
			AcademicYearID: testAcademicYearID,
			ClassID:        "cls-g10",
			PeriodLabel:    "Term 1 2026-27",
		})
		if err == nil {
			t.Error("expected an error when no fee_structure_ids are given")
		}
	})
}

func TestInvoiceService_CancelInvoice(t *testing.T) {
	repo := newMockFinanceRepository()
	svc := newTestInvoiceService(t, repo, nil)
	ctx := context.Background()

	unpaid := &domain.Invoice{
		ID: "inv-unpaid", SchoolID: testSchoolID, StudentID: "std-1", AcademicYearID: testAcademicYearID,
		PeriodLabel: "Term 1", IssueDate: time.Now(), DueDate: time.Now().AddDate(0, 0, 14),
		LineItems: []domain.InvoiceLineItem{{Amount: 500, NetAmount: 500}}, Status: domain.InvoiceStatusPending,
		TotalAmount: 500, AmountDue: 500,
	}
	if err := repo.CreateInvoice(ctx, unpaid); err != nil {
		t.Fatalf("failed to seed unpaid invoice: %v", err)
	}

	t.Run("happy - cancels an unpaid invoice", func(t *testing.T) {
		cancelled, err := svc.CancelInvoice(ctx, testSchoolID, "inv-unpaid", service.CancelInvoiceDTO{Reason: "Duplicate billing"})
		if err != nil {
			t.Fatalf("CancelInvoice() failed: %v", err)
		}
		if cancelled.Status != domain.InvoiceStatusCancelled {
			t.Errorf("expected CANCELLED status, got %s", cancelled.Status)
		}
	})

	t.Run("unhappy - cannot cancel an invoice with a payment applied", func(t *testing.T) {
		paid := &domain.Invoice{
			ID: "inv-paid", SchoolID: testSchoolID, StudentID: "std-2", AcademicYearID: testAcademicYearID,
			PeriodLabel: "Term 1", IssueDate: time.Now(), DueDate: time.Now().AddDate(0, 0, 14),
			LineItems: []domain.InvoiceLineItem{{Amount: 500, NetAmount: 500}}, Status: domain.InvoiceStatusPartiallyPaid,
			TotalAmount: 500, AmountPaid: 100, AmountDue: 400,
		}
		if err := repo.CreateInvoice(ctx, paid); err != nil {
			t.Fatalf("failed to seed partially-paid invoice: %v", err)
		}
		if _, err := svc.CancelInvoice(ctx, testSchoolID, "inv-paid", service.CancelInvoiceDTO{Reason: "test"}); err != domain.ErrInvalidInvoiceCancel {
			t.Errorf("expected ErrInvalidInvoiceCancel, got %v", err)
		}
	})
}

func TestInvoiceService_GenerateBatchInvoices_FeeStructureClass(t *testing.T) {
	students := []memberclient.Student{
		{ID: "std-1", FirstName: "Alex", LastName: "Morgan", ClassID: "cls-g9", ClassName: "Grade 9", SectionID: "sec-9a"},
	}
	tests := []struct {
		name        string
		feeClassID  string
		schoolID    string
		targetClass string
		section     string
		wantErr     error
		wantCreated int
	}{
		{name: "matching class is billed", feeClassID: "cls-g9", schoolID: testSchoolID, targetClass: "cls-g9", wantCreated: 1},
		{name: "matching class section is billed", feeClassID: "cls-g9", schoolID: testSchoolID, targetClass: "cls-g9", section: "sec-9a", wantCreated: 1},
		{name: "other class is rejected", feeClassID: "cls-g9", schoolID: testSchoolID, targetClass: "cls-g10", wantErr: domain.ErrFeeStructureClassMismatch},
		{name: "other class section is rejected", feeClassID: "cls-g9", schoolID: testSchoolID, targetClass: "cls-g10", section: "sec-10a", wantErr: domain.ErrFeeStructureClassMismatch},
		{name: "school-wide structure bills any class", feeClassID: "", schoolID: testSchoolID, targetClass: "cls-g10", wantCreated: 1},
		{name: "other tenant's structure is not found", feeClassID: "cls-g9", schoolID: "tenant-other", targetClass: "cls-g9", wantErr: domain.ErrFeeStructureNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMockFinanceRepository()
			fs := seedFeeStructure(t, repo, &domain.FeeStructure{
				Name: "Tuition", ClassID: tt.feeClassID, FeeHeadType: domain.FeeHeadTuition, Amount: 500, Cycle: domain.FeeCycleTermly,
			})
			svc := newTestInvoiceService(t, repo, students)

			result, err := svc.GenerateBatchInvoices(context.Background(), tt.schoolID, service.GenerateBatchInvoicesDTO{
				AcademicYearID:  testAcademicYearID,
				ClassID:         tt.targetClass,
				SectionID:       tt.section,
				FeeStructureIDs: []string{fs.ID},
				PeriodLabel:     "Term 1 2026-27",
			})
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("GenerateBatchInvoices() error = %v, want %v", err, tt.wantErr)
				}
				if invoices, _ := repo.ListInvoices(context.Background(), testSchoolID, "", "", ""); len(invoices) != 0 {
					t.Errorf("expected no invoices after a rejected batch, got %d", len(invoices))
				}
				return
			}
			if err != nil {
				t.Fatalf("GenerateBatchInvoices() failed: %v", err)
			}
			if len(result.Created) != tt.wantCreated {
				t.Errorf("expected %d invoices, got %d", tt.wantCreated, len(result.Created))
			}
		})
	}
}

// seedOverdueInvoice stores an invoice for schoolID whose single line item, billed from
// feeStructureID, fell due dueDaysAgo days ago.
func seedOverdueInvoice(t *testing.T, repo *mockFinanceRepository, id string, schoolID string, feeStructureID string, dueDaysAgo int, amount float64, discount float64, amountPaid float64) {
	t.Helper()
	due := time.Now().AddDate(0, 0, -dueDaysAgo)
	inv := &domain.Invoice{
		ID: id, SchoolID: schoolID, StudentID: "std-1", AcademicYearID: testAcademicYearID, PeriodLabel: "Term 1",
		IssueDate: due.AddDate(0, 0, -14), DueDate: due, Status: domain.InvoiceStatusPending, AmountPaid: amountPaid,
		LineItems: []domain.InvoiceLineItem{{FeeStructureID: feeStructureID, FeeHeadType: domain.FeeHeadTuition, Amount: amount, DiscountAmount: discount}},
	}
	inv.RecalculateTotals()
	if err := repo.CreateInvoice(context.Background(), inv); err != nil {
		t.Fatalf("failed to seed invoice: %v", err)
	}
}

func newRefreshTestService(t *testing.T, repo *mockFinanceRepository) (*service.InvoiceService, *mockOutboxAppender) {
	t.Helper()
	ob := newOutboxAppender()
	memberClient := memberclienttest.NewClient(newFakeMemberService(t, nil).URL)
	return service.NewInvoiceService(repo, memberClient, newTxRunner(repo), ob), ob
}

func TestInvoiceService_RefreshOverdueInvoices(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		fineType      domain.LateFineType
		fineValue     float64
		deleteFS      bool
		dueDaysAgo    int
		amount        float64
		discount      float64
		paid          float64
		wantRefreshed int
		wantStatus    domain.InvoiceStatus
		wantLateFine  float64
		wantTotal     float64
		wantDue       float64
	}{
		{
			name: "flat late fine accrues after the grace period", fineType: domain.LateFineTypeFlat, fineValue: 25,
			dueDaysAgo: 10, amount: 1000, wantRefreshed: 1, wantStatus: domain.InvoiceStatusOverdue,
			wantLateFine: 25, wantTotal: 1025, wantDue: 1025,
		},
		{
			name: "no late fine inside the grace period but the invoice is overdue", fineType: domain.LateFineTypeFlat, fineValue: 25,
			dueDaysAgo: 2, amount: 1000, wantRefreshed: 1, wantStatus: domain.InvoiceStatusOverdue,
			wantLateFine: 0, wantTotal: 1000, wantDue: 1000,
		},
		{
			name: "percentage late fine is charged on the discounted line amount", fineType: domain.LateFineTypePercentage, fineValue: 5,
			dueDaysAgo: 10, amount: 1000, discount: 100, wantRefreshed: 1, wantStatus: domain.InvoiceStatusOverdue,
			wantLateFine: 45, wantTotal: 945, wantDue: 945,
		},
		{
			name: "partial payment stays credited when the late fine is added", fineType: domain.LateFineTypeFlat, fineValue: 25,
			dueDaysAgo: 10, amount: 1000, paid: 400.5, wantRefreshed: 1, wantStatus: domain.InvoiceStatusOverdue,
			wantLateFine: 25, wantTotal: 1025, wantDue: 624.5,
		},
		{
			name: "a deleted fee structure adds no late fine", fineType: domain.LateFineTypeFlat, fineValue: 25, deleteFS: true,
			dueDaysAgo: 10, amount: 1000, wantRefreshed: 1, wantStatus: domain.InvoiceStatusOverdue,
			wantLateFine: 0, wantTotal: 1000, wantDue: 1000,
		},
		{
			name: "a percentage late fine is exact to the cent", fineType: domain.LateFineTypePercentage, fineValue: 10,
			dueDaysAgo: 10, amount: 33.35, wantRefreshed: 1, wantStatus: domain.InvoiceStatusOverdue,
			wantLateFine: 3.34, wantTotal: 36.69, wantDue: 36.69,
		},
		{
			name: "a percentage late fine rounds half a cent up", fineType: domain.LateFineTypePercentage, fineValue: 10,
			dueDaysAgo: 10, amount: 1.45, wantRefreshed: 1, wantStatus: domain.InvoiceStatusOverdue,
			wantLateFine: 0.15, wantTotal: 1.60, wantDue: 1.60,
		},
		{
			name: "a late fine on 120.45 is the same 6.02 however long it is overdue", fineType: domain.LateFineTypePercentage, fineValue: 5,
			dueDaysAgo: 40, amount: 120.45, wantRefreshed: 1, wantStatus: domain.InvoiceStatusOverdue,
			wantLateFine: 6.02, wantTotal: 126.47, wantDue: 126.47,
		},
		{
			name: "discount and late fine combined are exact to the cent", fineType: domain.LateFineTypePercentage, fineValue: 5,
			dueDaysAgo: 10, amount: 120.45, discount: 12.05, paid: 50.10, wantRefreshed: 1, wantStatus: domain.InvoiceStatusOverdue,
			wantLateFine: 5.42, wantTotal: 113.82, wantDue: 63.72,
		},
		{
			name: "an invoice not yet due is left alone", fineType: domain.LateFineTypeFlat, fineValue: 25,
			dueDaysAgo: -5, amount: 1000, wantRefreshed: 0, wantStatus: domain.InvoiceStatusPending,
			wantLateFine: 0, wantTotal: 1000, wantDue: 1000,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			repo := newMockFinanceRepository()
			svc, ob := newRefreshTestService(t, repo)
			fs := seedFeeStructure(t, repo, &domain.FeeStructure{
				Name: "Tuition", FeeHeadType: domain.FeeHeadTuition, Amount: tt.amount,
				LateFineType: tt.fineType, LateFineValue: tt.fineValue, LateFineGraceDays: 3,
			})
			seedOverdueInvoice(t, repo, "inv-1", testSchoolID, fs.ID, tt.dueDaysAgo, tt.amount, tt.discount, tt.paid)
			if tt.deleteFS {
				if err := repo.DeleteFeeStructure(ctx, testSchoolID, fs.ID); err != nil {
					t.Fatalf("DeleteFeeStructure() error: %v", err)
				}
			}

			refreshed, err := svc.RefreshOverdueInvoices(ctx, testSchoolID)
			if err != nil {
				t.Fatalf("RefreshOverdueInvoices() error: %v", err)
			}
			if refreshed != tt.wantRefreshed {
				t.Errorf("refreshed = %d, want %d", refreshed, tt.wantRefreshed)
			}
			got, _ := repo.GetInvoice(ctx, testSchoolID, "inv-1")
			if got.Status != tt.wantStatus || got.LateFineTotal != tt.wantLateFine || got.TotalAmount != tt.wantTotal || got.AmountDue != tt.wantDue || got.AmountPaid != tt.paid {
				t.Errorf("stored invoice status=%s fine=%v total=%v due=%v paid=%v; want %s %v %v %v %v",
					got.Status, got.LateFineTotal, got.TotalAmount, got.AmountDue, got.AmountPaid,
					tt.wantStatus, tt.wantLateFine, tt.wantTotal, tt.wantDue, tt.paid)
			}
			if events := eventTypes(ob); len(events) != 1 || events[0] != domain.EventInvoicesOverdueRefreshed {
				t.Errorf("events = %v, want one %s", events, domain.EventInvoicesOverdueRefreshed)
			}

			again, err := svc.RefreshOverdueInvoices(ctx, testSchoolID)
			if err != nil || again != 0 {
				t.Errorf("second RefreshOverdueInvoices() = %d, %v; want 0 changes (late fines must not stack)", again, err)
			}
			if after, _ := repo.GetInvoice(ctx, testSchoolID, "inv-1"); after.LateFineTotal != tt.wantLateFine {
				t.Errorf("late fine after a second refresh = %v, want %v", after.LateFineTotal, tt.wantLateFine)
			}
		})
	}
}

func TestInvoiceService_RefreshOverdueInvoices_LeavesOtherSchoolsAndSettledInvoicesAlone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newMockFinanceRepository()
	svc, _ := newRefreshTestService(t, repo)
	fs := seedFeeStructure(t, repo, &domain.FeeStructure{Name: "Tuition", Amount: 1000, LateFineType: domain.LateFineTypeFlat, LateFineValue: 25})

	seedOverdueInvoice(t, repo, "inv-other-school", otherSchoolID, fs.ID, 10, 1000, 0, 0)
	seedOverdueInvoice(t, repo, "inv-paid", testSchoolID, fs.ID, 10, 1000, 0, 1000)

	refreshed, err := svc.RefreshOverdueInvoices(ctx, testSchoolID)
	if err != nil {
		t.Fatalf("RefreshOverdueInvoices() error: %v", err)
	}
	if refreshed != 0 {
		t.Errorf("refreshed = %d, want 0", refreshed)
	}
	other, _ := repo.GetInvoice(ctx, otherSchoolID, "inv-other-school")
	if other.Status != domain.InvoiceStatusPending || other.LateFineTotal != 0 {
		t.Errorf("another school's invoice was changed: status=%s fine=%v", other.Status, other.LateFineTotal)
	}
	paid, _ := repo.GetInvoice(ctx, testSchoolID, "inv-paid")
	if paid.Status != domain.InvoiceStatusPaid || paid.LateFineTotal != 0 {
		t.Errorf("a paid invoice was changed: status=%s fine=%v", paid.Status, paid.LateFineTotal)
	}
}

func TestInvoiceService_RefreshOverdueInvoices_RollsBackWhenTheEventCannotBeWritten(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newMockFinanceRepository()
	memberClient := memberclienttest.NewClient(newFakeMemberService(t, nil).URL)
	svc := service.NewInvoiceService(repo, memberClient, newTxRunner(repo), failingOutboxAppender{})
	fs := seedFeeStructure(t, repo, &domain.FeeStructure{Name: "Tuition", Amount: 1000, LateFineType: domain.LateFineTypeFlat, LateFineValue: 25})
	seedOverdueInvoice(t, repo, "inv-1", testSchoolID, fs.ID, 10, 1000, 0, 0)

	if _, err := svc.RefreshOverdueInvoices(ctx, testSchoolID); err == nil {
		t.Fatal("RefreshOverdueInvoices() succeeded although the outbox write failed")
	}
	if got, _ := repo.GetInvoice(ctx, testSchoolID, "inv-1"); got.Status != domain.InvoiceStatusPending || got.LateFineTotal != 0 {
		t.Errorf("invoice kept status=%s fine=%v after a rolled-back refresh", got.Status, got.LateFineTotal)
	}
}

func TestInvoiceService_GetInvoice(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		schoolID     string
		id           string
		wantErr      error
		wantStatus   domain.InvoiceStatus
		wantLateFine float64
	}{
		{name: "viewing an overdue invoice accrues its late fine", schoolID: testSchoolID, id: "inv-1", wantStatus: domain.InvoiceStatusOverdue, wantLateFine: 25},
		{name: "another school cannot see it", schoolID: otherSchoolID, id: "inv-1", wantErr: domain.ErrInvoiceNotFound},
		{name: "an unknown id is not found", schoolID: testSchoolID, id: "inv-missing", wantErr: domain.ErrInvoiceNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			repo := newMockFinanceRepository()
			svc, _ := newRefreshTestService(t, repo)
			fs := seedFeeStructure(t, repo, &domain.FeeStructure{Name: "Tuition", Amount: 1000, LateFineType: domain.LateFineTypeFlat, LateFineValue: 25})
			seedOverdueInvoice(t, repo, "inv-1", testSchoolID, fs.ID, 10, 1000, 0, 0)

			got, err := svc.GetInvoice(ctx, tt.schoolID, tt.id)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("GetInvoice() error = %v, want %v", err, tt.wantErr)
				}
				if stored, _ := repo.GetInvoice(ctx, testSchoolID, "inv-1"); stored.Status != domain.InvoiceStatusPending {
					t.Errorf("a failed read changed the invoice to %s", stored.Status)
				}
				return
			}
			if err != nil {
				t.Fatalf("GetInvoice() error: %v", err)
			}
			if got.Status != tt.wantStatus || got.LateFineTotal != tt.wantLateFine || got.AmountDue != 1000+tt.wantLateFine {
				t.Errorf("GetInvoice() status=%s fine=%v due=%v; want %s %v %v", got.Status, got.LateFineTotal, got.AmountDue, tt.wantStatus, tt.wantLateFine, 1000+tt.wantLateFine)
			}
			if stored, _ := repo.GetInvoice(ctx, testSchoolID, "inv-1"); stored.LateFineTotal != tt.wantLateFine {
				t.Errorf("stored late fine = %v, want the refresh persisted (%v)", stored.LateFineTotal, tt.wantLateFine)
			}
		})
	}
}

func TestInvoiceService_ListInvoices_RefreshesOnlyTheSchoolsOwnInvoices(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newMockFinanceRepository()
	svc, _ := newRefreshTestService(t, repo)
	fs := seedFeeStructure(t, repo, &domain.FeeStructure{Name: "Tuition", Amount: 1000, LateFineType: domain.LateFineTypeFlat, LateFineValue: 25})
	seedOverdueInvoice(t, repo, "inv-own", testSchoolID, fs.ID, 10, 1000, 0, 0)
	seedOverdueInvoice(t, repo, "inv-other", otherSchoolID, fs.ID, 10, 1000, 0, 0)

	list, err := svc.ListInvoices(ctx, testSchoolID, "", "", "")
	if err != nil {
		t.Fatalf("ListInvoices() error: %v", err)
	}
	if len(list) != 1 || list[0].ID != "inv-own" {
		t.Fatalf("ListInvoices() returned %d rows, want only inv-own", len(list))
	}
	if list[0].Status != domain.InvoiceStatusOverdue || list[0].LateFineTotal != 25 {
		t.Errorf("listed invoice status=%s fine=%v, want OVERDUE with 25 late fine", list[0].Status, list[0].LateFineTotal)
	}
	if other, _ := repo.GetInvoice(ctx, otherSchoolID, "inv-other"); other.Status != domain.InvoiceStatusPending {
		t.Errorf("another school's invoice was refreshed to %s", other.Status)
	}
}

func TestInvoiceService_GenerateBatchInvoices_EventPayloadIncludesInvoicesAndDecodesOldConsumer(t *testing.T) {
	t.Parallel()

	type legacyBatchGeneratedPayload struct {
		SchoolID     string   `json:"school_id"`
		ClassID      string   `json:"class_id"`
		PeriodLabel  string   `json:"period_label"`
		CreatedCount int      `json:"created_count"`
		SkippedCount int      `json:"skipped_count"`
		InvoiceIDs   []string `json:"invoice_ids,omitempty"`
	}

	repo := newMockFinanceRepository()
	tuition := seedFeeStructure(t, repo, &domain.FeeStructure{Name: "Tuition", FeeHeadType: domain.FeeHeadTuition, Amount: 500, Cycle: domain.FeeCycleTermly, DueDayOffset: 14})
	students := []memberclient.Student{
		{ID: "std-1", FirstName: "Alex", LastName: "Morgan", ClassID: "cls-g10"},
		{ID: "std-2", FirstName: "Jamie", LastName: "Lee", ClassID: "cls-g10"},
	}
	ob := newOutboxAppender()
	memberClient := memberclienttest.NewClient(newFakeMemberService(t, students).URL)
	svc := service.NewInvoiceService(repo, memberClient, newTxRunner(repo), ob)

	result, err := svc.GenerateBatchInvoices(context.Background(), testSchoolID, service.GenerateBatchInvoicesDTO{
		AcademicYearID:  testAcademicYearID,
		ClassID:         "cls-g10",
		FeeStructureIDs: []string{tuition.ID},
		PeriodLabel:     "Term 1 2026-27",
	})
	if err != nil {
		t.Fatalf("GenerateBatchInvoices() failed: %v", err)
	}
	if len(ob.appended) != 1 {
		t.Fatalf("emitted %d events, want 1", len(ob.appended))
	}
	evt := ob.appended[0]
	if evt.Type != domain.EventInvoicesBatchGenerated {
		t.Fatalf("event type = %q, want %q", evt.Type, domain.EventInvoicesBatchGenerated)
	}

	var got domain.InvoicesBatchGeneratedPayload
	if err := json.Unmarshal(evt.Payload, &got); err != nil {
		t.Fatalf("unmarshal InvoicesBatchGeneratedPayload: %v", err)
	}
	if len(got.Invoices) != 2 || len(got.InvoiceIDs) != 2 {
		t.Fatalf("got invoices=%d invoice_ids=%d, want 2 each", len(got.Invoices), len(got.InvoiceIDs))
	}
	wantByStudent := map[string]string{}
	for _, inv := range result.Created {
		wantByStudent[inv.StudentID] = inv.ID
	}
	for _, ref := range got.Invoices {
		if wantByStudent[ref.StudentID] != ref.InvoiceID {
			t.Errorf("invoice ref = %+v, want invoice_id %q for student %q", ref, wantByStudent[ref.StudentID], ref.StudentID)
		}
	}

	var raw map[string]any
	if err := json.Unmarshal(evt.Payload, &raw); err != nil {
		t.Fatalf("unmarshal raw payload: %v", err)
	}
	for _, forbidden := range []string{"student_name", "guardian_name", "name"} {
		if _, ok := raw[forbidden]; ok {
			t.Errorf("payload unexpectedly contains %q", forbidden)
		}
	}

	var legacy legacyBatchGeneratedPayload
	if err := json.Unmarshal(evt.Payload, &legacy); err != nil {
		t.Fatalf("legacy unmarshal failed: %v", err)
	}
	if legacy.SchoolID != testSchoolID || legacy.CreatedCount != 2 || len(legacy.InvoiceIDs) != 2 {
		t.Errorf("legacy decoded = %+v, want school=%s created=2 invoice_ids=2", legacy, testSchoolID)
	}
}

func TestInvoiceService_RefreshOverdueInvoices_EventPayloadIncludesOverdueInvoicesAndDecodesOldConsumer(t *testing.T) {
	t.Parallel()

	type legacyOverdueRefreshedPayload struct {
		SchoolID       string `json:"school_id"`
		RefreshedCount int    `json:"refreshed_count"`
	}

	ctx := context.Background()
	repo := newMockFinanceRepository()
	svc, ob := newRefreshTestService(t, repo)
	fs := seedFeeStructure(t, repo, &domain.FeeStructure{
		Name: "Tuition", FeeHeadType: domain.FeeHeadTuition, Amount: 1000,
		LateFineType: domain.LateFineTypeFlat, LateFineValue: 25, LateFineGraceDays: 3,
	})
	seedOverdueInvoice(t, repo, "inv-1", testSchoolID, fs.ID, 10, 1000, 0, 0)
	inv2 := &domain.Invoice{
		ID: "inv-2", SchoolID: testSchoolID, StudentID: "std-2", AcademicYearID: testAcademicYearID, PeriodLabel: "Term 1",
		IssueDate: time.Now().AddDate(0, 0, -24), DueDate: time.Now().AddDate(0, 0, -10),
		LineItems: []domain.InvoiceLineItem{{FeeStructureID: fs.ID, FeeHeadType: domain.FeeHeadTuition, Amount: 1000}},
		Status:    domain.InvoiceStatusPending,
	}
	inv2.RecalculateTotals()
	if err := repo.CreateInvoice(ctx, inv2); err != nil {
		t.Fatalf("CreateInvoice(inv-2) error: %v", err)
	}
	// Already paid invoice must not be included.
	seedOverdueInvoice(t, repo, "inv-paid", testSchoolID, fs.ID, 10, 1000, 0, 1000)

	refreshed, err := svc.RefreshOverdueInvoices(ctx, testSchoolID)
	if err != nil {
		t.Fatalf("RefreshOverdueInvoices() error: %v", err)
	}
	if refreshed != 2 {
		t.Fatalf("refreshed = %d, want 2", refreshed)
	}
	if len(ob.appended) != 1 {
		t.Fatalf("emitted %d events, want 1", len(ob.appended))
	}
	evt := ob.appended[0]
	if evt.Type != domain.EventInvoicesOverdueRefreshed {
		t.Fatalf("event type = %q, want %q", evt.Type, domain.EventInvoicesOverdueRefreshed)
	}

	var got domain.InvoicesOverdueRefreshedPayload
	if err := json.Unmarshal(evt.Payload, &got); err != nil {
		t.Fatalf("unmarshal InvoicesOverdueRefreshedPayload: %v", err)
	}
	if got.RefreshedCount != 2 || len(got.Invoices) != 2 {
		t.Fatalf("got %+v, want refreshed_count=2 and 2 invoice refs", got)
	}
	gotMap := map[string]string{}
	for _, ref := range got.Invoices {
		gotMap[ref.InvoiceID] = ref.StudentID
	}
	if gotMap["inv-1"] != "std-1" || gotMap["inv-2"] != "std-2" {
		t.Errorf("overdue invoice refs = %v, want inv-1->std-1 and inv-2->std-2", gotMap)
	}

	var legacy legacyOverdueRefreshedPayload
	if err := json.Unmarshal(evt.Payload, &legacy); err != nil {
		t.Fatalf("legacy unmarshal failed: %v", err)
	}
	if legacy.SchoolID != testSchoolID || legacy.RefreshedCount != 2 {
		t.Errorf("legacy decoded = %+v, want school=%s refreshed=2", legacy, testSchoolID)
	}
}

func TestInvoiceService_GenerateBatchInvoices_ChunkingAndEmptyEdgeCases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		students   int
		wantEvents int
	}{
		{name: "0 invoices emits single empty event", students: 0, wantEvents: 1},
		{name: "exact 2000 boundary emits single event", students: 2000, wantEvents: 1},
		{name: "2001 invoices splits across two events", students: 2001, wantEvents: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockFinanceRepository()
			tuition := seedFeeStructure(t, repo, &domain.FeeStructure{Name: "Tuition", FeeHeadType: domain.FeeHeadTuition, Amount: 500, Cycle: domain.FeeCycleTermly, DueDayOffset: 14})
			students := make([]memberclient.Student, 0, tt.students)
			for i := range tt.students {
				students = append(students, memberclient.Student{ID: fmt.Sprintf("std-%04d", i), ClassID: "cls-g10"})
			}
			ob := newOutboxAppender()
			memberClient := memberclienttest.NewClient(newFakeMemberService(t, students).URL)
			svc := service.NewInvoiceService(repo, memberClient, newTxRunner(repo), ob)

			_, err := svc.GenerateBatchInvoices(context.Background(), testSchoolID, service.GenerateBatchInvoicesDTO{
				AcademicYearID:  testAcademicYearID,
				ClassID:         "cls-g10",
				FeeStructureIDs: []string{tuition.ID},
				PeriodLabel:     "Term 1 2026-27",
			})
			if err != nil {
				t.Fatalf("GenerateBatchInvoices() failed: %v", err)
			}
			if len(ob.appended) != tt.wantEvents {
				t.Fatalf("emitted %d events, want %d", len(ob.appended), tt.wantEvents)
			}

			seen := map[string]string{}
			for i, evt := range ob.appended {
				var p domain.InvoicesBatchGeneratedPayload
				if err := json.Unmarshal(evt.Payload, &p); err != nil {
					t.Fatalf("event %d unmarshal: %v", i, err)
				}
				if len(p.Invoices) > 2000 || len(p.InvoiceIDs) > 2000 {
					t.Errorf("event %d carries %d invoices / %d invoice_ids, want <= 2000", i, len(p.Invoices), len(p.InvoiceIDs))
				}
				if len(p.Invoices) != len(p.InvoiceIDs) {
					t.Errorf("event %d mismatch: %d invoices vs %d invoice_ids", i, len(p.Invoices), len(p.InvoiceIDs))
				}
				for _, ref := range p.Invoices {
					seen[ref.StudentID] = ref.InvoiceID
				}
			}
			if len(seen) != tt.students {
				t.Errorf("total unique student refs across events = %d, want %d", len(seen), tt.students)
			}
		})
	}
}

func TestInvoiceService_RefreshOverdueInvoices_ChunkingAndEmptyEdgeCases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		invoices   int
		wantEvents int
	}{
		{name: "0 overdue invoices emits single empty event", invoices: 0, wantEvents: 1},
		{name: "exact 2000 boundary emits single event", invoices: 2000, wantEvents: 1},
		{name: "2001 overdue invoices splits across two events", invoices: 2001, wantEvents: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			repo := newMockFinanceRepository()
			svc, ob := newRefreshTestService(t, repo)
			fs := seedFeeStructure(t, repo, &domain.FeeStructure{
				Name: "Tuition", FeeHeadType: domain.FeeHeadTuition, Amount: 1000,
				LateFineType: domain.LateFineTypeFlat, LateFineValue: 25, LateFineGraceDays: 3,
			})
			for i := range tt.invoices {
				inv := &domain.Invoice{
					ID:             fmt.Sprintf("inv-%04d", i),
					SchoolID:       testSchoolID,
					StudentID:      fmt.Sprintf("std-%04d", i),
					AcademicYearID: testAcademicYearID,
					PeriodLabel:    "Term 1",
					IssueDate:      time.Now().AddDate(0, 0, -24),
					DueDate:        time.Now().AddDate(0, 0, -10),
					LineItems:      []domain.InvoiceLineItem{{FeeStructureID: fs.ID, FeeHeadType: domain.FeeHeadTuition, Amount: 1000}},
					Status:         domain.InvoiceStatusPending,
				}
				inv.RecalculateTotals()
				if err := repo.CreateInvoice(ctx, inv); err != nil {
					t.Fatalf("CreateInvoice(%d) error: %v", i, err)
				}
			}

			refreshed, err := svc.RefreshOverdueInvoices(ctx, testSchoolID)
			if err != nil {
				t.Fatalf("RefreshOverdueInvoices() error: %v", err)
			}
			if refreshed != tt.invoices {
				t.Fatalf("refreshed = %d, want %d", refreshed, tt.invoices)
			}
			if len(ob.appended) != tt.wantEvents {
				t.Fatalf("emitted %d events, want %d", len(ob.appended), tt.wantEvents)
			}

			seen := map[string]string{}
			for i, evt := range ob.appended {
				var p domain.InvoicesOverdueRefreshedPayload
				if err := json.Unmarshal(evt.Payload, &p); err != nil {
					t.Fatalf("event %d unmarshal: %v", i, err)
				}
				if len(p.Invoices) > 2000 {
					t.Errorf("event %d carries %d invoices, want <= 2000", i, len(p.Invoices))
				}
				for _, ref := range p.Invoices {
					seen[ref.InvoiceID] = ref.StudentID
				}
			}
			if len(seen) != tt.invoices {
				t.Errorf("total unique invoice refs across events = %d, want %d", len(seen), tt.invoices)
			}
		})
	}
}

func TestInvoiceService_RefreshOverdueInvoices_EventListsOnlyInvoicesThatBecameOverdue(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repo := newMockFinanceRepository()
	svc, ob := newRefreshTestService(t, repo)
	fs := seedFeeStructure(t, repo, &domain.FeeStructure{
		Name: "Tuition", FeeHeadType: domain.FeeHeadTuition, Amount: 1000,
		LateFineType: domain.LateFineTypeFlat, LateFineValue: 25, LateFineGraceDays: 3,
	})
	// Already OVERDUE before this refresh; only its late fine changes now that the grace period has passed.
	already := &domain.Invoice{
		ID: "inv-already", SchoolID: testSchoolID, StudentID: "std-already", AcademicYearID: testAcademicYearID, PeriodLabel: "Term 1",
		IssueDate: time.Now().AddDate(0, 0, -24), DueDate: time.Now().AddDate(0, 0, -10),
		LineItems: []domain.InvoiceLineItem{{FeeStructureID: fs.ID, FeeHeadType: domain.FeeHeadTuition, Amount: 1000}},
		Status:    domain.InvoiceStatusOverdue,
	}
	already.RecalculateTotals()
	already.Status = domain.InvoiceStatusOverdue
	if err := repo.CreateInvoice(ctx, already); err != nil {
		t.Fatalf("CreateInvoice(inv-already) error: %v", err)
	}

	refreshed, err := svc.RefreshOverdueInvoices(ctx, testSchoolID)
	if err != nil {
		t.Fatalf("RefreshOverdueInvoices() error: %v", err)
	}
	if refreshed != 1 {
		t.Fatalf("refreshed = %d, want 1 (late fine accrued)", refreshed)
	}
	if len(ob.appended) != 1 {
		t.Fatalf("emitted %d events, want 1", len(ob.appended))
	}
	var got domain.InvoicesOverdueRefreshedPayload
	if err := json.Unmarshal(ob.appended[0].Payload, &got); err != nil {
		t.Fatalf("unmarshal InvoicesOverdueRefreshedPayload: %v", err)
	}
	if len(got.Invoices) != 0 {
		t.Errorf("invoices = %+v, want none: inv-already was OVERDUE before this refresh", got.Invoices)
	}
}
