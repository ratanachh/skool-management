package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/handler"
	"github.com/ratanachh/skool-management/internal/finance/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/response"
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

const testSchoolID = "tenant-greenwood-uuid-001"

const testAcademicYearID = "year-2026"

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

func seedInvoice(t *testing.T, repo *mockFinanceRepository, amountPaid float64) *domain.Invoice {
	t.Helper()
	// t.Name() may contain "/" for subtests, which would corrupt any HTTP path built from this ID
	// (e.g. "/invoices/{id}/payments/offline"), so it's sanitized before use; a uuid suffix keeps
	// IDs unique across the multiple invoices a single (sub)test can seed.
	safeName := strings.ReplaceAll(t.Name(), "/", "_")
	inv := &domain.Invoice{
		ID: "inv-" + safeName + "-" + uuid.New().String()[:8], SchoolID: testSchoolID, StudentID: "std-1", AcademicYearID: testAcademicYearID,
		PeriodLabel: "Term 1", IssueDate: time.Now(), DueDate: time.Now().AddDate(0, 0, 14),
		LineItems:     []domain.InvoiceLineItem{{Amount: 500, NetAmount: 500}},
		GuardianPhone: "+1-555-0100",
		GuardianEmail: "parent@example.com",
		Status:        domain.InvoiceStatusPending,
	}
	inv.AmountPaid = amountPaid
	inv.RecalculateTotals()
	if err := repo.CreateInvoice(context.Background(), inv); err != nil {
		t.Fatalf("failed to seed invoice: %v", err)
	}
	return inv
}

func setupTestFinanceApp(t *testing.T, repo *mockFinanceRepository, authorizedByUser map[string]memberclient.AuthorizedStudents) *fiber.App {
	t.Helper()
	// Immutable: the in-memory repository keeps strings past the request, and Fiber otherwise hands
	// out views into its reused request buffers (headers, params) that a later request overwrites.
	app := fiber.New(fiber.Config{Immutable: true})

	app.Use(func(c *fiber.Ctx) error {
		tenantID := c.Get("X-Tenant-ID")
		if tenantID == "" {
			tenantID = testSchoolID
		}
		c.Locals("tenant_id", tenantID)
		c.Locals("user_id", c.Get("X-User-ID"))
		c.Locals("user_role", c.Get("X-User-Role"))
		return c.Next()
	})

	memberSrv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		userID := r.URL.Query().Get("user_id")
		authorized, ok := authorizedByUser[userID]
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(fiber.Map{"success": false, "error": "not found"})
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(fiber.Map{"success": true, "data": authorized})
	})
	t.Cleanup(memberSrv.Close)
	memberClient := memberclienttest.NewClient(memberSrv.URL)

	feeSvc := service.NewFeeService(repo, newTxRunner(repo), newOutboxAppender())
	invoiceSvc := service.NewInvoiceService(repo, memberClient, newTxRunner(repo), newOutboxAppender())
	paymentSvc := service.NewPaymentService(repo, newTxRunner(repo), newOutboxAppender())
	reportSvc := service.NewReportService(repo)

	api := app.Group("/api/v1")
	handler.NewFeeHTTPHandler(feeSvc).RegisterRoutes(api)
	handler.NewInvoiceHTTPHandler(invoiceSvc, paymentSvc, reportSvc).RegisterRoutes(api)
	handler.NewPortalHTTPHandler(invoiceSvc, paymentSvc, memberClient).RegisterRoutes(api)
	return app
}

func TestInvoiceHTTPHandler_BatchGenerateAndPaymentFlow(t *testing.T) {
	repo := newMockFinanceRepository()
	app := setupTestFinanceApp(t, repo, nil)
	adminHeaders := map[string]string{"X-User-ID": "kc-user-admin", "X-User-Role": "SCHOOL_ADMIN"}

	// Batch-generate invoices would normally call member-service's real student roster; the test
	// app's fake member-service (used for the internal ownership endpoint) doesn't serve ListStudents,
	// so this sub-test exercises the request/response contract and RBAC rather than the full roster
	// fetch (covered instead by TestInvoiceService_GenerateBatchInvoices with its own fake roster).
	t.Run("unhappy - non-admin cannot list invoices", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/invoices", nil)
		req.Header.Set("X-User-ID", "kc-user-student-1")
		req.Header.Set("X-User-Role", "STUDENT")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusForbidden {
			t.Fatalf("expected 403 Forbidden, got %d (err: %v)", resp.StatusCode, err)
		}
	})

	t.Run("happy - admin can list invoices and record an offline payment", func(t *testing.T) {
		inv := seedInvoice(t, repo, 0)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/invoices?student_id="+inv.StudentID, nil)
		for k, v := range adminHeaders {
			req.Header.Set(k, v)
		}
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusOK {
			t.Fatalf("expected 200 OK listing invoices, got %d (err: %v)", resp.StatusCode, err)
		}
		var body response.APIResponse
		_ = json.NewDecoder(resp.Body).Decode(&body)
		if !body.Success {
			t.Errorf("expected success response listing invoices")
		}

		payPayload, _ := json.Marshal(service.RecordOfflinePaymentDTO{Amount: 500, Mode: domain.PaymentModeCash, TransactionRef: "RCPT-1"})
		payReq := httptest.NewRequest(http.MethodPost, "/api/v1/invoices/"+inv.ID+"/payments/offline", bytes.NewReader(payPayload))
		payReq.Header.Set("Content-Type", "application/json")
		for k, v := range adminHeaders {
			payReq.Header.Set(k, v)
		}
		payResp, err := app.Test(payReq)
		if err != nil || payResp.StatusCode != fiber.StatusCreated {
			t.Fatalf("expected 201 Created recording payment, got %d (err: %v)", payResp.StatusCode, err)
		}
	})
}

func TestInvoiceHTTPHandler_BatchGenerate_FeeStructureClassMismatch(t *testing.T) {
	repo := newMockFinanceRepository()
	fs := seedFeeStructure(t, repo, &domain.FeeStructure{
		Name: "Grade 9 Tuition", ClassID: "cls-g9", FeeHeadType: domain.FeeHeadTuition, Amount: 500, Cycle: domain.FeeCycleTermly,
	})
	app := setupTestFinanceApp(t, repo, nil)

	payload, _ := json.Marshal(service.GenerateBatchInvoicesDTO{
		AcademicYearID: testAcademicYearID, ClassID: "cls-g10", FeeStructureIDs: []string{fs.ID}, PeriodLabel: "Term 1 2026-27",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/invoices/batch-generate", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-ID", "kc-user-admin")
	req.Header.Set("X-User-Role", "SCHOOL_ADMIN")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test() failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}
	var body response.APIResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if body.Error != domain.ErrFeeStructureClassMismatch.Error() {
		t.Errorf("expected the apperr message %q, got %q", domain.ErrFeeStructureClassMismatch.Error(), body.Error)
	}
}

func newFeeClassBatchHTTPApp(t *testing.T, repo *mockFinanceRepository, students []memberclient.Student) *fiber.App {
	t.Helper()
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		tenantID := c.Get("X-Tenant-ID")
		if tenantID == "" {
			tenantID = testSchoolID
		}
		c.Locals("tenant_id", tenantID)
		c.Locals("user_id", c.Get("X-User-ID"))
		c.Locals("user_role", c.Get("X-User-Role"))
		return c.Next()
	})

	memberSrv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/students" {
			http.Error(w, "unexpected member-service path", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": students})
	})
	t.Cleanup(memberSrv.Close)
	memberClient := memberclienttest.NewClient(memberSrv.URL)

	feeSvc := service.NewFeeService(repo, newTxRunner(repo), newOutboxAppender())
	invoiceSvc := service.NewInvoiceService(repo, memberClient, newTxRunner(repo), newOutboxAppender())
	paymentSvc := service.NewPaymentService(repo, newTxRunner(repo), newOutboxAppender())
	reportSvc := service.NewReportService(repo)

	api := app.Group("/api/v1")
	handler.NewFeeHTTPHandler(feeSvc).RegisterRoutes(api)
	handler.NewInvoiceHTTPHandler(invoiceSvc, paymentSvc, reportSvc).RegisterRoutes(api)
	return app
}

func TestInvoiceHTTPHandler_BatchGenerate_FeeStructureClassMatrix(t *testing.T) {
	students := []memberclient.Student{
		{ID: "std-1", FirstName: "Alex", LastName: "Morgan", ClassID: "cls-g9", ClassName: "Grade 9", SectionID: "sec-9a"},
	}

	tests := []struct {
		name       string
		tenantID   string
		targetCls  string
		targetSec  string
		useFees    func(classFeeID, schoolFeeID string) []string
		wantStatus int
		wantErr    string
		wantCount  int
	}{
		{
			name:       "class-specific structure rejects other class with 400 apperr",
			tenantID:   testSchoolID,
			targetCls:  "cls-g10",
			useFees:    func(classFeeID, _ string) []string { return []string{classFeeID} },
			wantStatus: http.StatusBadRequest,
			wantErr:    domain.ErrFeeStructureClassMismatch.Error(),
		},
		{
			name:       "class-specific structure rejects section of other class with 400 apperr",
			tenantID:   testSchoolID,
			targetCls:  "cls-g10",
			targetSec:  "sec-10a",
			useFees:    func(classFeeID, _ string) []string { return []string{classFeeID} },
			wantStatus: http.StatusBadRequest,
			wantErr:    domain.ErrFeeStructureClassMismatch.Error(),
		},
		{
			name:       "mixed school-wide and mismatched class structure rejects entire batch",
			tenantID:   testSchoolID,
			targetCls:  "cls-g10",
			useFees:    func(classFeeID, schoolFeeID string) []string { return []string{schoolFeeID, classFeeID} },
			wantStatus: http.StatusBadRequest,
			wantErr:    domain.ErrFeeStructureClassMismatch.Error(),
		},
		{
			name:       "other tenant fee structure returns not found",
			tenantID:   "tenant-other-school",
			targetCls:  "cls-g9",
			useFees:    func(classFeeID, _ string) []string { return []string{classFeeID} },
			wantStatus: http.StatusBadRequest,
			wantErr:    domain.ErrFeeStructureNotFound.Error(),
		},
		{
			name:       "class-specific structure succeeds for its own class",
			tenantID:   testSchoolID,
			targetCls:  "cls-g9",
			useFees:    func(classFeeID, _ string) []string { return []string{classFeeID} },
			wantStatus: http.StatusCreated,
			wantCount:  1,
		},
		{
			name:       "class-specific structure succeeds for a section of its own class",
			tenantID:   testSchoolID,
			targetCls:  "cls-g9",
			targetSec:  "sec-9a",
			useFees:    func(classFeeID, _ string) []string { return []string{classFeeID} },
			wantStatus: http.StatusCreated,
			wantCount:  1,
		},
		{
			name:       "school-wide structure succeeds for any class",
			tenantID:   testSchoolID,
			targetCls:  "cls-g10",
			useFees:    func(_, schoolFeeID string) []string { return []string{schoolFeeID} },
			wantStatus: http.StatusCreated,
			wantCount:  1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMockFinanceRepository()
			classFee := seedFeeStructure(t, repo, &domain.FeeStructure{
				ID: "fs-g9", Name: "Grade 9 Lab", ClassID: "cls-g9", FeeHeadType: domain.FeeHeadLab, Amount: 100, Cycle: domain.FeeCycleTermly,
			})
			schoolFee := seedFeeStructure(t, repo, &domain.FeeStructure{
				ID: "fs-all", Name: "Library", FeeHeadType: domain.FeeHeadLibrary, Amount: 50, Cycle: domain.FeeCycleTermly,
			})
			app := newFeeClassBatchHTTPApp(t, repo, students)

			payload, _ := json.Marshal(service.GenerateBatchInvoicesDTO{
				AcademicYearID:  testAcademicYearID,
				ClassID:         tt.targetCls,
				SectionID:       tt.targetSec,
				FeeStructureIDs: tt.useFees(classFee.ID, schoolFee.ID),
				PeriodLabel:     "Term 1 2026-27",
			})
			req := httptest.NewRequest(http.MethodPost, "/api/v1/invoices/batch-generate", bytes.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Tenant-ID", tt.tenantID)
			req.Header.Set("X-User-ID", "kc-user-admin")
			req.Header.Set("X-User-Role", "SCHOOL_ADMIN")

			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("app.Test() failed: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()

			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			var apiResp response.APIResponse
			if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if tt.wantErr != "" {
				if apiResp.Success {
					t.Fatal("expected success=false on rejected batch")
				}
				if apiResp.Error != tt.wantErr {
					t.Errorf("error = %q, want %q", apiResp.Error, tt.wantErr)
				}
				if invs, _ := repo.ListInvoices(context.Background(), tt.tenantID, "", "", ""); len(invs) != 0 {
					t.Errorf("expected 0 invoices persisted on failure, got %d", len(invs))
				}
				return
			}
			if !apiResp.Success {
				t.Fatalf("expected success=true, got error=%q", apiResp.Error)
			}
			if invs, _ := repo.ListInvoices(context.Background(), tt.tenantID, "", "", ""); len(invs) != tt.wantCount {
				t.Errorf("expected %d invoices persisted, got %d", tt.wantCount, len(invs))
			}
		})
	}
}

// TestAdminInvoiceRoutes_KeepGuardianFields is the criterion 3 regression (UX B6): the admin
// invoice routes still return the guardian contact fields.
func TestAdminInvoiceRoutes_KeepGuardianFields(t *testing.T) {
	repo := newMockFinanceRepository()
	inv := seedPortalInvoice(t, repo, "inv-admin-view", testSchoolID, portalChildID)
	app := setupPortalInvoiceApp(t, repo, repo)

	tests := []struct {
		name   string
		path   string
		isList bool
	}{
		{name: "admin detail", path: "/api/v1/invoices/" + inv.ID},
		{name: "admin list", path: "/api/v1/invoices", isList: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := doPortalGet(t, app, portalCall{path: tt.path, userID: "kc-user-admin", role: "SCHOOL_ADMIN"})
			if status != fiber.StatusOK {
				t.Fatalf("status = %d, want 200; body %s", status, body)
			}
			items := decodeData(t, body, tt.isList)
			if len(items) != 1 {
				t.Fatalf("got %d invoices, want 1: %s", len(items), body)
			}
			for _, k := range guardianKeys {
				if _, ok := items[0][k]; !ok {
					t.Fatalf("admin response is missing %q: %s", k, body)
				}
			}
		})
	}
}

func TestInvoiceHTTPHandler_CancelInvoice(t *testing.T) {
	tests := []struct {
		name       string
		paid       float64
		tenantID   string
		body       any
		wantStatus int
		wantError  string
	}{
		{name: "cancels an unpaid invoice", tenantID: testSchoolID, body: service.CancelInvoiceDTO{Reason: "Duplicate"}, wantStatus: fiber.StatusOK},
		{name: "a partly paid invoice cannot be cancelled", paid: 0.01, tenantID: testSchoolID, body: service.CancelInvoiceDTO{Reason: "x"}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrInvalidInvoiceCancel.Error()},
		{name: "another school cannot cancel it", tenantID: otherSchoolID, body: service.CancelInvoiceDTO{Reason: "x"}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrInvoiceNotFound.Error()},
		{name: "malformed JSON is rejected", tenantID: testSchoolID, body: `{`, wantStatus: fiber.StatusBadRequest, wantError: "Invalid request payload"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMockFinanceRepository()
			app := setupTestFinanceApp(t, repo, nil)
			inv := seedInvoice(t, repo, tt.paid)

			status, body := adminCall(t, app, http.MethodPost, "/api/v1/invoices/"+inv.ID+"/cancel", tt.tenantID, tt.body)
			if status != tt.wantStatus || body.Error != tt.wantError {
				t.Fatalf("status=%d error=%q, want %d %q", status, body.Error, tt.wantStatus, tt.wantError)
			}
			got, _ := repo.GetInvoice(context.Background(), testSchoolID, inv.ID)
			if cancelled := got.Status == domain.InvoiceStatusCancelled; cancelled != (tt.wantStatus == fiber.StatusOK) {
				t.Errorf("stored status = %s", got.Status)
			}
		})
	}
}

func TestInvoiceHTTPHandler_OnlinePaymentFlow(t *testing.T) {
	repo := newMockFinanceRepository()
	app := setupTestFinanceApp(t, repo, nil)
	inv := seedInvoice(t, repo, 0) // 500.00 due
	initiatePath := "/api/v1/invoices/" + inv.ID + "/payments/online"

	initiate := []struct {
		name       string
		tenantID   string
		body       any
		wantStatus int
		wantError  string
	}{
		{name: "an offline mode is refused", tenantID: testSchoolID, body: service.InitiateOnlinePaymentDTO{Amount: 100, Mode: domain.PaymentModeCash}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrInvalidPaymentMode.Error()},
		{name: "more than is due is refused", tenantID: testSchoolID, body: service.InitiateOnlinePaymentDTO{Amount: 500.01, Mode: domain.PaymentModeStripe}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrPaymentExceedsDue.Error()},
		{name: "a zero amount is refused", tenantID: testSchoolID, body: service.InitiateOnlinePaymentDTO{Amount: 0, Mode: domain.PaymentModeStripe}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrPaymentExceedsDue.Error()},
		{name: "another school's invoice is not found", tenantID: otherSchoolID, body: service.InitiateOnlinePaymentDTO{Amount: 100, Mode: domain.PaymentModeStripe}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrInvoiceNotFound.Error()},
		{name: "malformed JSON is rejected", tenantID: testSchoolID, body: `{`, wantStatus: fiber.StatusBadRequest, wantError: "Invalid request payload"},
	}
	for _, tt := range initiate {
		t.Run("initiate: "+tt.name, func(t *testing.T) {
			status, body := adminCall(t, app, http.MethodPost, initiatePath, tt.tenantID, tt.body)
			if status != tt.wantStatus || body.Error != tt.wantError {
				t.Fatalf("status=%d error=%q, want %d %q", status, body.Error, tt.wantStatus, tt.wantError)
			}
		})
	}

	status, body := adminCall(t, app, http.MethodPost, initiatePath, testSchoolID, service.InitiateOnlinePaymentDTO{Amount: 200.5, Mode: domain.PaymentModeABAPayway, GatewayReference: "aba-1"})
	if status != fiber.StatusCreated {
		t.Fatalf("initiate status = %d (%s), want 201", status, body.Error)
	}
	paymentID, _ := dataMap(t, body)["id"].(string)
	if dataMap(t, body)["status"] != string(domain.PaymentStatusRecorded) {
		t.Errorf("initiated payment status = %v, want RECORDED", dataMap(t, body)["status"])
	}
	if got, _ := repo.GetInvoice(context.Background(), testSchoolID, inv.ID); got.AmountPaid != 0 {
		t.Errorf("an unconfirmed online payment credited %v to the invoice", got.AmountPaid)
	}
	confirmPath := "/api/v1/payments/" + paymentID + "/confirm"

	confirm := []struct {
		name       string
		tenantID   string
		body       any
		wantStatus int
	}{
		{name: "an unknown result status is refused", tenantID: testSchoolID, body: service.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusRefunded}, wantStatus: fiber.StatusBadRequest},
		{name: "another school cannot confirm it", tenantID: otherSchoolID, body: service.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed}, wantStatus: fiber.StatusBadRequest},
		{name: "malformed JSON is rejected", tenantID: testSchoolID, body: `{`, wantStatus: fiber.StatusBadRequest},
		{name: "the owning school confirms it", tenantID: testSchoolID, body: service.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed}, wantStatus: fiber.StatusOK},
		{name: "a confirmed payment cannot be confirmed again", tenantID: testSchoolID, body: service.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed}, wantStatus: fiber.StatusBadRequest},
	}
	for _, tt := range confirm {
		t.Run("confirm: "+tt.name, func(t *testing.T) {
			status, body := adminCall(t, app, http.MethodPatch, confirmPath, tt.tenantID, tt.body)
			if status != tt.wantStatus {
				t.Fatalf("status = %d (%s), want %d", status, body.Error, tt.wantStatus)
			}
		})
	}

	got, _ := repo.GetInvoice(context.Background(), testSchoolID, inv.ID)
	if got.AmountPaid != 200.5 || got.AmountDue != 299.5 || got.Status != domain.InvoiceStatusPartiallyPaid {
		t.Errorf("after one confirmed 200.50 payment: paid=%v due=%v status=%s; want 200.5, 299.5, PARTIALLY_PAID", got.AmountPaid, got.AmountDue, got.Status)
	}

	t.Run("get payment is tenant scoped", func(t *testing.T) {
		if status, body := adminCall(t, app, http.MethodGet, "/api/v1/payments/"+paymentID, testSchoolID, nil); status != fiber.StatusOK || dataMap(t, body)["amount"] != 200.5 {
			t.Errorf("owner status=%d body=%+v, want 200 with amount 200.5", status, body)
		}
		if status, _ := adminCall(t, app, http.MethodGet, "/api/v1/payments/"+paymentID, otherSchoolID, nil); status != fiber.StatusNotFound {
			t.Errorf("other school status = %d, want 404", status)
		}
	})

	t.Run("payment lists are tenant scoped", func(t *testing.T) {
		_, body := adminCall(t, app, http.MethodGet, "/api/v1/invoices/"+inv.ID+"/payments", testSchoolID, nil)
		if n := len(dataList(t, body)); n != 1 {
			t.Errorf("invoice payments = %d, want 1", n)
		}
		_, body = adminCall(t, app, http.MethodGet, "/api/v1/invoices/"+inv.ID+"/payments", otherSchoolID, nil)
		if n := len(dataList(t, body)); n != 0 {
			t.Errorf("another school sees %d payments of this invoice, want 0", n)
		}
		_, body = adminCall(t, app, http.MethodGet, "/api/v1/payments?student_id=std-1", testSchoolID, nil)
		if n := len(dataList(t, body)); n != 1 {
			t.Errorf("student payments = %d, want 1", n)
		}
		_, body = adminCall(t, app, http.MethodGet, "/api/v1/payments", otherSchoolID, nil)
		if n := len(dataList(t, body)); n != 0 {
			t.Errorf("another school's payments = %d, want 0", n)
		}
	})

	t.Run("a confirmation the invoice can no longer take is refused and the payment ends FAILED", func(t *testing.T) {
		var ids []string
		for range 2 {
			status, body := adminCall(t, app, http.MethodPost, initiatePath, testSchoolID, service.InitiateOnlinePaymentDTO{Amount: 299.5, Mode: domain.PaymentModeStripe})
			if status != fiber.StatusCreated {
				t.Fatalf("initiate status = %d (%s), want 201", status, body.Error)
			}
			id, _ := dataMap(t, body)["id"].(string)
			ids = append(ids, id)
		}
		if status, body := adminCall(t, app, http.MethodPatch, "/api/v1/payments/"+ids[0]+"/confirm", testSchoolID, service.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed}); status != fiber.StatusOK {
			t.Fatalf("first confirm status = %d (%s), want 200", status, body.Error)
		}
		refusedPath := "/api/v1/payments/" + ids[1] + "/confirm"
		status, body := adminCall(t, app, http.MethodPatch, refusedPath, testSchoolID, service.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed})
		if status != fiber.StatusBadRequest || body.Error != domain.ErrPaymentExceedsDue.Error() {
			t.Fatalf("refused confirm status=%d error=%q, want 400 %q", status, body.Error, domain.ErrPaymentExceedsDue.Error())
		}
		if _, body := adminCall(t, app, http.MethodGet, "/api/v1/payments/"+ids[1], testSchoolID, nil); dataMap(t, body)["status"] != string(domain.PaymentStatusFailed) {
			t.Errorf("refused payment status = %v, want FAILED", dataMap(t, body)["status"])
		}
		if status, _ := adminCall(t, app, http.MethodPatch, refusedPath, testSchoolID, service.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed}); status != fiber.StatusBadRequest {
			t.Errorf("re-confirming a FAILED payment: status = %d, want 400", status)
		}
		if got, _ := repo.GetInvoice(context.Background(), testSchoolID, inv.ID); got.AmountPaid != 500 || got.Status != domain.InvoiceStatusPaid {
			t.Errorf("invoice paid=%v status=%s, want 500 PAID (the refused payment not applied)", got.AmountPaid, got.Status)
		}
	})
}

func TestInvoiceHTTPHandler_Reminders(t *testing.T) {
	repo := newMockFinanceRepository()
	app := setupTestFinanceApp(t, repo, nil)
	inv := seedInvoice(t, repo, 0)
	path := "/api/v1/invoices/" + inv.ID + "/reminders"

	tests := []struct {
		name       string
		tenantID   string
		body       any
		wantStatus int
	}{
		{name: "an SMS reminder goes to the guardian phone", tenantID: testSchoolID, body: service.SendReminderDTO{Channel: domain.ReminderChannelSMS}, wantStatus: fiber.StatusCreated},
		{name: "an unknown channel is refused", tenantID: testSchoolID, body: service.SendReminderDTO{Channel: "FAX"}, wantStatus: fiber.StatusBadRequest},
		{name: "another school cannot remind for it", tenantID: otherSchoolID, body: service.SendReminderDTO{Channel: domain.ReminderChannelEmail}, wantStatus: fiber.StatusBadRequest},
		{name: "malformed JSON is rejected", tenantID: testSchoolID, body: `{`, wantStatus: fiber.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := adminCall(t, app, http.MethodPost, path, tt.tenantID, tt.body)
			if status != tt.wantStatus {
				t.Fatalf("status = %d (%s), want %d", status, body.Error, tt.wantStatus)
			}
			if status == fiber.StatusCreated && dataMap(t, body)["sent_to_contact"] != inv.GuardianPhone {
				t.Errorf("reminder sent to %v, want %s", dataMap(t, body)["sent_to_contact"], inv.GuardianPhone)
			}
		})
	}

	t.Run("reminder logs are tenant scoped", func(t *testing.T) {
		_, body := adminCall(t, app, http.MethodGet, path, testSchoolID, nil)
		if n := len(dataList(t, body)); n != 1 {
			t.Errorf("own reminder logs = %d, want 1", n)
		}
		_, body = adminCall(t, app, http.MethodGet, path, otherSchoolID, nil)
		if n := len(dataList(t, body)); n != 0 {
			t.Errorf("another school sees %d reminder logs, want 0", n)
		}
	})
}

func TestInvoiceHTTPHandler_FinanceReports(t *testing.T) {
	repo := newMockFinanceRepository()
	app := setupTestFinanceApp(t, repo, nil)
	seedInvoice(t, repo, 200.25) // 500.00 billed, 299.75 owed
	overdue := seedInvoice(t, repo, 0)
	overdue.DueDate = time.Now().AddDate(0, 0, -3)
	if err := repo.UpdateInvoice(context.Background(), overdue); err != nil {
		t.Fatalf("UpdateInvoice() error: %v", err)
	}

	t.Run("collection summary covers only the school's own invoices", func(t *testing.T) {
		status, body := adminCall(t, app, http.MethodGet, "/api/v1/finance-reports/collection-summary?start_date=2026-01-01&end_date=2026-12-31", testSchoolID, nil)
		d := dataMap(t, body)
		if status != fiber.StatusOK || d["total_invoiced"] != float64(1000) || d["total_outstanding"] != 799.75 || d["start_date"] != "2026-01-01" {
			t.Errorf("status=%d summary=%v, want 200 with 1000 invoiced and 799.75 outstanding", status, d)
		}
		_, body = adminCall(t, app, http.MethodGet, "/api/v1/finance-reports/collection-summary", otherSchoolID, nil)
		if d := dataMap(t, body); d["invoice_count"] != float64(0) {
			t.Errorf("another school's summary counts %v invoices, want 0", d["invoice_count"])
		}
	})

	t.Run("refresh overdue marks only the school's own late invoice", func(t *testing.T) {
		status, body := adminCall(t, app, http.MethodPost, "/api/v1/finance-reports/refresh-overdue", otherSchoolID, nil)
		if status != fiber.StatusOK || dataMap(t, body)["refreshed_count"] != float64(0) {
			t.Errorf("other school: status=%d body=%+v, want 200 with 0 refreshed", status, body)
		}
		status, body = adminCall(t, app, http.MethodPost, "/api/v1/finance-reports/refresh-overdue", testSchoolID, nil)
		if status != fiber.StatusOK || dataMap(t, body)["refreshed_count"] != float64(1) {
			t.Errorf("own school: status=%d body=%+v, want 200 with 1 refreshed", status, body)
		}
		if got, _ := repo.GetInvoice(context.Background(), testSchoolID, overdue.ID); got.Status != domain.InvoiceStatusOverdue {
			t.Errorf("late invoice status = %s, want OVERDUE", got.Status)
		}
	})

	t.Run("defaulters answers with a list", func(t *testing.T) {
		if status, _ := adminCall(t, app, http.MethodGet, "/api/v1/finance-reports/defaulters?class_id=cls-g10&min_days_overdue=-4", testSchoolID, nil); status != fiber.StatusOK {
			t.Errorf("status = %d, want 200", status)
		}
	})

	t.Run("a teacher cannot read finance reports", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/finance-reports/collection-summary", nil)
		req.Header.Set("X-User-ID", "kc-user-teacher")
		req.Header.Set("X-User-Role", "TEACHER")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusForbidden {
			t.Fatalf("status = %d (err %v), want 403", resp.StatusCode, err)
		}
	})
}
