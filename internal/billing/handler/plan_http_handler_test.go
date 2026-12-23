package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/billing/domain"
	"github.com/ratanachh/skool-management/internal/billing/handler"
	billingService "github.com/ratanachh/skool-management/internal/billing/service"
	tenantDomain "github.com/ratanachh/skool-management/internal/tenant/domain"
	tenantService "github.com/ratanachh/skool-management/internal/tenant/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

func setupTestBillingApp(t *testing.T, repo *mockBillingRepository) *fiber.App {
	t.Helper()
	return setupBillingAppWith(t, repo, newTestSubscriptionService(t, repo, 10))
}

// setupBillingServiceApp wires the public routes as cmd/billing-service does: no school status
// sync in process (the subscription events carry it to tenant-service).
func setupBillingServiceApp(t *testing.T, repo *mockBillingRepository) *fiber.App {
	t.Helper()
	memberClient := memberclienttest.NewClient(newFakeMemberService(t, 10).URL)
	subscriptionSvc := billingService.NewSubscriptionService(repo, nil, memberClient, &mockBillingTxRunner{repo: repo}, &mockOutboxAppender{})
	return setupBillingAppWith(t, repo, subscriptionSvc)
}

func setupBillingAppWith(t *testing.T, repo *mockBillingRepository, subscriptionSvc *billingService.SubscriptionService) *fiber.App {
	t.Helper()
	// Immutable as in pkg/serviceapp.NewServer: services keep request strings (ids) past the request.
	app := fiber.New(fiber.Config{Immutable: true})

	app.Use(func(c *fiber.Ctx) error {
		c.Locals("user_id", c.Get("X-User-ID"))
		c.Locals("user_role", c.Get("X-User-Role"))
		return c.Next()
	})

	txs := &mockBillingTxRunner{repo: repo}
	outboxStore := &mockOutboxAppender{}
	planSvc := billingService.NewPlanService(repo, txs, outboxStore)
	invoiceSvc := billingService.NewInvoiceService(repo, txs, outboxStore)
	paymentSvc := billingService.NewPaymentService(repo, subscriptionSvc, txs, outboxStore)

	api := app.Group("/api/v1")
	handler.NewPlanHTTPHandler(planSvc).RegisterRoutes(api)
	handler.NewSubscriptionHTTPHandler(subscriptionSvc).RegisterRoutes(api)
	handler.NewInvoiceHTTPHandler(invoiceSvc, paymentSvc).RegisterRoutes(api)
	return app
}

const (
	roleSuperAdmin  = "SUPER_ADMIN"
	roleSchoolAdmin = "SCHOOL_ADMIN"
	testTenantID    = "tenant-greenwood-uuid-001"
	otherTenantID   = "tenant-riverside-uuid-002"
)

// apiResult is the decoded response envelope of one request.
type apiResult struct {
	Status  int
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
	Error   string          `json:"error"`
}

// doRequest sends method path with an optional JSON body as a user of role (no identity when
// role is empty) and decodes the response envelope.
func doRequest(t *testing.T, app *fiber.App, method string, path string, role string, body any) apiResult {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, ok := body.(string)
		if !ok {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			raw = string(b)
		}
		reader = strings.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	if role != "" {
		req.Header.Set("X-User-ID", "kc-user-"+strings.ToLower(role))
		req.Header.Set("X-User-Role", role)
	}
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	res := apiResult{Status: resp.StatusCode}
	raw, _ := io.ReadAll(resp.Body)
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &res); err != nil {
			t.Fatalf("%s %s: decode %q: %v", method, path, raw, err)
		}
	}
	return res
}

// decodeData unmarshals the response data into v.
func decodeData(t *testing.T, res apiResult, v any) {
	t.Helper()
	if err := json.Unmarshal(res.Data, v); err != nil {
		t.Fatalf("decode data %s: %v", res.Data, err)
	}
}

// seedHandlerPlan stores an active flat-fee plan priced at price.
func seedHandlerPlan(t *testing.T, repo *mockBillingRepository, name string, price float64) *domain.SubscriptionPlan {
	t.Helper()
	now := time.Now()
	plan := &domain.SubscriptionPlan{ID: uuid.New().String(), Name: name, PricingModel: domain.PricingModelFlatFee, FlatPrice: price, IsActive: true, CreatedAt: now, UpdatedAt: now}
	if err := plan.Validate(); err != nil {
		t.Fatalf("invalid seeded plan: %v", err)
	}
	if err := repo.CreatePlan(context.Background(), plan); err != nil {
		t.Fatalf("seed plan: %v", err)
	}
	return plan
}

// seedHandlerInvoice stores a one-line invoice for tenantID of total, due dueIn from now.
func seedHandlerInvoice(t *testing.T, repo *mockBillingRepository, tenantID string, subscriptionID string, total float64, dueIn time.Duration) *domain.PlatformInvoice {
	t.Helper()
	now := time.Now()
	inv := &domain.PlatformInvoice{
		ID: uuid.New().String(), TenantID: tenantID, SubscriptionID: subscriptionID, PeriodLabel: "September 2026",
		IssueDate: now.Add(dueIn).AddDate(0, 0, -14), DueDate: now.Add(dueIn),
		LineItems: []domain.PlatformInvoiceLineItem{{Description: "Monthly subscription", Amount: total}},
		CreatedAt: now, UpdatedAt: now,
	}
	inv.RecalculateTotals()
	if err := repo.CreateInvoice(context.Background(), inv); err != nil {
		t.Fatalf("seed invoice: %v", err)
	}
	return inv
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

func TestPlanHTTPHandler_EveryRouteIsSuperAdminOnly(t *testing.T) {
	t.Parallel()
	app := setupTestBillingApp(t, newMockBillingRepository())

	routes := []struct{ method, path string }{
		{http.MethodPost, "/api/v1/plans"},
		{http.MethodGet, "/api/v1/plans"},
		{http.MethodGet, "/api/v1/plans/p1"},
		{http.MethodPut, "/api/v1/plans/p1"},
		{http.MethodDelete, "/api/v1/plans/p1"},
		{http.MethodPost, "/api/v1/coupons"},
		{http.MethodGet, "/api/v1/coupons"},
		{http.MethodGet, "/api/v1/coupons/CODE"},
		{http.MethodPut, "/api/v1/coupons/c1"},
		{http.MethodDelete, "/api/v1/coupons/c1"},
	}
	for _, rt := range routes {
		t.Run(rt.method+" "+rt.path, func(t *testing.T) {
			if res := doRequest(t, app, rt.method, rt.path, roleSchoolAdmin, "{}"); res.Status != fiber.StatusForbidden {
				t.Errorf("school admin got %d, want 403", res.Status)
			}
			if res := doRequest(t, app, rt.method, rt.path, "", "{}"); res.Status != fiber.StatusUnauthorized {
				t.Errorf("anonymous got %d, want 401", res.Status)
			}
		})
	}
}

func TestPlanHTTPHandler_Plans(t *testing.T) {
	t.Parallel()

	createTests := []struct {
		name       string
		body       any
		wantStatus int
		wantError  string
	}{
		{name: "a valid plan is created", body: billingService.CreatePlanDTO{Name: "Starter", FlatPrice: 49.99}, wantStatus: fiber.StatusCreated},
		{name: "malformed JSON is a bad request", body: "{not json", wantStatus: fiber.StatusBadRequest, wantError: "Invalid request payload"},
		{name: "a per-student plan without a price is a bad request", body: billingService.CreatePlanDTO{Name: "X", PricingModel: domain.PricingModelPerStudent}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrInvalidPlanPrice.Error()},
		{name: "a negative price is a bad request", body: billingService.CreatePlanDTO{Name: "X", FlatPrice: -5}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrInvalidPlanPrice.Error()},
	}
	for _, tt := range createTests {
		t.Run("create: "+tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockBillingRepository()
			app := setupTestBillingApp(t, repo)
			res := doRequest(t, app, http.MethodPost, "/api/v1/plans", roleSuperAdmin, tt.body)
			if res.Status != tt.wantStatus || res.Error != tt.wantError {
				t.Fatalf("got %d %q, want %d %q", res.Status, res.Error, tt.wantStatus, tt.wantError)
			}
			stored, _ := repo.ListPlans(context.Background(), false)
			if wantStored := tt.wantStatus == fiber.StatusCreated; (len(stored) == 1) != wantStored {
				t.Errorf("stored plans = %d, want stored=%v", len(stored), wantStored)
			}
			if tt.wantStatus == fiber.StatusCreated {
				var plan domain.SubscriptionPlan
				decodeData(t, res, &plan)
				if plan.FlatPrice != 49.99 || !plan.IsActive {
					t.Errorf("plan = %+v, want active at 49.99", plan)
				}
			}
		})
	}

	t.Run("read, list, update and delete", func(t *testing.T) {
		t.Parallel()
		repo := newMockBillingRepository()
		app := setupTestBillingApp(t, repo)
		plan := seedHandlerPlan(t, repo, "Starter", 100)
		retired := seedHandlerPlan(t, repo, "Retired", 10)
		retired.IsActive = false
		if err := repo.UpdatePlan(context.Background(), retired); err != nil {
			t.Fatal(err)
		}

		if res := doRequest(t, app, http.MethodGet, "/api/v1/plans/"+plan.ID, roleSuperAdmin, nil); res.Status != fiber.StatusOK {
			t.Errorf("GET plan = %d, want 200", res.Status)
		}
		if res := doRequest(t, app, http.MethodGet, "/api/v1/plans/missing", roleSuperAdmin, nil); res.Status != fiber.StatusNotFound || res.Error != domain.ErrPlanNotFound.Error() {
			t.Errorf("GET missing plan = %d %q, want 404", res.Status, res.Error)
		}

		var all, active []domain.SubscriptionPlan
		decodeData(t, doRequest(t, app, http.MethodGet, "/api/v1/plans", roleSuperAdmin, nil), &all)
		decodeData(t, doRequest(t, app, http.MethodGet, "/api/v1/plans?active_only=true", roleSuperAdmin, nil), &active)
		if len(all) != 2 || len(active) != 1 || active[0].ID != plan.ID {
			t.Errorf("list all = %d, active only = %+v; want 2 and just %s", len(all), active, plan.ID)
		}

		res := doRequest(t, app, http.MethodPut, "/api/v1/plans/"+plan.ID, roleSuperAdmin, billingService.UpdatePlanDTO{Name: "Starter", FlatPrice: 120})
		if res.Status != fiber.StatusOK {
			t.Fatalf("PUT plan = %d %q", res.Status, res.Error)
		}
		if stored, _ := repo.GetPlan(context.Background(), plan.ID); stored.FlatPrice != 120 {
			t.Errorf("stored price = %v, want 120", stored.FlatPrice)
		}
		if res := doRequest(t, app, http.MethodPut, "/api/v1/plans/"+plan.ID, roleSuperAdmin, billingService.UpdatePlanDTO{Name: "Starter", FlatPrice: -1}); res.Status != fiber.StatusBadRequest {
			t.Errorf("PUT negative price = %d, want 400", res.Status)
		}
		if res := doRequest(t, app, http.MethodPut, "/api/v1/plans/"+plan.ID, roleSuperAdmin, "{bad"); res.Status != fiber.StatusBadRequest {
			t.Errorf("PUT malformed = %d, want 400", res.Status)
		}
		if res := doRequest(t, app, http.MethodPut, "/api/v1/plans/missing", roleSuperAdmin, billingService.UpdatePlanDTO{Name: "X", FlatPrice: 1}); res.Error != domain.ErrPlanNotFound.Error() {
			t.Errorf("PUT missing plan = %d %q, want plan not found", res.Status, res.Error)
		}

		if res := doRequest(t, app, http.MethodDelete, "/api/v1/plans/"+plan.ID, roleSuperAdmin, nil); res.Status != fiber.StatusOK {
			t.Errorf("DELETE plan = %d, want 200", res.Status)
		}
		if res := doRequest(t, app, http.MethodDelete, "/api/v1/plans/"+plan.ID, roleSuperAdmin, nil); res.Status != fiber.StatusNotFound {
			t.Errorf("DELETE deleted plan = %d, want 404", res.Status)
		}
	})
}

func TestPlanHTTPHandler_Coupons(t *testing.T) {
	t.Parallel()
	repo := newMockBillingRepository()
	app := setupTestBillingApp(t, repo)

	if res := doRequest(t, app, http.MethodPost, "/api/v1/coupons", roleSuperAdmin, billingService.CreateCouponDTO{Code: "BAD", Type: domain.CouponTypePercentage, Value: 101}); res.Status != fiber.StatusBadRequest || res.Error != domain.ErrInvalidCouponValue.Error() {
		t.Errorf("create 101%% coupon = %d %q, want 400", res.Status, res.Error)
	}
	if res := doRequest(t, app, http.MethodPost, "/api/v1/coupons", roleSuperAdmin, "{bad"); res.Status != fiber.StatusBadRequest {
		t.Errorf("create malformed = %d, want 400", res.Status)
	}
	res := doRequest(t, app, http.MethodPost, "/api/v1/coupons", roleSuperAdmin, billingService.CreateCouponDTO{Code: "save10", Type: domain.CouponTypeFixed, Value: 10.5})
	if res.Status != fiber.StatusCreated {
		t.Fatalf("create coupon = %d %q", res.Status, res.Error)
	}
	var coupon domain.Coupon
	decodeData(t, res, &coupon)

	if res := doRequest(t, app, http.MethodGet, "/api/v1/coupons/SAVE10", roleSuperAdmin, nil); res.Status != fiber.StatusOK {
		t.Errorf("GET by code = %d, want 200", res.Status)
	}
	if res := doRequest(t, app, http.MethodGet, "/api/v1/coupons/NOPE", roleSuperAdmin, nil); res.Status != fiber.StatusNotFound {
		t.Errorf("GET unknown code = %d, want 404", res.Status)
	}

	inactive := false
	if res := doRequest(t, app, http.MethodPut, "/api/v1/coupons/"+coupon.ID, roleSuperAdmin, billingService.UpdateCouponDTO{Value: 0}); res.Status != fiber.StatusBadRequest {
		t.Errorf("update to zero value = %d, want 400", res.Status)
	}
	if res := doRequest(t, app, http.MethodPut, "/api/v1/coupons/"+coupon.ID, roleSuperAdmin, "{bad"); res.Status != fiber.StatusBadRequest {
		t.Errorf("update malformed = %d, want 400", res.Status)
	}
	if res := doRequest(t, app, http.MethodPut, "/api/v1/coupons/"+coupon.ID, roleSuperAdmin, billingService.UpdateCouponDTO{Value: 12, IsActive: &inactive}); res.Status != fiber.StatusOK {
		t.Errorf("deactivate = %d %q, want 200", res.Status, res.Error)
	}
	var all, active []domain.Coupon
	decodeData(t, doRequest(t, app, http.MethodGet, "/api/v1/coupons", roleSuperAdmin, nil), &all)
	decodeData(t, doRequest(t, app, http.MethodGet, "/api/v1/coupons?active_only=true", roleSuperAdmin, nil), &active)
	if len(all) != 1 || len(active) != 0 || all[0].Value != 12 {
		t.Errorf("all = %+v, active = %d; want one coupon worth 12 and none active", all, len(active))
	}

	if res := doRequest(t, app, http.MethodDelete, "/api/v1/coupons/"+coupon.ID, roleSuperAdmin, nil); res.Status != fiber.StatusOK {
		t.Errorf("delete = %d, want 200", res.Status)
	}
	if res := doRequest(t, app, http.MethodDelete, "/api/v1/coupons/"+coupon.ID, roleSuperAdmin, nil); res.Status != fiber.StatusNotFound {
		t.Errorf("delete again = %d, want 404", res.Status)
	}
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
	// getPlanErr, when set, is what every GetPlan call answers (a database failure).
	getPlanErr error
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
	if m.getPlanErr != nil {
		return nil, m.getPlanErr
	}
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
	sortByCreation(list, func(p *domain.SubscriptionPlan) time.Time { return p.CreatedAt })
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
	sortByCreation(list, func(c *domain.Coupon) time.Time { return c.CreatedAt })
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
	sortByCreation(list, func(s *domain.TenantSubscription) time.Time { return s.CreatedAt })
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
	sortByCreation(list, func(inv *domain.PlatformInvoice) time.Time { return inv.CreatedAt })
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
	sortByCreation(list, func(p *domain.Payment) time.Time { return p.CreatedAt })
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

// mockTenantTxRunner, mockTenantRepository and newFakeMemberService are copies of the ones in
// service/subscription_service_test.go, wiring a real SubscriptionService behind the handlers.
type mockTenantTxRunner struct {
	repo tenantDomain.TenantRepository
}

func (r *mockTenantTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo tenantDomain.TenantRepository, tx pgx.Tx) error) error {
	return fn(ctx, r.repo, nil)
}

type mockTenantRepository struct {
	mu      sync.RWMutex
	tenants map[string]*tenantDomain.SchoolTenant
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

// newTestSubscriptionService wires a SubscriptionService over repo with two seeded tenants
// (testTenantID and otherTenantID) and a fake member-service reporting studentCount students.
func newTestSubscriptionService(t *testing.T, repo *mockBillingRepository, studentCount int) *billingService.SubscriptionService {
	t.Helper()
	tenantRepo := &mockTenantRepository{tenants: make(map[string]*tenantDomain.SchoolTenant)}
	tenantSvc := tenantService.NewTenantService(tenantRepo, &mockTenantTxRunner{repo: tenantRepo}, &mockOutboxAppender{})
	for _, tn := range []struct{ id, sub string }{{testTenantID, "greenwood"}, {otherTenantID, "riverside"}} {
		if err := tenantRepo.Save(context.Background(), &tenantDomain.SchoolTenant{
			ID: tn.id, Name: tn.sub, Subdomain: tn.sub, Email: "admin@" + tn.sub + ".edu",
			Status: tenantDomain.StatusTrial, TrialEndsAt: time.Now().AddDate(0, 1, 0),
		}); err != nil {
			t.Fatalf("seed tenant: %v", err)
		}
	}
	memberClient := memberclienttest.NewClient(newFakeMemberService(t, studentCount).URL)
	return billingService.NewSubscriptionService(repo, tenantSvc, memberClient, &mockBillingTxRunner{repo: repo}, &mockOutboxAppender{})
}

var errSimulatedInvoiceFailure = &simulatedError{"simulated invoice creation failure"}

type simulatedError struct{ msg string }

func (e *simulatedError) Error() string { return e.msg }

// updatePublicRoutesGolden rewrites testdata/public_routes.golden from the current code
// (go test ./internal/billing/handler -run TestPublicRoutes_AnswerAsBeforeTheMove -update-golden).
var updatePublicRoutesGolden = flag.Bool("update-golden", false, "rewrite testdata/public_routes.golden")

// publicRouteStep is one request of the golden walk over every public billing route. Path and body
// may name values saved by an earlier step as {name}; save keeps a value of the answer's data.
type publicRouteStep struct {
	method string
	path   string
	role   string
	body   string
	save   map[string]func(data json.RawMessage) string
}

// savedID reads data.id; savedFirstID reads data[0].id.
func savedID(data json.RawMessage) string {
	var v struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(data, &v)
	return v.ID
}

func savedFirstID(data json.RawMessage) string {
	var v []struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(data, &v)
	if len(v) == 0 {
		return ""
	}
	return v[0].ID
}

var (
	goldenUUID      = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	goldenTimestamp = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})`)
	goldenDate      = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)
	goldenMonth     = regexp.MustCompile(`(January|February|March|April|May|June|July|August|September|October|November|December) \d{4}`)
)

// normalizeGolden replaces what differs between runs (generated IDs, clock times, dates and the
// month of a billing period) with stable placeholders; IDs are numbered by first appearance, so
// a response naming the wrong record still differs.
func normalizeGolden(body string, ids map[string]string) string {
	body = goldenUUID.ReplaceAllStringFunc(body, func(id string) string {
		if _, ok := ids[id]; !ok {
			ids[id] = fmt.Sprintf("<id%d>", len(ids)+1)
		}
		return ids[id]
	})
	body = goldenTimestamp.ReplaceAllString(body, "<time>")
	body = goldenDate.ReplaceAllString(body, "<date>")
	return goldenMonth.ReplaceAllString(body, "<month>")
}

// Every public billing route, walked in one session from an empty billing database, answers with
// the status and body recorded in testdata/public_routes.golden. The golden was recorded on
// develop while tenant-service served these routes in process; billing-service must answer the
// same, byte for byte apart from generated IDs and clock times.
func TestPublicRoutes_AnswerAsBeforeTheMove(t *testing.T) {
	repo := newMockBillingRepository()
	app := setupBillingServiceApp(t, repo)

	steps := []publicRouteStep{
		{method: "GET", path: "/api/v1/plans", role: roleSuperAdmin},
		{method: "GET", path: "/api/v1/plans"},
		{method: "GET", path: "/api/v1/plans", role: roleSchoolAdmin},
		{method: "POST", path: "/api/v1/plans", role: roleSuperAdmin, body: `{"name":"Golden Plan","tier":"GROWTH","description":"Golden","pricing_model":"FLAT_FEE","flat_price":100,"billing_cycle":"MONTHLY","features":["A","B"],"max_students":200,"max_teachers":20,"max_storage_mb":1024}`, save: map[string]func(json.RawMessage) string{"plan": savedID}},
		{method: "POST", path: "/api/v1/plans", role: roleSuperAdmin, body: `{"name":"Upgrade Plan","pricing_model":"PER_STUDENT","price_per_student":2.5,"billing_cycle":"MONTHLY"}`, save: map[string]func(json.RawMessage) string{"plan2": savedID}},
		{method: "POST", path: "/api/v1/plans", role: roleSuperAdmin, body: `{"name":""}`},
		{method: "POST", path: "/api/v1/plans", role: roleSuperAdmin, body: `{not json`},
		{method: "GET", path: "/api/v1/plans/{plan}", role: roleSuperAdmin},
		{method: "GET", path: "/api/v1/plans/missing-plan", role: roleSuperAdmin},
		{method: "PUT", path: "/api/v1/plans/{plan}", role: roleSuperAdmin, body: `{"name":"Golden Plan 2","pricing_model":"FLAT_FEE","flat_price":120,"billing_cycle":"MONTHLY","max_students":250}`},
		{method: "GET", path: "/api/v1/plans", role: roleSuperAdmin},
		{method: "POST", path: "/api/v1/coupons", role: roleSuperAdmin, body: `{"code":"GOLD10","description":"Ten off","type":"PERCENTAGE","value":10,"max_redemptions":5}`, save: map[string]func(json.RawMessage) string{"coupon": savedID}},
		{method: "GET", path: "/api/v1/coupons", role: roleSuperAdmin},
		{method: "GET", path: "/api/v1/coupons/GOLD10", role: roleSuperAdmin},
		{method: "GET", path: "/api/v1/coupons/NOPE", role: roleSuperAdmin},
		{method: "PUT", path: "/api/v1/coupons/{coupon}", role: roleSuperAdmin, body: `{"description":"Ten off, again","value":10,"max_redemptions":6}`},
		{method: "POST", path: "/api/v1/subscriptions", role: roleSuperAdmin, body: `{"tenant_id":"` + testTenantID + `","plan_id":"{plan}","coupon_code":"GOLD10"}`, save: map[string]func(json.RawMessage) string{"sub": savedID}},
		{method: "POST", path: "/api/v1/subscriptions", role: roleSuperAdmin, body: `{"tenant_id":"` + testTenantID + `","plan_id":"{plan}"}`},
		{method: "POST", path: "/api/v1/subscriptions", role: roleSuperAdmin, body: `{"tenant_id":"` + otherTenantID + `","plan_id":"{plan2}","trial_days":14}`, save: map[string]func(json.RawMessage) string{"trial": savedID}},
		{method: "GET", path: "/api/v1/subscriptions", role: roleSuperAdmin},
		{method: "GET", path: "/api/v1/subscriptions/{sub}", role: roleSuperAdmin},
		{method: "GET", path: "/api/v1/subscriptions/missing-sub", role: roleSuperAdmin},
		{method: "GET", path: "/api/v1/subscriptions", role: roleSchoolAdmin},
		{method: "GET", path: "/api/v1/billing/invoices", role: roleSuperAdmin, save: map[string]func(json.RawMessage) string{"inv": savedFirstID}},
		{method: "GET", path: "/api/v1/billing/invoices/{inv}", role: roleSuperAdmin},
		{method: "GET", path: "/api/v1/billing/invoices/missing-inv", role: roleSuperAdmin},
		{method: "POST", path: "/api/v1/billing/invoices/{inv}/payments/offline", role: roleSuperAdmin, body: `{"amount":10,"mode":"BANK_TRANSFER","transaction_ref":"TX-1","notes":"part"}`, save: map[string]func(json.RawMessage) string{"pay": savedID}},
		{method: "POST", path: "/api/v1/billing/invoices/{inv}/payments/offline", role: roleSuperAdmin, body: `{"amount":-1,"mode":"BANK_TRANSFER"}`},
		{method: "POST", path: "/api/v1/billing/invoices/{inv}/payments/online", role: roleSuperAdmin, body: `{"amount":5,"mode":"ABA_PAYWAY","gateway_reference":"ABA-1"}`, save: map[string]func(json.RawMessage) string{"online": savedID}},
		{method: "PATCH", path: "/api/v1/billing/payments/{online}/confirm", role: roleSuperAdmin, body: `{"status":"CONFIRMED","gateway_reference":"ABA-1"}`},
		{method: "GET", path: "/api/v1/billing/invoices/{inv}/payments", role: roleSuperAdmin},
		{method: "GET", path: "/api/v1/billing/payments/{pay}", role: roleSuperAdmin},
		{method: "GET", path: "/api/v1/billing/payments/missing-pay", role: roleSuperAdmin},
		{method: "POST", path: "/api/v1/billing/invoices/refresh-overdue", role: roleSuperAdmin},
		{method: "GET", path: "/api/v1/billing/tenants/" + testTenantID + "/usage", role: roleSuperAdmin},
		{method: "POST", path: "/api/v1/billing/process-renewals", role: roleSuperAdmin},
		{method: "POST", path: "/api/v1/billing/process-dunning", role: roleSuperAdmin},
		{method: "POST", path: "/api/v1/subscriptions/{sub}/change-plan", role: roleSuperAdmin, body: `{"new_plan_id":"{plan2}"}`},
		{method: "POST", path: "/api/v1/subscriptions/{sub}/change-plan", role: roleSuperAdmin, body: `{"new_plan_id":"missing-plan"}`},
		{method: "POST", path: "/api/v1/billing/invoices/{inv}/cancel", role: roleSuperAdmin, body: `{"reason":"golden"}`},
		{method: "POST", path: "/api/v1/subscriptions/{trial}/cancel", role: roleSuperAdmin, body: `{"at_period_end":true}`},
		{method: "POST", path: "/api/v1/subscriptions/{sub}/cancel", role: roleSuperAdmin, body: `{}`},
		{method: "DELETE", path: "/api/v1/coupons/{coupon}", role: roleSuperAdmin},
		{method: "DELETE", path: "/api/v1/plans/{plan}", role: roleSuperAdmin},
		{method: "DELETE", path: "/api/v1/plans/missing-plan", role: roleSuperAdmin},
		{method: "POST", path: "/api/v1/billing/process-renewals", role: roleSchoolAdmin},
		{method: "GET", path: "/api/v1/billing/invoices", role: "TEACHER"},
	}

	saved := map[string]string{}
	fill := func(s string) string {
		for name, value := range saved {
			s = strings.ReplaceAll(s, "{"+name+"}", value)
		}
		return s
	}
	ids := map[string]string{}
	var got strings.Builder
	for _, step := range steps {
		var body io.Reader
		if step.body != "" {
			body = strings.NewReader(fill(step.body))
		}
		req := httptest.NewRequest(step.method, fill(step.path), body)
		req.Header.Set("Content-Type", "application/json")
		if step.role != "" {
			req.Header.Set("X-User-ID", "kc-user-"+strings.ToLower(step.role))
			req.Header.Set("X-User-Role", step.role)
		}
		resp, err := app.Test(req, -1)
		if err != nil {
			t.Fatalf("%s %s: %v", step.method, step.path, err)
		}
		raw, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		for name, read := range step.save {
			var envelope struct {
				Data json.RawMessage `json:"data"`
			}
			_ = json.Unmarshal(raw, &envelope)
			if saved[name] = read(envelope.Data); saved[name] == "" {
				t.Fatalf("%s %s: nothing to save as %s in %s", step.method, step.path, name, raw)
			}
		}
		fmt.Fprintf(&got, "### %s %s as %q\n%d %s\n%s\n\n", step.method, step.path, step.role, resp.StatusCode,
			resp.Header.Get(fiber.HeaderContentType), normalizeGolden(string(raw), ids))
	}

	golden := filepath.Join("testdata", "public_routes.golden")
	if *updatePublicRoutesGolden {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, []byte(got.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read %s (run with -update-golden on develop to record it): %v", golden, err)
	}
	if got.String() != string(want) {
		t.Errorf("public billing answers changed; diff against %s:\n%s", golden, firstDifference(string(want), got.String()))
	}
}

// firstDifference shows the first golden block whose answer differs.
func firstDifference(want string, got string) string {
	wantBlocks, gotBlocks := strings.Split(want, "\n\n"), strings.Split(got, "\n\n")
	for i := range max(len(wantBlocks), len(gotBlocks)) {
		var w, g string
		if i < len(wantBlocks) {
			w = wantBlocks[i]
		}
		if i < len(gotBlocks) {
			g = gotBlocks[i]
		}
		if w != g {
			return "want:\n" + w + "\ngot:\n" + g
		}
	}
	return ""
}

// sortByCreation orders a mock list oldest first, so answers built from the mock's maps are stable
// (the real repository orders its lists too).
func sortByCreation[T any](list []T, createdAt func(T) time.Time) {
	slices.SortStableFunc(list, func(a T, b T) int { return createdAt(a).Compare(createdAt(b)) })
}

// setupBillingInternalApp wires billing-service's /internal group as cmd/billing-service does,
// with a verifier that trusts callers (servicetoken.AllowedCallers["billing-service"] in production).
func setupBillingInternalApp(t *testing.T, repo *mockBillingRepository, callers ...string) *fiber.App {
	t.Helper()
	app := fiber.New(fiber.Config{Immutable: true})
	planSvc := billingService.NewPlanService(repo, &mockBillingTxRunner{repo: repo}, &mockOutboxAppender{})
	internal := app.Group("/api/v1/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("billing-service", callers...)))
	handler.NewPlanHTTPHandler(planSvc).RegisterInternalRoutes(internal)
	return app
}

// getInternal sends GET path with a service token signed by caller for school (no token when caller
// is empty) and returns the status and raw body.
func getInternal(t *testing.T, app *fiber.App, path string, caller string, school string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if caller != "" {
		token, err := servicetokentest.ServiceSigner(caller).Sign("billing-service", school)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(servicetoken.Header, token)
	}
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

// The plan-limit route gives tenant-service a joinable plan's quotas and nothing else: the same
// answer whatever school the token names, 404 for a missing or inactive plan, a generic 500 for a
// database failure, and 401 without a token or with one from a service billing-service does not trust.
func TestPlanLimits_AnswersTenantServiceOnly(t *testing.T) {
	t.Parallel()
	repo := newMockBillingRepository()
	active := seedHandlerPlan(t, repo, "Active", 100)
	active.MaxStudents, active.MaxTeachers, active.MaxStorageMB = 300, 25, 25600
	if err := repo.UpdatePlan(context.Background(), active); err != nil {
		t.Fatal(err)
	}
	retired := seedHandlerPlan(t, repo, "Retired", 50)
	retired.IsActive = false
	if err := repo.UpdatePlan(context.Background(), retired); err != nil {
		t.Fatal(err)
	}
	app := setupBillingInternalApp(t, repo, servicetoken.AllowedCallers["billing-service"]...)
	limits := `{"success":true,"data":{"max_students":300,"max_teachers":25,"max_storage_mb":25600}}`

	tests := []struct {
		name       string
		plan       string
		caller     string
		school     string
		wantStatus int
		wantBody   string
	}{
		{name: "an active plan's limits", plan: active.ID, caller: "tenant-service", school: "school-a", wantStatus: 200, wantBody: limits},
		{name: "the same answer for another school", plan: active.ID, caller: "tenant-service", school: "school-b", wantStatus: 200, wantBody: limits},
		{name: "an inactive plan is unknown", plan: retired.ID, caller: "tenant-service", school: "school-a", wantStatus: 404, wantBody: `{"success":false,"error":"subscription plan not found"}`},
		{name: "a missing plan is unknown", plan: "plan-nope", caller: "tenant-service", school: "school-a", wantStatus: 404, wantBody: `{"success":false,"error":"subscription plan not found"}`},
		{name: "no service token", plan: active.ID, wantStatus: 401},
		{name: "a service billing-service does not trust", plan: active.ID, caller: "api-gateway", school: "school-a", wantStatus: 401},
		{name: "member-service is not trusted either", plan: active.ID, caller: "member-service", school: "school-a", wantStatus: 401},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := getInternal(t, app, "/api/v1/internal/plans/"+tt.plan+"/limits", tt.caller, tt.school)
			if status != tt.wantStatus || (tt.wantBody != "" && body != tt.wantBody) {
				t.Errorf("answer = %d %s, want %d %s", status, body, tt.wantStatus, tt.wantBody)
			}
			if strings.Contains(body, "Active") || strings.Contains(body, "flat_price") {
				t.Errorf("answer %s reveals more than the limits", body)
			}
		})
	}

	t.Run("a database failure is a generic 500", func(t *testing.T) {
		failing := newMockBillingRepository()
		failing.getPlanErr = errors.New("connection refused to 10.0.0.5")
		status, body := getInternal(t, setupBillingInternalApp(t, failing, "tenant-service"), "/api/v1/internal/plans/p1/limits", "tenant-service", "school-a")
		if status != 500 || strings.Contains(body, "10.0.0.5") {
			t.Errorf("answer = %d %s, want a generic 500", status, body)
		}
	})
}

// Every internal billing route names the services it serves. A route registered without a declared
// caller list fails here, and so does a guard that lets in (or keeps out) a service the list does
// not say, checked with every service billing-service trusts and one it might come to trust.
func TestInternalRoutes_EachRouteServesOnlyItsCallers(t *testing.T) {
	t.Parallel()
	trusted := append(slices.Clone(servicetoken.AllowedCallers["billing-service"]), "member-service", "payroll-service", "api-gateway")
	app := setupBillingInternalApp(t, newMockBillingRepository(), trusted...)
	routeCallers := map[string][]string{
		"GET /api/v1/internal/plans/:id/limits": {"tenant-service"},
	}

	registered := map[string]bool{}
	for _, route := range app.GetRoutes(true) {
		if route.Method == fiber.MethodHead || !strings.HasPrefix(route.Path, "/api/v1/internal/") {
			continue
		}
		key := route.Method + " " + route.Path
		registered[key] = true
		callers, declared := routeCallers[key]
		if !declared {
			t.Errorf("%s has no declared callers", key)
			continue
		}
		path := strings.ReplaceAll(route.Path, ":id", "placeholder")
		for _, caller := range trusted {
			t.Run(key+" as "+caller, func(t *testing.T) {
				status, body := getInternal(t, app, path, caller, "school-a")
				refused := status == fiber.StatusForbidden && strings.Contains(body, "This service may not use this route")
				if want := !slices.Contains(callers, caller); refused != want {
					t.Errorf("answer = %d %s, want refused = %v", status, body, want)
				}
			})
		}
	}
	for key := range routeCallers {
		if !registered[key] {
			t.Errorf("%s is declared but not registered", key)
		}
	}
	if got := servicetoken.AllowedCallers["billing-service"]; !slices.Equal(got, []string{"tenant-service"}) {
		t.Errorf("billing-service trusts %v, want only tenant-service", got)
	}
}
