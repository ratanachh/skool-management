package finance_test

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/service"
	"github.com/ratanachh/skool-management/pkg/config"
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

func (o *mockOutboxAppender) events() []eventbus.Event {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]eventbus.Event, len(o.appended))
	copy(out, o.appended)
	return out
}

// newTxRunner and newOutboxAppender are tiny convenience constructors so call sites read
// `service.NewFeeService(cfg, repo, newTxRunner(repo), newOutboxAppender())`.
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
	return service.NewInvoiceService(&config.Config{}, repo, memberClient, newTxRunner(repo), newOutboxAppender())
}
