package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/billing/domain"
	billingService "github.com/ratanachh/skool-management/internal/billing/service"
	tenantDomain "github.com/ratanachh/skool-management/internal/tenant/domain"
	tenantService "github.com/ratanachh/skool-management/internal/tenant/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
)

// mockBillingTxRunner runs fn against the wrapped mockBillingRepository with a nil pgx.Tx. If
// the concrete repo supports it, it snapshots repo state before fn and restores it on error —
// real rollback semantics — since several subscription_service.go paths (e.g. CreateSubscription)
// now rely on the transaction itself to undo a partial write on failure, not a compensating update.
type mockBillingTxRunner struct {
	repo domain.BillingRepository
}

func (r *mockBillingTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error) error {
	concrete, ok := r.repo.(*mockBillingRepository)
	if !ok {
		return fn(ctx, r.repo, nil)
	}
	restore := concrete.snapshot()
	if err := fn(ctx, r.repo, nil); err != nil {
		restore()
		return err
	}
	return nil
}

// mockTenantTxRunner is the tenant-package equivalent, used when these billing tests build a real
// tenantService.TenantService as SubscriptionService's tenant-sync dependency.
type mockTenantTxRunner struct {
	repo tenantDomain.TenantRepository
}

func (r *mockTenantTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo tenantDomain.TenantRepository, tx pgx.Tx) error) error {
	return fn(ctx, r.repo, nil)
}

// mockOutboxAppender records every event a service method appends. Its method set structurally
// satisfies both internal/billing/service.OutboxAppender and internal/tenant/service.OutboxAppender.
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

// eventTypes returns the types of every event appended so far, in order.
func (o *mockOutboxAppender) eventTypes() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	types := make([]string, 0, len(o.appended))
	for _, evt := range o.appended {
		types = append(types, evt.Type)
	}
	return types
}

// sameCents compares two money amounts to the cent, the precision the database stores.
func sameCents(a float64, b float64) bool {
	return math.Round(a*100) == math.Round(b*100)
}

// failingOutboxAppender rejects every append, to prove a service's write is rolled back when its
// event cannot be stored in the same transaction.
type failingOutboxAppender struct{}

var errSimulatedOutboxFailure = &simulatedError{"simulated outbox failure"}

func (failingOutboxAppender) Append(_ context.Context, _ pgx.Tx, _ eventbus.Event) error {
	return errSimulatedOutboxFailure
}

// -------------------------------------------------------------
// In-Memory Mock Billing Repository
// -------------------------------------------------------------

type mockBillingRepository struct {
	mu            sync.RWMutex
	plans         map[string]*domain.SubscriptionPlan
	coupons       map[string]*domain.Coupon
	subscriptions map[string]*domain.TenantSubscription
	invoices      map[string]*domain.PlatformInvoice
	payments      map[string]*domain.Payment

	// failNextCreateInvoice, when true, makes the NEXT CreateInvoice call fail once (then resets),
	// used to test that a mid-batch failure never leaves other state (e.g. a subscription's
	// billing period) silently advanced without the invoice that was supposed to justify it.
	failNextCreateInvoice bool
}

func newMockBillingRepository() *mockBillingRepository {
	return &mockBillingRepository{
		plans:         make(map[string]*domain.SubscriptionPlan),
		coupons:       make(map[string]*domain.Coupon),
		subscriptions: make(map[string]*domain.TenantSubscription),
		invoices:      make(map[string]*domain.PlatformInvoice),
		payments:      make(map[string]*domain.Payment),
	}
}

// snapshot copies every map's current pointers (not the pointed-to structs — every mutating
// method above already replaces map entries with a fresh copy rather than mutating in place, so
// a shallow map copy is a faithful point-in-time snapshot) and returns a closure that restores
// them, giving mockBillingTxRunner real rollback-on-error semantics.
func (m *mockBillingRepository) snapshot() func() {
	m.mu.Lock()
	defer m.mu.Unlock()
	plans := make(map[string]*domain.SubscriptionPlan, len(m.plans))
	maps.Copy(plans, m.plans)
	coupons := make(map[string]*domain.Coupon, len(m.coupons))
	maps.Copy(coupons, m.coupons)
	subscriptions := make(map[string]*domain.TenantSubscription, len(m.subscriptions))
	maps.Copy(subscriptions, m.subscriptions)
	invoices := make(map[string]*domain.PlatformInvoice, len(m.invoices))
	maps.Copy(invoices, m.invoices)
	payments := make(map[string]*domain.Payment, len(m.payments))
	maps.Copy(payments, m.payments)
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.plans = plans
		m.coupons = coupons
		m.subscriptions = subscriptions
		m.invoices = invoices
		m.payments = payments
	}
}

func (m *mockBillingRepository) CreatePlan(ctx context.Context, plan *domain.SubscriptionPlan) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *plan
	m.plans[plan.ID] = &cp
	return nil
}
func (m *mockBillingRepository) GetPlan(ctx context.Context, id string) (*domain.SubscriptionPlan, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.plans[id]
	if !ok {
		return nil, domain.ErrPlanNotFound
	}
	cp := *p
	return &cp, nil
}
func (m *mockBillingRepository) ListPlans(ctx context.Context, activeOnly bool) ([]*domain.SubscriptionPlan, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.SubscriptionPlan
	for _, p := range m.plans {
		if p.IsActive || !activeOnly {
			cp := *p
			list = append(list, &cp)
		}
	}
	return list, nil
}
func (m *mockBillingRepository) UpdatePlan(ctx context.Context, plan *domain.SubscriptionPlan) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.plans[plan.ID]; !ok {
		return domain.ErrPlanNotFound
	}
	cp := *plan
	m.plans[plan.ID] = &cp
	return nil
}
func (m *mockBillingRepository) DeletePlan(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.plans[id]; !ok {
		return domain.ErrPlanNotFound
	}
	delete(m.plans, id)
	return nil
}

func (m *mockBillingRepository) CreateCoupon(ctx context.Context, coupon *domain.Coupon) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *coupon
	m.coupons[coupon.ID] = &cp
	return nil
}
func (m *mockBillingRepository) GetCoupon(ctx context.Context, id string) (*domain.Coupon, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.coupons[id]
	if !ok {
		return nil, domain.ErrCouponNotFound
	}
	cp := *c
	return &cp, nil
}
func (m *mockBillingRepository) GetCouponByCode(ctx context.Context, code string) (*domain.Coupon, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, c := range m.coupons {
		if c.Code == code {
			cp := *c
			return &cp, nil
		}
	}
	return nil, domain.ErrCouponNotFound
}
func (m *mockBillingRepository) ListCoupons(ctx context.Context, activeOnly bool) ([]*domain.Coupon, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Coupon
	for _, c := range m.coupons {
		if c.IsActive || !activeOnly {
			cp := *c
			list = append(list, &cp)
		}
	}
	return list, nil
}
func (m *mockBillingRepository) UpdateCoupon(ctx context.Context, coupon *domain.Coupon) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.coupons[coupon.ID]; !ok {
		return domain.ErrCouponNotFound
	}
	cp := *coupon
	m.coupons[coupon.ID] = &cp
	return nil
}
func (m *mockBillingRepository) IncrementCouponRedemption(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.coupons[id]
	if !ok {
		return domain.ErrCouponNotFound
	}
	c.RedemptionCount++
	return nil
}
func (m *mockBillingRepository) DeleteCoupon(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.coupons[id]; !ok {
		return domain.ErrCouponNotFound
	}
	delete(m.coupons, id)
	return nil
}

func (m *mockBillingRepository) CreateSubscription(ctx context.Context, sub *domain.TenantSubscription) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *sub
	m.subscriptions[sub.ID] = &cp
	return nil
}
func (m *mockBillingRepository) GetSubscription(ctx context.Context, id string) (*domain.TenantSubscription, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.subscriptions[id]
	if !ok {
		return nil, domain.ErrSubscriptionNotFound
	}
	cp := *s
	if plan, ok := m.plans[s.PlanID]; ok {
		cp.PlanName = plan.Name
	}
	return &cp, nil
}
func (m *mockBillingRepository) GetActiveSubscriptionByTenant(ctx context.Context, tenantID string) (*domain.TenantSubscription, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, s := range m.subscriptions {
		if s.TenantID == tenantID && s.Status != domain.SubscriptionStatusCancelled {
			cp := *s
			return &cp, nil
		}
	}
	return nil, domain.ErrSubscriptionNotFound
}
func (m *mockBillingRepository) ListSubscriptions(ctx context.Context, tenantID string, status string) ([]*domain.TenantSubscription, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.TenantSubscription
	for _, s := range m.subscriptions {
		if (s.TenantID == tenantID || tenantID == "") && (string(s.Status) == status || status == "") {
			cp := *s
			list = append(list, &cp)
		}
	}
	return list, nil
}
func (m *mockBillingRepository) ListSubscriptionsDueForRenewal(ctx context.Context, asOf time.Time) ([]*domain.TenantSubscription, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.TenantSubscription
	for _, s := range m.subscriptions {
		if (s.Status == domain.SubscriptionStatusTrialing || s.Status == domain.SubscriptionStatusActive) &&
			!s.CurrentPeriodEnd.After(asOf) {
			cp := *s
			list = append(list, &cp)
		}
	}
	return list, nil
}
func (m *mockBillingRepository) ListPastDueSubscriptions(ctx context.Context, asOf time.Time) ([]*domain.TenantSubscription, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.TenantSubscription
	for _, s := range m.subscriptions {
		if s.Status == domain.SubscriptionStatusPastDue {
			cp := *s
			list = append(list, &cp)
		}
	}
	return list, nil
}
func (m *mockBillingRepository) UpdateSubscription(ctx context.Context, sub *domain.TenantSubscription) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.subscriptions[sub.ID]; !ok {
		return domain.ErrSubscriptionNotFound
	}
	cp := *sub
	m.subscriptions[sub.ID] = &cp
	return nil
}

func (m *mockBillingRepository) CreateInvoice(ctx context.Context, inv *domain.PlatformInvoice) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failNextCreateInvoice {
		m.failNextCreateInvoice = false
		return errSimulatedInvoiceFailure
	}
	cp := *inv
	m.invoices[inv.ID] = &cp
	return nil
}
func (m *mockBillingRepository) GetInvoice(ctx context.Context, id string) (*domain.PlatformInvoice, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inv, ok := m.invoices[id]
	if !ok {
		return nil, domain.ErrInvoiceNotFound
	}
	cp := *inv
	return &cp, nil
}
func (m *mockBillingRepository) GetInvoiceForUpdate(ctx context.Context, tenantID string, id string) (*domain.PlatformInvoice, error) {
	inv, err := m.GetInvoice(ctx, id)
	if err != nil {
		return nil, err
	}
	if inv.TenantID != tenantID {
		return nil, domain.ErrInvoiceNotFound
	}
	return inv, nil
}
func (m *mockBillingRepository) ListInvoices(ctx context.Context, tenantID string, status string) ([]*domain.PlatformInvoice, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.PlatformInvoice
	for _, inv := range m.invoices {
		if (inv.TenantID == tenantID || tenantID == "") && (string(inv.Status) == status || status == "") {
			cp := *inv
			list = append(list, &cp)
		}
	}
	return list, nil
}
func (m *mockBillingRepository) UpdateInvoice(ctx context.Context, inv *domain.PlatformInvoice) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.invoices[inv.ID]; !ok {
		return domain.ErrInvoiceNotFound
	}
	cp := *inv
	m.invoices[inv.ID] = &cp
	return nil
}
func (m *mockBillingRepository) ListOverdueCandidates(ctx context.Context, asOf time.Time) ([]*domain.PlatformInvoice, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.PlatformInvoice
	for _, inv := range m.invoices {
		if inv.AmountDue > 0 && inv.Status != domain.InvoiceStatusCancelled && inv.Status != domain.InvoiceStatusPaid {
			cp := *inv
			list = append(list, &cp)
		}
	}
	return list, nil
}

func (m *mockBillingRepository) CreatePayment(ctx context.Context, p *domain.Payment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *p
	m.payments[p.ID] = &cp
	return nil
}
func (m *mockBillingRepository) GetPayment(ctx context.Context, id string) (*domain.Payment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.payments[id]
	if !ok {
		return nil, domain.ErrPaymentNotFound
	}
	cp := *p
	return &cp, nil
}
func (m *mockBillingRepository) ListPaymentsByInvoice(ctx context.Context, invoiceID string) ([]*domain.Payment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Payment
	for _, p := range m.payments {
		if p.InvoiceID == invoiceID {
			cp := *p
			list = append(list, &cp)
		}
	}
	return list, nil
}
func (m *mockBillingRepository) UpdatePaymentStatus(ctx context.Context, id string, status domain.PaymentStatus) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.payments[id]
	if !ok {
		return domain.ErrPaymentNotFound
	}
	p.Status = status
	return nil
}

var errSimulatedInvoiceFailure = &simulatedError{"simulated invoice creation failure"}

type simulatedError struct{ msg string }

func (e *simulatedError) Error() string { return e.msg }

// -------------------------------------------------------------
// In-Memory Mock Tenant Repository (real tenantService.TenantService wraps this)
// -------------------------------------------------------------

type mockTenantRepository struct {
	mu      sync.RWMutex
	tenants map[string]*tenantDomain.SchoolTenant
}

func newMockTenantRepository() *mockTenantRepository {
	return &mockTenantRepository{tenants: make(map[string]*tenantDomain.SchoolTenant)}
}

func (m *mockTenantRepository) Save(ctx context.Context, tenant *tenantDomain.SchoolTenant) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *tenant
	m.tenants[tenant.ID] = &cp
	return nil
}
func (m *mockTenantRepository) FindByID(ctx context.Context, id string) (*tenantDomain.SchoolTenant, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.tenants[id]
	if !ok {
		return nil, tenantDomain.ErrTenantNotFound
	}
	cp := *t
	return &cp, nil
}
func (m *mockTenantRepository) FindBySubdomain(ctx context.Context, subdomain string) (*tenantDomain.SchoolTenant, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, t := range m.tenants {
		if t.Subdomain == subdomain {
			cp := *t
			return &cp, nil
		}
	}
	return nil, tenantDomain.ErrTenantNotFound
}
func (m *mockTenantRepository) List(ctx context.Context, status tenantDomain.TenantStatus, offset, limit int) ([]*tenantDomain.SchoolTenant, int64, error) {
	return nil, 0, nil
}
func (m *mockTenantRepository) Update(ctx context.Context, tenant *tenantDomain.SchoolTenant) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.tenants[tenant.ID]; !ok {
		return tenantDomain.ErrTenantNotFound
	}
	cp := *tenant
	m.tenants[tenant.ID] = &cp
	return nil
}
func (m *mockTenantRepository) Delete(ctx context.Context, id string) error { return nil }
func (m *mockTenantRepository) FindByIDForUpdate(ctx context.Context, id string) (*tenantDomain.SchoolTenant, error) {
	return m.FindByID(ctx, id)
}

func (m *mockTenantRepository) UpdateSettings(ctx context.Context, tenant *tenantDomain.SchoolTenant) error {
	return nil
}

// MarkBillingStatusAt: these tests send no billing events, so every event is the newest.
func (m *mockTenantRepository) MarkBillingStatusAt(ctx context.Context, id string, at time.Time) (bool, error) {
	return true, nil
}

func (m *mockTenantRepository) UpdateStatus(ctx context.Context, id string, status tenantDomain.TenantStatus) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tenants[id]
	if !ok {
		return tenantDomain.ErrTenantNotFound
	}
	cp := *t
	cp.Status = status
	m.tenants[id] = &cp
	return nil
}

func (m *mockTenantRepository) ExistsByCustomDomain(ctx context.Context, customDomain string) (bool, error) {
	return false, nil
}
func (m *mockTenantRepository) ExistsBySubdomain(ctx context.Context, subdomain string) (bool, error) {
	return false, nil
}

// -------------------------------------------------------------
// Fake member-service (ListStudents, for usage-based metering)
// -------------------------------------------------------------

func newFakeMemberService(t *testing.T, studentCount int) *httptest.Server {
	t.Helper()
	students := make([]memberclient.Student, studentCount)
	for i := range students {
		students[i] = memberclient.Student{ID: "std-" + string(rune('a'+i))}
	}
	srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": students})
	})
	t.Cleanup(srv.Close)
	return srv
}

const testTenantID = "tenant-greenwood-uuid-001"

// newTestSubscriptionService wires a SubscriptionService with mock billing + tenant repos and a
// fake member-service, exactly mirroring the real cmd/tenant-service dependency graph, and seeds a
// tenant record so tenantSvc.UpdateTenantStatus calls succeed.
func newTestSubscriptionService(t *testing.T, billingRepo *mockBillingRepository, studentCount int) *billingService.SubscriptionService {
	t.Helper()
	tenantRepo := newMockTenantRepository()
	tenantSvc := tenantService.NewTenantService(tenantRepo, &mockTenantTxRunner{repo: tenantRepo}, &mockOutboxAppender{})

	if err := tenantRepo.Save(context.Background(), &tenantDomain.SchoolTenant{
		ID: testTenantID, Name: "Greenwood Academy", Subdomain: "greenwood", Email: "admin@greenwood.edu",
		Status: tenantDomain.StatusTrial, TrialEndsAt: time.Now().AddDate(0, 1, 0),
	}); err != nil {
		t.Fatalf("failed to seed tenant: %v", err)
	}

	memberSrv := newFakeMemberService(t, studentCount)
	memberClient := memberclienttest.NewClient(memberSrv.URL)

	return billingService.NewSubscriptionService(billingRepo, tenantSvc, memberClient, &mockBillingTxRunner{repo: billingRepo}, &mockOutboxAppender{})
}

func seedPlan(t *testing.T, repo *mockBillingRepository, plan *domain.SubscriptionPlan) *domain.SubscriptionPlan {
	t.Helper()
	if plan.ID == "" {
		plan.ID = uuid.New().String()
	}
	now := time.Now()
	plan.CreatedAt, plan.UpdatedAt = now, now
	plan.IsActive = true
	if err := plan.Validate(); err != nil {
		t.Fatalf("invalid seeded plan: %v", err)
	}
	if err := repo.CreatePlan(context.Background(), plan); err != nil {
		t.Fatalf("failed to seed plan: %v", err)
	}
	return plan
}

func TestSubscriptionService_CreateSubscription(t *testing.T) {
	t.Run("happy - creates an active subscription, bills the first invoice, and activates the tenant", func(t *testing.T) {
		repo := newMockBillingRepository()
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Growth", PricingModel: domain.PricingModelPerStudent, PricePerStudent: 5, BillingCycle: domain.BillingCycleMonthly})
		svc := newTestSubscriptionService(t, repo, 100)

		sub, err := svc.CreateSubscription(context.Background(), billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
		if err != nil {
			t.Fatalf("CreateSubscription() failed: %v", err)
		}
		if sub.Status != domain.SubscriptionStatusActive {
			t.Errorf("expected ACTIVE status, got %s", sub.Status)
		}

		invoices, err := repo.ListInvoices(context.Background(), testTenantID, "")
		if err != nil || len(invoices) != 1 {
			t.Fatalf("expected 1 first invoice, got %d (err: %v)", len(invoices), err)
		}
		if invoices[0].TotalAmount != 500 { // 100 students * $5
			t.Errorf("expected first invoice total of 500, got %v", invoices[0].TotalAmount)
		}
	})

	t.Run("happy - a trial subscription bills no invoice until the trial ends", func(t *testing.T) {
		repo := newMockBillingRepository()
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 99, BillingCycle: domain.BillingCycleMonthly})
		svc := newTestSubscriptionService(t, repo, 10)

		sub, err := svc.CreateSubscription(context.Background(), billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID, TrialDays: 14})
		if err != nil {
			t.Fatalf("CreateSubscription() failed: %v", err)
		}
		if sub.Status != domain.SubscriptionStatusTrialing {
			t.Errorf("expected TRIALING status, got %s", sub.Status)
		}
		invoices, err := repo.ListInvoices(context.Background(), testTenantID, "")
		if err != nil || len(invoices) != 0 {
			t.Fatalf("expected 0 invoices during trial, got %d (err: %v)", len(invoices), err)
		}
	})

	t.Run("unhappy - a tenant cannot have two active subscriptions", func(t *testing.T) {
		repo := newMockBillingRepository()
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 99})
		svc := newTestSubscriptionService(t, repo, 10)

		if _, err := svc.CreateSubscription(context.Background(), billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID}); err != nil {
			t.Fatalf("first CreateSubscription() failed: %v", err)
		}
		if _, err := svc.CreateSubscription(context.Background(), billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID}); err != domain.ErrSubscriptionAlreadyExists {
			t.Errorf("expected ErrSubscriptionAlreadyExists, got %v", err)
		}
	})

	t.Run("happy - applies a coupon discount to the first invoice and increments its redemption count", func(t *testing.T) {
		repo := newMockBillingRepository()
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Growth", PricingModel: domain.PricingModelFlatFee, FlatPrice: 200})
		now := time.Now()
		coupon := &domain.Coupon{ID: "cpn-1", Code: "WELCOME20", Type: domain.CouponTypePercentage, Value: 20, IsActive: true, CreatedAt: now, UpdatedAt: now}
		if err := repo.CreateCoupon(context.Background(), coupon); err != nil {
			t.Fatalf("failed to seed coupon: %v", err)
		}
		svc := newTestSubscriptionService(t, repo, 10)

		if _, err := svc.CreateSubscription(context.Background(), billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID, CouponCode: "WELCOME20"}); err != nil {
			t.Fatalf("CreateSubscription() failed: %v", err)
		}
		invoices, _ := repo.ListInvoices(context.Background(), testTenantID, "")
		if len(invoices) != 1 || invoices[0].TotalAmount != 160 { // 200 - 20%
			t.Fatalf("expected discounted invoice total of 160, got %+v", invoices)
		}
		redeemed, err := repo.GetCoupon(context.Background(), coupon.ID)
		if err != nil || redeemed.RedemptionCount != 1 {
			t.Errorf("expected coupon redemption count to be 1, got %d (err: %v)", redeemed.RedemptionCount, err)
		}
	})

	t.Run("unhappy - first-invoice generation failure rolls the subscription back to CANCELLED, freeing a retry", func(t *testing.T) {
		repo := newMockBillingRepository()
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 99})
		svc := newTestSubscriptionService(t, repo, 10)

		repo.mu.Lock()
		repo.failNextCreateInvoice = true
		repo.mu.Unlock()

		_, err := svc.CreateSubscription(context.Background(), billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
		if err == nil {
			t.Fatal("expected an error when invoice creation fails")
		}

		// The active-subscription lookup must not see a rolled-back subscription, so a retry succeeds.
		if _, err := svc.CreateSubscription(context.Background(), billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID}); err != nil {
			t.Fatalf("expected retry after rollback to succeed, got: %v", err)
		}
	})
}

func TestSubscriptionService_ChangePlan(t *testing.T) {
	repo := newMockBillingRepository()
	starter := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 100, BillingCycle: domain.BillingCycleMonthly})
	growth := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Growth", PricingModel: domain.PricingModelFlatFee, FlatPrice: 300, BillingCycle: domain.BillingCycleMonthly})
	svc := newTestSubscriptionService(t, repo, 10)
	ctx := context.Background()

	sub, err := svc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: starter.ID})
	if err != nil {
		t.Fatalf("CreateSubscription() failed: %v", err)
	}

	t.Run("happy - upgrading mid-cycle generates a prorated proration invoice", func(t *testing.T) {
		result, err := svc.ChangePlan(ctx, sub.ID, billingService.ChangePlanDTO{NewPlanID: growth.ID})
		if err != nil {
			t.Fatalf("ChangePlan() failed: %v", err)
		}
		if result.Subscription.PlanID != growth.ID {
			t.Errorf("expected plan to switch to %s, got %s", growth.ID, result.Subscription.PlanID)
		}
		if result.Proration.NetAmount <= 0 {
			t.Errorf("expected a positive net charge for an upgrade, got %v", result.Proration.NetAmount)
		}

		invoices, _ := repo.ListInvoices(ctx, testTenantID, "")
		var prorationInvoiceCount int
		for _, inv := range invoices {
			if inv.SubscriptionID == sub.ID && inv.TotalAmount == result.Proration.NetAmount {
				prorationInvoiceCount++
			}
		}
		if prorationInvoiceCount != 1 {
			t.Errorf("expected exactly 1 proration invoice matching the net charge, found %d among %d invoices", prorationInvoiceCount, len(invoices))
		}
	})

	t.Run("happy - downgrading credits the subscription's balance instead of invoicing", func(t *testing.T) {
		before, _ := repo.ListInvoices(ctx, testTenantID, "")
		result, err := svc.ChangePlan(ctx, sub.ID, billingService.ChangePlanDTO{NewPlanID: starter.ID})
		if err != nil {
			t.Fatalf("ChangePlan() (downgrade) failed: %v", err)
		}
		if result.Proration.NetAmount >= 0 {
			t.Fatalf("expected a negative net amount for a downgrade, got %v", result.Proration.NetAmount)
		}
		if result.Subscription.CreditBalance <= 0 {
			t.Errorf("expected a positive credit balance after downgrading, got %v", result.Subscription.CreditBalance)
		}
		after, _ := repo.ListInvoices(ctx, testTenantID, "")
		if len(after) != len(before) {
			t.Errorf("expected no new invoice for a downgrade (credit-only), invoice count went from %d to %d", len(before), len(after))
		}
	})
}

func TestSubscriptionService_ChangePlanAddsTheDowngradeCreditExactlyToTheCent(t *testing.T) {
	repo := newMockBillingRepository()
	basic := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Basic", PricingModel: domain.PricingModelFlatFee, FlatPrice: 0.40, BillingCycle: domain.BillingCycleMonthly})
	zero := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Zero", PricingModel: domain.PricingModelFlatFee, FlatPrice: 0, BillingCycle: domain.BillingCycleMonthly})
	svc := newTestSubscriptionService(t, repo, 10)
	ctx := context.Background()

	sub, err := svc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: basic.ID})
	if err != nil {
		t.Fatalf("CreateSubscription() failed: %v", err)
	}
	// 15 of 30 days left: the downgrade credits half of 0.40, on top of an existing 0.10.
	repo.mu.Lock()
	repo.subscriptions[sub.ID].CreditBalance = 0.10
	repo.subscriptions[sub.ID].CurrentPeriodEnd = time.Now().Add(15*24*time.Hour + 12*time.Hour)
	repo.mu.Unlock()

	result, err := svc.ChangePlan(ctx, sub.ID, billingService.ChangePlanDTO{NewPlanID: zero.ID})
	if err != nil {
		t.Fatalf("ChangePlan() failed: %v", err)
	}
	if result.Proration.NetAmount != -0.20 {
		t.Errorf("Proration.NetAmount = %v, want -0.20", result.Proration.NetAmount)
	}
	if result.Subscription.CreditBalance != 0.30 {
		t.Errorf("CreditBalance = %v, want exactly 0.30", result.Subscription.CreditBalance)
	}
}

func TestSubscriptionService_GetSubscription(t *testing.T) {
	repo := newMockBillingRepository()
	plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 99})
	svc := newTestSubscriptionService(t, repo, 10)
	ctx := context.Background()

	created, err := svc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
	if err != nil {
		t.Fatalf("CreateSubscription() failed: %v", err)
	}

	tests := []struct {
		name    string
		id      string
		wantErr error
	}{
		{"an existing subscription is returned with its plan", created.ID, nil},
		{"an unknown subscription is not found", "sub-unknown", domain.ErrSubscriptionNotFound},
		{"an empty id is not found", "", domain.ErrSubscriptionNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := svc.GetSubscription(ctx, tt.id)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("GetSubscription(%q) error = %v, want %v", tt.id, err, tt.wantErr)
			}
			if tt.wantErr != nil {
				return
			}
			if got.ID != created.ID || got.TenantID != testTenantID || got.PlanID != plan.ID || got.PlanName != "Starter" {
				t.Errorf("GetSubscription() = %+v", got)
			}
		})
	}
}

func TestSubscriptionService_ListSubscriptions(t *testing.T) {
	repo := newMockBillingRepository()
	plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 99})
	svc := newTestSubscriptionService(t, repo, 10)
	ctx := context.Background()

	active, err := svc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
	if err != nil {
		t.Fatalf("CreateSubscription() failed: %v", err)
	}
	now := time.Now()
	other := &domain.TenantSubscription{
		ID: "sub-other-tenant", TenantID: "tenant-other", PlanID: plan.ID, BillingCycle: domain.BillingCycleMonthly,
		CurrentPeriodStart: now, CurrentPeriodEnd: now.AddDate(0, 1, 0), Status: domain.SubscriptionStatusPastDue,
	}
	if err := repo.CreateSubscription(ctx, other); err != nil {
		t.Fatalf("failed to seed a second subscription: %v", err)
	}

	tests := []struct {
		name     string
		tenantID string
		status   string
		wantIDs  []string
	}{
		{"all tenants and statuses", "", "", []string{active.ID, other.ID}},
		{"one tenant only", testTenantID, "", []string{active.ID}},
		{"one status only", "", "PAST_DUE", []string{other.ID}},
		{"tenant and status together", "tenant-other", "PAST_DUE", []string{other.ID}},
		{"a status the tenant does not have", testTenantID, "PAST_DUE", nil},
		{"an unknown tenant", "tenant-unknown", "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := svc.ListSubscriptions(ctx, tt.tenantID, tt.status)
			if err != nil {
				t.Fatalf("ListSubscriptions() failed: %v", err)
			}
			gotIDs := make([]string, 0, len(got))
			for _, sub := range got {
				gotIDs = append(gotIDs, sub.ID)
			}
			sort.Strings(gotIDs)
			wantIDs := append([]string{}, tt.wantIDs...)
			sort.Strings(wantIDs)
			if strings.Join(gotIDs, ",") != strings.Join(wantIDs, ",") {
				t.Errorf("ListSubscriptions(%q, %q) = %v, want %v", tt.tenantID, tt.status, gotIDs, wantIDs)
			}
		})
	}
}

func TestSubscriptionService_CancelSubscription(t *testing.T) {
	// Each subtest gets its own fresh repo/service/subscription: CreateSubscription enforces one
	// active subscription per tenant, so subtests must not share mutable state — a subscription
	// left ACTIVE (e.g. by the "cancel at period end" case) would otherwise block the next
	// subtest's CreateSubscription call with ErrSubscriptionAlreadyExists.
	newSubForSubtest := func(t *testing.T) (*billingService.SubscriptionService, *domain.TenantSubscription) {
		t.Helper()
		repo := newMockBillingRepository()
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 99})
		svc := newTestSubscriptionService(t, repo, 10)
		sub, err := svc.CreateSubscription(context.Background(), billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
		if err != nil {
			t.Fatalf("CreateSubscription() failed: %v", err)
		}
		return svc, sub
	}

	t.Run("happy - cancels immediately", func(t *testing.T) {
		svc, sub := newSubForSubtest(t)
		cancelled, err := svc.CancelSubscription(context.Background(), sub.ID, billingService.CancelSubscriptionDTO{AtPeriodEnd: false})
		if err != nil {
			t.Fatalf("CancelSubscription() failed: %v", err)
		}
		if cancelled.Status != domain.SubscriptionStatusCancelled {
			t.Errorf("expected CANCELLED, got %s", cancelled.Status)
		}
	})

	t.Run("happy - cancel at period end only flags the subscription", func(t *testing.T) {
		svc, sub := newSubForSubtest(t)
		updated, err := svc.CancelSubscription(context.Background(), sub.ID, billingService.CancelSubscriptionDTO{AtPeriodEnd: true})
		if err != nil {
			t.Fatalf("CancelSubscription() failed: %v", err)
		}
		if updated.Status != domain.SubscriptionStatusActive || !updated.CancelAtPeriodEnd {
			t.Errorf("expected the subscription to stay ACTIVE with CancelAtPeriodEnd=true, got status=%s flag=%v", updated.Status, updated.CancelAtPeriodEnd)
		}
	})

	t.Run("unhappy - cannot cancel an already-cancelled subscription", func(t *testing.T) {
		svc, sub := newSubForSubtest(t)
		if _, err := svc.CancelSubscription(context.Background(), sub.ID, billingService.CancelSubscriptionDTO{}); err != nil {
			t.Fatalf("first cancel failed: %v", err)
		}
		if _, err := svc.CancelSubscription(context.Background(), sub.ID, billingService.CancelSubscriptionDTO{}); err != domain.ErrSubscriptionCancelled {
			t.Errorf("expected ErrSubscriptionCancelled, got %v", err)
		}
	})
}

func TestSubscriptionService_ProcessRenewals(t *testing.T) {
	t.Run("happy - rolls the period forward and bills a new invoice", func(t *testing.T) {
		repo := newMockBillingRepository()
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 100, BillingCycle: domain.BillingCycleMonthly})
		svc := newTestSubscriptionService(t, repo, 10)
		ctx := context.Background()

		sub, err := svc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
		if err != nil {
			t.Fatalf("CreateSubscription() failed: %v", err)
		}
		// Force the subscription's period to already be over so ProcessRenewals picks it up.
		forceSubscriptionPeriodInPast(t, repo, sub.ID)

		result, err := svc.ProcessRenewals(ctx)
		if err != nil {
			t.Fatalf("ProcessRenewals() failed: %v", err)
		}
		if result.Renewed != 1 {
			t.Fatalf("expected 1 subscription renewed, got %d", result.Renewed)
		}
		invoices, _ := repo.ListInvoices(ctx, testTenantID, "")
		if len(invoices) != 2 { // first invoice + renewal invoice
			t.Errorf("expected 2 invoices after renewal (first + renewal), got %d", len(invoices))
		}
	})

	t.Run("the renewal follows the subscription's billing cycle in its period and invoice label", func(t *testing.T) {
		periodEnd := time.Date(2025, 3, 15, 10, 0, 0, 0, time.UTC)
		tests := []struct {
			name      string
			cycle     domain.BillingCycle
			wantEnd   time.Time
			wantLabel string
		}{
			{"monthly renews for one month, labelled by month", domain.BillingCycleMonthly, time.Date(2025, 4, 15, 10, 0, 0, 0, time.UTC), "March 2025"},
			{"yearly renews for one year, labelled by year", domain.BillingCycleYearly, time.Date(2026, 3, 15, 10, 0, 0, 0, time.UTC), "2025 Annual"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				repo := newMockBillingRepository()
				plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 100, BillingCycle: tt.cycle})
				svc := newTestSubscriptionService(t, repo, 10)
				ctx := context.Background()

				sub, err := svc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
				if err != nil {
					t.Fatalf("CreateSubscription() failed: %v", err)
				}
				wantFirstEnd := sub.CurrentPeriodStart.AddDate(0, 1, 0)
				if tt.cycle == domain.BillingCycleYearly {
					wantFirstEnd = sub.CurrentPeriodStart.AddDate(1, 0, 0)
				}
				if !sub.CurrentPeriodEnd.Equal(wantFirstEnd) {
					t.Errorf("first period ends %v, want %v", sub.CurrentPeriodEnd, wantFirstEnd)
				}

				repo.mu.Lock()
				repo.subscriptions[sub.ID].CurrentPeriodStart = periodEnd.AddDate(0, -1, 0)
				repo.subscriptions[sub.ID].CurrentPeriodEnd = periodEnd
				repo.mu.Unlock()

				if _, err := svc.ProcessRenewals(ctx); err != nil {
					t.Fatalf("ProcessRenewals() failed: %v", err)
				}
				renewed, err := repo.GetSubscription(ctx, sub.ID)
				if err != nil {
					t.Fatal(err)
				}
				if !renewed.CurrentPeriodStart.Equal(periodEnd) || !renewed.CurrentPeriodEnd.Equal(tt.wantEnd) {
					t.Errorf("renewed period = %v .. %v, want %v .. %v", renewed.CurrentPeriodStart, renewed.CurrentPeriodEnd, periodEnd, tt.wantEnd)
				}
				invoices, _ := repo.ListInvoices(ctx, testTenantID, "")
				var labels []string
				found := false
				for _, inv := range invoices {
					labels = append(labels, inv.PeriodLabel)
					if inv.PeriodLabel == tt.wantLabel && inv.IssueDate.Equal(periodEnd) {
						found = true
					}
				}
				if !found {
					t.Errorf("no renewal invoice labelled %q issued %v; labels = %v", tt.wantLabel, periodEnd, labels)
				}
			})
		}
	})

	t.Run("credit balance covers the renewal up to its price and carries the rest forward", func(t *testing.T) {
		tests := []struct {
			name          string
			credit        float64
			wantDiscount  float64
			wantDue       float64
			wantRemaining float64
		}{
			{name: "credit larger than the invoice", credit: 250.30, wantDiscount: 100, wantDue: 0, wantRemaining: 150.30},
			{name: "credit equal to the invoice", credit: 100, wantDiscount: 100, wantDue: 0, wantRemaining: 0},
			{name: "credit smaller than the invoice", credit: 30.10, wantDiscount: 30.10, wantDue: 69.90, wantRemaining: 0},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				repo := newMockBillingRepository()
				plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 100, BillingCycle: domain.BillingCycleMonthly})
				svc := newTestSubscriptionService(t, repo, 10)
				ctx := context.Background()

				sub, err := svc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
				if err != nil {
					t.Fatalf("CreateSubscription() failed: %v", err)
				}
				forceSubscriptionPeriodInPast(t, repo, sub.ID)
				repo.mu.Lock()
				repo.subscriptions[sub.ID].CreditBalance = tt.credit
				before := make(map[string]bool, len(repo.invoices))
				for id := range repo.invoices {
					before[id] = true
				}
				repo.mu.Unlock()

				if _, err := svc.ProcessRenewals(ctx); err != nil {
					t.Fatalf("ProcessRenewals() failed: %v", err)
				}

				invoices, _ := repo.ListInvoices(ctx, testTenantID, "")
				var renewal *domain.PlatformInvoice
				for _, inv := range invoices {
					if !before[inv.ID] {
						renewal = inv
					}
				}
				if renewal == nil {
					t.Fatal("no renewal invoice was created")
				}
				if renewal.DiscountTotal != tt.wantDiscount || renewal.AmountDue != tt.wantDue {
					t.Errorf("renewal discount %v due %v, want discount %v due %v", renewal.DiscountTotal, renewal.AmountDue, tt.wantDiscount, tt.wantDue)
				}
				reloaded, err := repo.GetSubscription(ctx, sub.ID)
				if err != nil {
					t.Fatal(err)
				}
				if reloaded.CreditBalance != tt.wantRemaining {
					t.Errorf("credit balance after renewal = %v, want %v", reloaded.CreditBalance, tt.wantRemaining)
				}
			})
		}
	})

	t.Run("unhappy - a failed renewal invoice never leaves the subscription's period silently advanced", func(t *testing.T) {
		repo := newMockBillingRepository()
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 100, BillingCycle: domain.BillingCycleMonthly})
		svc := newTestSubscriptionService(t, repo, 10)
		ctx := context.Background()

		sub, err := svc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
		if err != nil {
			t.Fatalf("CreateSubscription() failed: %v", err)
		}
		originalPeriodEnd := forceSubscriptionPeriodInPast(t, repo, sub.ID)

		repo.mu.Lock()
		repo.failNextCreateInvoice = true
		repo.mu.Unlock()

		if _, err := svc.ProcessRenewals(ctx); err == nil {
			t.Fatal("expected ProcessRenewals() to surface the simulated invoice failure")
		}

		reloaded, err := repo.GetSubscription(ctx, sub.ID)
		if err != nil {
			t.Fatalf("failed to reload subscription: %v", err)
		}
		if !reloaded.CurrentPeriodEnd.Equal(originalPeriodEnd) {
			t.Errorf("expected current_period_end to remain at %v after a failed renewal, got %v (period was silently advanced)", originalPeriodEnd, reloaded.CurrentPeriodEnd)
		}
	})

	t.Run("happy - a subscription flagged cancel-at-period-end is cancelled instead of renewed", func(t *testing.T) {
		repo := newMockBillingRepository()
		plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 100})
		svc := newTestSubscriptionService(t, repo, 10)
		ctx := context.Background()

		sub, err := svc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
		if err != nil {
			t.Fatalf("CreateSubscription() failed: %v", err)
		}
		if _, err := svc.CancelSubscription(ctx, sub.ID, billingService.CancelSubscriptionDTO{AtPeriodEnd: true}); err != nil {
			t.Fatalf("CancelSubscription() failed: %v", err)
		}
		forceSubscriptionPeriodInPast(t, repo, sub.ID)

		result, err := svc.ProcessRenewals(ctx)
		if err != nil {
			t.Fatalf("ProcessRenewals() failed: %v", err)
		}
		if result.Cancelled != 1 || result.Renewed != 0 {
			t.Errorf("expected 1 cancelled / 0 renewed, got %d cancelled / %d renewed", result.Cancelled, result.Renewed)
		}
	})
}

func TestSubscriptionService_ProcessDunning(t *testing.T) {
	repo := newMockBillingRepository()
	plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 100})
	svc := newTestSubscriptionService(t, repo, 10)
	ctx := context.Background()

	sub, err := svc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
	if err != nil {
		t.Fatalf("CreateSubscription() failed: %v", err)
	}

	t.Run("happy - a payment failure moves the subscription to PAST_DUE with a grace period", func(t *testing.T) {
		updated, err := svc.MarkRenewalPaymentFailed(ctx, sub.ID)
		if err != nil {
			t.Fatalf("MarkRenewalPaymentFailed() failed: %v", err)
		}
		if updated.Status != domain.SubscriptionStatusPastDue || updated.GracePeriodEndsAt == nil {
			t.Fatalf("expected PAST_DUE with a grace period set, got status=%s grace=%v", updated.Status, updated.GracePeriodEndsAt)
		}
	})

	t.Run("happy - ProcessDunning does not suspend before the grace period elapses", func(t *testing.T) {
		result, err := svc.ProcessDunning(ctx)
		if err != nil {
			t.Fatalf("ProcessDunning() failed: %v", err)
		}
		if result.Suspended != 0 {
			t.Errorf("expected 0 suspensions before the grace period elapses, got %d", result.Suspended)
		}
	})

	t.Run("happy - ProcessDunning suspends the subscription and tenant once the grace period lapses", func(t *testing.T) {
		forceGracePeriodElapsed(t, repo, sub.ID)

		result, err := svc.ProcessDunning(ctx)
		if err != nil {
			t.Fatalf("ProcessDunning() failed: %v", err)
		}
		if result.Suspended != 1 {
			t.Fatalf("expected 1 suspension, got %d", result.Suspended)
		}
		reloaded, err := repo.GetSubscription(ctx, sub.ID)
		if err != nil || reloaded.Status != domain.SubscriptionStatusSuspended {
			t.Errorf("expected subscription SUSPENDED, got %v (err: %v)", reloaded, err)
		}
	})
}

func TestSubscriptionService_GetUsageSnapshot(t *testing.T) {
	repo := newMockBillingRepository()
	svc := newTestSubscriptionService(t, repo, 42)

	snapshot, err := svc.GetUsageSnapshot(context.Background(), testTenantID)
	if err != nil {
		t.Fatalf("GetUsageSnapshot() failed: %v", err)
	}
	if snapshot.ActiveStudentCount != 42 {
		t.Errorf("expected active student count of 42, got %d", snapshot.ActiveStudentCount)
	}
}

// -------------------------------------------------------------
// Test helpers
// -------------------------------------------------------------

func forceSubscriptionPeriodInPast(t *testing.T, repo *mockBillingRepository, subscriptionID string) time.Time {
	t.Helper()
	repo.mu.Lock()
	defer repo.mu.Unlock()
	sub, ok := repo.subscriptions[subscriptionID]
	if !ok {
		t.Fatalf("subscription %s not found in mock repo", subscriptionID)
	}
	sub.CurrentPeriodEnd = time.Now().Add(-time.Hour)
	return sub.CurrentPeriodEnd
}

func forceGracePeriodElapsed(t *testing.T, repo *mockBillingRepository, subscriptionID string) {
	t.Helper()
	repo.mu.Lock()
	defer repo.mu.Unlock()
	sub, ok := repo.subscriptions[subscriptionID]
	if !ok {
		t.Fatalf("subscription %s not found in mock repo", subscriptionID)
	}
	past := time.Now().Add(-time.Hour)
	sub.GracePeriodEndsAt = &past
}

// In billing-service no school status sync runs in process (nil SchoolStatusSync): starting,
// suspending and reactivating a subscription still succeed, and each publishes the subscription
// event tenant-service sets the school's status from (ADR-007).
func TestSubscriptionService_WithoutSchoolStatusSyncTheEventsCarryTheStatus(t *testing.T) {
	repo := newMockBillingRepository()
	plan := seedPlan(t, repo, &domain.SubscriptionPlan{Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 100})
	outbox := &mockOutboxAppender{}
	memberClient := memberclienttest.NewClient(newFakeMemberService(t, 10).URL)
	svc := billingService.NewSubscriptionService(repo, nil, memberClient, &mockBillingTxRunner{repo: repo}, outbox)
	ctx := context.Background()

	sub, err := svc.CreateSubscription(ctx, billingService.CreateSubscriptionDTO{TenantID: "school-not-in-this-service", PlanID: plan.ID})
	if err != nil {
		t.Fatalf("CreateSubscription() failed: %v", err)
	}
	if _, err := svc.MarkRenewalPaymentFailed(ctx, sub.ID); err != nil {
		t.Fatalf("MarkRenewalPaymentFailed() failed: %v", err)
	}
	forceGracePeriodElapsed(t, repo, sub.ID)
	if result, err := svc.ProcessDunning(ctx); err != nil || result.Suspended != 1 {
		t.Fatalf("ProcessDunning() = %+v, %v; want one suspension", result, err)
	}
	if err := svc.ReactivateAfterPayment(ctx, sub.ID); err != nil {
		t.Fatalf("ReactivateAfterPayment() failed: %v", err)
	}

	types := outbox.eventTypes()
	for _, want := range []string{domain.EventSubscriptionCreated, domain.EventSubscriptionSuspended, domain.EventSubscriptionReactivated} {
		if !slices.Contains(types, want) {
			t.Errorf("events %v lack %s", types, want)
		}
	}
	reloaded, err := repo.GetSubscription(ctx, sub.ID)
	if err != nil || reloaded.Status != domain.SubscriptionStatusActive {
		t.Errorf("subscription = %v (%v), want ACTIVE again", reloaded, err)
	}
}
