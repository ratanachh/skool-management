package billing_test

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/billing/domain"
	billingService "github.com/ratanachh/skool-management/internal/billing/service"
	tenantDomain "github.com/ratanachh/skool-management/internal/tenant/domain"
	tenantService "github.com/ratanachh/skool-management/internal/tenant/service"
	"github.com/ratanachh/skool-management/pkg/config"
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

func (o *mockOutboxAppender) events() []eventbus.Event {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]eventbus.Event, len(o.appended))
	copy(out, o.appended)
	return out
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
	cfg := &config.Config{}
	tenantSvc := tenantService.NewTenantService(cfg, tenantRepo, &mockTenantTxRunner{repo: tenantRepo}, &mockOutboxAppender{})

	if err := tenantRepo.Save(context.Background(), &tenantDomain.SchoolTenant{
		ID: testTenantID, Name: "Greenwood Academy", Subdomain: "greenwood", Email: "admin@greenwood.edu",
		Status: tenantDomain.StatusTrial, TrialEndsAt: time.Now().AddDate(0, 1, 0),
	}); err != nil {
		t.Fatalf("failed to seed tenant: %v", err)
	}

	memberSrv := newFakeMemberService(t, studentCount)
	memberClient := memberclienttest.NewClient(memberSrv.URL)

	return billingService.NewSubscriptionService(cfg, billingRepo, tenantSvc, memberClient, &mockBillingTxRunner{repo: billingRepo}, &mockOutboxAppender{})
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
