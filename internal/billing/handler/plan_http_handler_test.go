package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/billing/domain"
	"github.com/ratanachh/skool-management/internal/billing/handler"
	billingService "github.com/ratanachh/skool-management/internal/billing/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

func setupTestBillingApp(t *testing.T, repo *mockBillingRepository) *fiber.App {
	t.Helper()
	app := fiber.New()

	app.Use(func(c *fiber.Ctx) error {
		c.Locals("user_id", c.Get("X-User-ID"))
		c.Locals("user_role", c.Get("X-User-Role"))
		return c.Next()
	})

	planSvc := billingService.NewPlanService(repo, &mockBillingTxRunner{repo: repo}, &mockOutboxAppender{})

	api := app.Group("/api/v1")
	handler.NewPlanHTTPHandler(planSvc).RegisterRoutes(api)
	return app
}

func TestPlanHTTPHandler_RBACGating(t *testing.T) {
	repo := newMockBillingRepository()
	app := setupTestBillingApp(t, repo)

	payload, _ := json.Marshal(billingService.CreatePlanDTO{
		Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 99, BillingCycle: domain.BillingCycleMonthly,
	})

	t.Run("unhappy - a school admin cannot manage platform plans", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/plans", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-ID", "kc-user-school-admin")
		req.Header.Set("X-User-Role", "SCHOOL_ADMIN")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for a school admin, got %d (err: %v)", resp.StatusCode, err)
		}
	})

	t.Run("happy - the platform super admin can define a plan", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/plans", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-ID", "kc-user-superadmin")
		req.Header.Set("X-User-Role", "SUPER_ADMIN")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusCreated {
			t.Fatalf("expected 201 Created for a super admin, got %d (err: %v)", resp.StatusCode, err)
		}
	})

	t.Run("unhappy - an unauthenticated request is rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/plans", nil)
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized with no identity, got %d (err: %v)", resp.StatusCode, err)
		}
	})
}

// The mocks below are verbatim copies of the ones in service/subscription_service_test.go:
// a black-box handler_test package cannot import helpers from service_test.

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
