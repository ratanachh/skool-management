package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/handler"
	"github.com/ratanachh/skool-management/internal/tenant/service"
)

const (
	currencySchoolA = "school-a"
	currencySchoolB = "school-b"
	currencyPath    = "/api/v1/tenants/me/currency"
)

// fakeCurrencyRepo serves FindByID only; any other repository call panics through the nil
// embedded interface. Like the Postgres repository it returns each tenant as read back from its
// stored fields, so an empty regional value is one the school never saved.
type fakeCurrencyRepo struct {
	domain.TenantRepository
	tenants map[string]*domain.SchoolTenant
	err     error
}

func (r *fakeCurrencyRepo) FindByID(_ context.Context, id string) (*domain.SchoolTenant, error) {
	if r.err != nil {
		return nil, r.err
	}
	tenant, ok := r.tenants[id]
	if !ok {
		return nil, domain.ErrTenantNotFound
	}
	fields, err := tenant.ConfigFields()
	if err != nil {
		return nil, err
	}
	stored := *tenant
	if err := stored.ApplyConfigFields(fields); err != nil {
		return nil, err
	}
	return &stored, nil
}

func newCurrencyApp(repo domain.TenantRepository) *fiber.App {
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		if tenantID := c.Get("X-Test-Tenant"); tenantID != "" {
			c.Locals("tenant_id", tenantID)
		}
		if role := c.Get("X-Test-Role"); role != "" {
			c.Locals("user_id", "usr-1")
			c.Locals("user_role", role)
		}
		return c.Next()
	})
	handler.NewTenantHandler(service.NewTenantService(repo, nil, nil)).RegisterRoutes(app.Group("/api/v1"))
	return app
}

func TestGetMyCurrency(t *testing.T) {
	t.Parallel()
	seeded := func() *fakeCurrencyRepo {
		return &fakeCurrencyRepo{tenants: map[string]*domain.SchoolTenant{
			currencySchoolA:   {ID: currencySchoolA, Phone: "+855 12 345 678", Regional: domain.TenantRegional{Country: "KH", Currency: "KHR", Timezone: "Asia/Phnom_Penh", DefaultLanguage: "km"}},
			currencySchoolB:   {ID: currencySchoolB, Regional: domain.TenantRegional{Country: "KH", Timezone: "Asia/Bangkok", DefaultLanguage: "en"}},
			"school-bad-zone": {ID: "school-bad-zone", Regional: domain.TenantRegional{Currency: "USD", Timezone: "Mars/Olympus"}},
			"school-local":    {ID: "school-local", Regional: domain.TenantRegional{Currency: "USD", Timezone: "Local"}},
			"school-no-zone":  {ID: "school-no-zone", Regional: domain.TenantRegional{Currency: "KHR"}},
			"school-utc":      {ID: "school-utc", Regional: domain.TenantRegional{Currency: "KHR", Timezone: "UTC"}},
		}}
	}
	tests := []struct {
		name         string
		role         string
		tenant       string
		repoErr      error
		wantStatus   int
		wantCurrency string
		wantTimezone string
		wantError    string
	}{
		{name: "parent reads own school", role: "PARENT", tenant: currencySchoolA, wantStatus: 200, wantCurrency: "KHR", wantTimezone: "Asia/Phnom_Penh"},
		{name: "student reads own school", role: "STUDENT", tenant: currencySchoolA, wantStatus: 200, wantCurrency: "KHR", wantTimezone: "Asia/Phnom_Penh"},
		{name: "teacher reads own school", role: "TEACHER", tenant: currencySchoolA, wantStatus: 200, wantCurrency: "KHR", wantTimezone: "Asia/Phnom_Penh"},
		{name: "school admin reads own school", role: "SCHOOL_ADMIN", tenant: currencySchoolA, wantStatus: 200, wantCurrency: "KHR", wantTimezone: "Asia/Phnom_Penh"},
		{name: "school B caller gets B's value, never A's", role: "PARENT", tenant: currencySchoolB, wantStatus: 200, wantCurrency: "USD", wantTimezone: "Asia/Bangkok"},
		{name: "unset currency defaults to USD", role: "STUDENT", tenant: currencySchoolB, wantStatus: 200, wantCurrency: "USD", wantTimezone: "Asia/Bangkok"},
		{name: "invalid stored zone is returned empty", role: "PARENT", tenant: "school-bad-zone", wantStatus: 200, wantCurrency: "USD", wantTimezone: ""},
		{name: "server-local zone is returned empty", role: "TEACHER", tenant: "school-local", wantStatus: 200, wantCurrency: "USD", wantTimezone: ""},
		{name: "school that never saved a zone gets empty, not the UTC default", role: "PARENT", tenant: "school-no-zone", wantStatus: 200, wantCurrency: "KHR", wantTimezone: ""},
		{name: "school that saved UTC gets UTC", role: "PARENT", tenant: "school-utc", wantStatus: 200, wantCurrency: "KHR", wantTimezone: "UTC"},
		{name: "super admin is forbidden", role: "SUPER_ADMIN", tenant: currencySchoolA, wantStatus: 403},
		{name: "super admin without tenant is forbidden", role: "SUPER_ADMIN", wantStatus: 403},
		{name: "unknown role is forbidden", role: "JANITOR", tenant: currencySchoolA, wantStatus: 403},
		{name: "anonymous caller is unauthorized", tenant: currencySchoolA, wantStatus: 401},
		{name: "no tenant in token is a bad request", role: "PARENT", wantStatus: 400, wantError: "Tenant context is required"},
		{name: "unknown school is not found", role: "PARENT", tenant: "school-gone", wantStatus: 404, wantError: "Tenant not found"},
		{name: "repository failure is a generic 500", role: "PARENT", tenant: currencySchoolA, repoErr: errors.New("pq: password=hunter2 connection refused"), wantStatus: 500},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := seeded()
			repo.err = tt.repoErr
			req := httptest.NewRequest("GET", currencyPath, nil)
			if tt.role != "" {
				req.Header.Set("X-Test-Role", tt.role)
			}
			if tt.tenant != "" {
				req.Header.Set("X-Test-Tenant", tt.tenant)
			}
			resp, err := newCurrencyApp(repo).Test(req)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", resp.StatusCode, tt.wantStatus, raw)
			}
			if strings.Contains(string(raw), "hunter2") || strings.Contains(string(raw), "connection refused") {
				t.Errorf("internal error text leaked to the client: %s", raw)
			}

			var body struct {
				Success bool                       `json:"success"`
				Data    map[string]json.RawMessage `json:"data"`
				Error   string                     `json:"error"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Fatalf("body isn't the JSON envelope: %v (%s)", err, raw)
			}
			if tt.wantStatus != 200 {
				if body.Success || body.Data != nil {
					t.Errorf("failure carried data: %s", raw)
				}
				if tt.wantError != "" && body.Error != tt.wantError {
					t.Errorf("error = %q, want %q", body.Error, tt.wantError)
				}
				return
			}
			// The response is an allow-list: currency, time zone and nothing else from the school's settings.
			if len(body.Data) != 2 {
				t.Fatalf("data keys = %v, want exactly [currency timezone]", keys(body.Data))
			}
			var currency string
			if err := json.Unmarshal(body.Data["currency"], &currency); err != nil {
				t.Fatalf("currency missing or not a string: %s", raw)
			}
			if currency != tt.wantCurrency {
				t.Errorf("currency = %q, want %q", currency, tt.wantCurrency)
			}
			var timezone string
			if err := json.Unmarshal(body.Data["timezone"], &timezone); err != nil {
				t.Fatalf("timezone missing or not a string: %s", raw)
			}
			if timezone != tt.wantTimezone {
				t.Errorf("timezone = %q, want %q", timezone, tt.wantTimezone)
			}
		})
	}
}

func keys(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestGetMyCurrency_StrictAllowList confirms that even when all tenant regional,
// branding, and policy fields are populated, only "currency" and "timezone" are exposed in the data
// payload.
func TestGetMyCurrency_StrictAllowList(t *testing.T) {
	t.Parallel()
	repo := &fakeCurrencyRepo{
		tenants: map[string]*domain.SchoolTenant{
			currencySchoolA: {
				ID:             currencySchoolA,
				Name:           "Greenwood High",
				Email:          "admin@greenwood.edu",
				Phone:          "+855 12 345 678",
				Address:        "Phnom Penh, Cambodia",
				RegistrationNo: "REG-2026-001",
				Branding: domain.TenantBranding{
					LogoURL:      "https://assets.example.com/logo.png",
					PrimaryColor: "#1E40AF",
					AccentColor:  "#3B82F6",
					SchoolMotto:  "Excellence in Education",
				},
				Regional: domain.TenantRegional{
					Country:         "KH",
					Currency:        "KHR",
					Timezone:        "Asia/Phnom_Penh",
					DefaultLanguage: "km",
				},
				Policies: domain.TenantPolicies{
					RequireStaff2FA:        true,
					ParentSelfRegistration: false,
				},
			},
		},
	}

	app := newCurrencyApp(repo)
	req := httptest.NewRequest("GET", currencyPath, nil)
	req.Header.Set("X-Test-Role", "PARENT")
	req.Header.Set("X-Test-Tenant", currencySchoolA)

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	raw, _ := io.ReadAll(resp.Body)
	var body struct {
		Success bool                       `json:"success"`
		Data    map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("failed to decode response envelope: %v (%s)", err, raw)
	}
	if !body.Success {
		t.Errorf("expected success: true, got false")
	}

	// Exact key check: only "currency" and "timezone" may exist in Data.
	if len(body.Data) != 2 {
		t.Fatalf("expected data to contain exactly 2 keys, got %d: %v", len(body.Data), keys(body.Data))
	}
	for _, key := range []string{"currency", "timezone"} {
		if _, ok := body.Data[key]; !ok {
			t.Fatalf("expected %q key in data map, got: %v", key, keys(body.Data))
		}
	}

	// Double check that none of the sensitive or extra settings were leaked in the JSON payload
	leakedStrings := []string{
		"Greenwood High", "admin@greenwood.edu", "+855 12 345 678",
		"REG-2026-001", "https://assets.example.com/logo.png",
		"#1E40AF", "#3B82F6", "Excellence in Education",
		"require_staff_2fa", "parent_self_registration",
	}
	for _, leaked := range leakedStrings {
		if string(raw) != "" && containsSubstring(string(raw), leaked) {
			t.Errorf("found leaked tenant setting %q in response: %s", leaked, raw)
		}
	}
}

// TestGetMyCurrency_ParameterTampering ensures query parameters cannot spoof tenant context.
func TestGetMyCurrency_ParameterTampering(t *testing.T) {
	t.Parallel()
	repo := &fakeCurrencyRepo{
		tenants: map[string]*domain.SchoolTenant{
			currencySchoolA: {ID: currencySchoolA, Regional: domain.TenantRegional{Currency: "KHR"}},
			currencySchoolB: {ID: currencySchoolB, Regional: domain.TenantRegional{Currency: "USD"}},
		},
	}

	app := newCurrencyApp(repo)
	// Caller claims School A in token, but attempts to request School B in query parameters
	req := httptest.NewRequest("GET", currencyPath+"?tenant_id="+currencySchoolB+"&school_id="+currencySchoolB, nil)
	req.Header.Set("X-Test-Role", "STUDENT")
	req.Header.Set("X-Test-Tenant", currencySchoolA)

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	raw, _ := io.ReadAll(resp.Body)
	var body struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode: %v (%s)", err, raw)
	}
	if got := body.Data["currency"]; got != "KHR" {
		t.Errorf("spoofed query param altered currency: got %q, want KHR (School A)", got)
	}
}

// TestGetMyCurrency_NonGetMethodsRejected asserts that mutations to /tenants/me/currency are refused.
func TestGetMyCurrency_NonGetMethodsRejected(t *testing.T) {
	t.Parallel()
	repo := &fakeCurrencyRepo{
		tenants: map[string]*domain.SchoolTenant{
			currencySchoolA: {ID: currencySchoolA, Regional: domain.TenantRegional{Currency: "KHR"}},
		},
	}
	app := newCurrencyApp(repo)

	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		req := httptest.NewRequest(method, currencyPath, nil)
		req.Header.Set("X-Test-Role", "SCHOOL_ADMIN")
		req.Header.Set("X-Test-Tenant", currencySchoolA)

		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("%s request failed: %v", method, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Errorf("%s %s succeeded with 200, want 405 or 404", method, currencyPath)
		}
	}
}

// TestGetMyCurrency_ConcurrentReads checks concurrency safety under data race detector.
func TestGetMyCurrency_ConcurrentReads(t *testing.T) {
	t.Parallel()
	repo := &fakeCurrencyRepo{
		tenants: map[string]*domain.SchoolTenant{
			currencySchoolA: {ID: currencySchoolA, Regional: domain.TenantRegional{Currency: "KHR"}},
			currencySchoolB: {ID: currencySchoolB, Regional: domain.TenantRegional{Currency: "USD"}},
		},
	}
	app := newCurrencyApp(repo)

	var wg sync.WaitGroup
	roles := []string{"PARENT", "STUDENT", "TEACHER", "SCHOOL_ADMIN"}

	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			role := roles[idx%len(roles)]
			tenantID := currencySchoolA
			wantCurrency := "KHR"
			if idx%2 == 1 {
				tenantID = currencySchoolB
				wantCurrency = "USD"
			}

			req := httptest.NewRequest("GET", currencyPath, nil)
			req.Header.Set("X-Test-Role", role)
			req.Header.Set("X-Test-Tenant", tenantID)

			resp, err := app.Test(req)
			if err != nil {
				t.Errorf("concurrent request failed: %v", err)
				return
			}
			defer resp.Body.Close()

			if resp.StatusCode != 200 {
				t.Errorf("concurrent request status = %d, want 200", resp.StatusCode)
				return
			}
			raw, _ := io.ReadAll(resp.Body)
			var body struct {
				Data map[string]string `json:"data"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Errorf("decode error: %v", err)
				return
			}
			if body.Data["currency"] != wantCurrency {
				t.Errorf("got %q, want %q", body.Data["currency"], wantCurrency)
			}
		}(i)
	}
	wg.Wait()
}

func containsSubstring(s, substr string) bool {
	for i := 0; i+len(substr) <= len(s); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
