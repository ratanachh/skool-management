package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

type fakePayrollGateway struct {
	mu         sync.Mutex
	calls      []string
	bodies     map[string]string
	overrides  map[string]http.HandlerFunc
	structures []domain.SalaryStructure
	staff      []domain.StaffMember
}

func newFakePayrollGateway() *fakePayrollGateway {
	return &fakePayrollGateway{
		bodies:    make(map[string]string),
		overrides: make(map[string]http.HandlerFunc),
		structures: []domain.SalaryStructure{
			{
				ID:           "ss-101",
				StaffID:      "sf-1",
				StaffName:    "Amara Teacher",
				EmployeeCode: "EMP-009",
				BaseSalary:   2500.0,
				Allowances: []domain.AllowanceItem{
					{Type: domain.AllowanceHousing, Amount: 300.0},
				},
				Deductions: []domain.DeductionItem{
					{Type: domain.DeductionTax, Amount: 5.0, IsPercentage: true},
				},
				IsActive: true,
			},
		},
		staff: []domain.StaffMember{
			{
				ID:           "sf-1",
				FirstName:    "Amara",
				LastName:     "Teacher",
				EmployeeCode: "EMP-009",
				Role:         "TEACHER",
				Status:       "ACTIVE",
			},
			{
				ID:           "sf-2",
				FirstName:    "Dara",
				LastName:     "Sok",
				EmployeeCode: "EMP-010",
				Role:         "TEACHER",
				Status:       "ACTIVE",
			},
		},
	}
}

func (g *fakePayrollGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	key := r.Method + " " + r.URL.Path

	g.mu.Lock()
	g.calls = append(g.calls, key)
	g.bodies[key] = string(body)
	override := g.overrides[key]
	g.mu.Unlock()

	if override != nil {
		override(w, r)
		return
	}

	sendData := func(val any, meta ...any) {
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"success": true, "data": val}
		if len(meta) > 0 {
			resp["meta"] = meta[0]
		}
		_ = json.NewEncoder(w).Encode(resp)
	}

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tenants/me":
		sendData(domain.SchoolTenant{
			ID:   "t-1",
			Name: "Riverside Academy",
			Regional: domain.TenantRegional{
				Currency:        "USD",
				DefaultLanguage: "en",
			},
		})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/salary-structures":
		sendData(g.structures)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/staff":
		sendData(g.staff, domain.PageMeta{Total: len(g.staff), Page: 1, PageSize: 100})
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/salary-structures":
		sendData(domain.SalaryStructure{
			ID:         "ss-created",
			StaffID:    "sf-2",
			BaseSalary: 3000.0,
			IsActive:   true,
		})
	case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/v1/salary-structures/"):
		sendData(domain.SalaryStructure{
			ID:         "ss-101",
			StaffID:    "sf-1",
			BaseSalary: 2800.0,
			IsActive:   true,
		})
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/salary-structures/"):
		sendData(map[string]bool{"deleted": true})
	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "not found"})
	}
}

func (g *fakePayrollGateway) called(key string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range g.calls {
		if c == key {
			return true
		}
	}
	return false
}

func (g *fakePayrollGateway) callCount(key string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	count := 0
	for _, c := range g.calls {
		if c == key {
			count++
		}
	}
	return count
}

func payrollApp(t *testing.T, gateway http.Handler) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(acceptsSessions(gateway))
	t.Cleanup(srv.Close)
	cfg := newTestConfig(srv.URL)
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, srv.Client())).SetupRoutes(app)
	return app
}

func TestPayrollSalaryPage_DataReturned(t *testing.T) {
	gateway := newFakePayrollGateway()
	app := payrollApp(t, gateway)

	req := httptest.NewRequest(http.MethodGet, "/admin/payroll?tab=salary", nil)
	req.AddCookie(&http.Cookie{
		Name:  "access_token",
		Value: makeHandlerTestJWT("school_admin", "admin.user", "Admin User", "Riverside Academy"),
	})

	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got: %d", resp.StatusCode)
	}

	bodyBytes, _ := io.ReadAll(resp.Body)
	body := string(bodyBytes)

	assertContains(t, body,
		"Payroll",
		"Salary structures",
		"Amara Teacher",
		"EMP-009",
	)
}

func TestPayrollSalaryPage_EmptyList(t *testing.T) {
	gateway := newFakePayrollGateway()
	gateway.structures = []domain.SalaryStructure{} // empty
	app := payrollApp(t, gateway)

	req := httptest.NewRequest(http.MethodGet, "/admin/payroll?tab=salary", nil)
	req.AddCookie(&http.Cookie{
		Name:  "access_token",
		Value: makeHandlerTestJWT("school_admin", "admin.user", "Admin User", "Riverside Academy"),
	})

	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got: %d", resp.StatusCode)
	}

	bodyBytes, _ := io.ReadAll(resp.Body)
	body := string(bodyBytes)

	// Asserts empty state message from payroll.en.json
	assertContains(t, body, "No salary structures yet")
}

func TestPayrollSalaryPage_BackendError(t *testing.T) {
	for _, status := range []int{http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			gateway := newFakePayrollGateway()
			const rawErrorString = "connection reset by peer on socket 10.0.0.1:5432"
			gateway.overrides["GET /api/v1/salary-structures"] = func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": rawErrorString})
			}
			app := payrollApp(t, gateway)

			req := httptest.NewRequest(http.MethodGet, "/admin/payroll?tab=salary", nil)
			req.AddCookie(&http.Cookie{
				Name:  "access_token",
				Value: makeHandlerTestJWT("school_admin", "admin.user", "Admin User", "Riverside Academy"),
			})

			resp, err := app.Test(req, 5000)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusOK {
				t.Fatalf("expected 200 OK, got: %d", resp.StatusCode)
			}

			bodyBytes, _ := io.ReadAll(resp.Body)
			body := string(bodyBytes)

			// W5 Assertion: page shows error state, and NO internal Go error text is leaked
			if strings.Contains(body, rawErrorString) {
				t.Fatalf("raw backend error string was leaked into HTML: %s", body)
			}
			assertContains(t, body, "Something went wrong")
		})
	}
}

func TestPayrollSalaryPage_RBAC(t *testing.T) {
	gateway := newFakePayrollGateway()
	app := payrollApp(t, gateway)

	// 1. Teacher cannot access admin payroll
	t.Run("teacher forbidden", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/admin/payroll", nil)
		req.AddCookie(&http.Cookie{
			Name:  "access_token",
			Value: makeHandlerTestJWT("teacher", "teacher.user", "Teacher"),
		})
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusForbidden {
			t.Errorf("expected 404 or 403, got %d", resp.StatusCode)
		}
	})

	// 2. Parent cannot access admin payroll
	t.Run("parent forbidden", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/admin/payroll", nil)
		req.AddCookie(&http.Cookie{
			Name:  "access_token",
			Value: makeHandlerTestJWT("parent", "parent.user", "Parent"),
		})
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusForbidden {
			t.Errorf("expected 404 or 403, got %d", resp.StatusCode)
		}
	})

	// 3. Unauthenticated redirects or returns 401/302/303
	t.Run("unauthenticated redirected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/admin/payroll", nil)
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		if resp.StatusCode != http.StatusSeeOther && resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("expected 302, 303 or 401, got %d", resp.StatusCode)
		}
	})
}

func TestPayrollSalary_Create(t *testing.T) {
	t.Run("happy path creates structure and redirects", func(t *testing.T) {
		gateway := newFakePayrollGateway()
		app := payrollApp(t, gateway)

		tok := formtoken.Issue("admin.user", "payroll.salary", "")

		form := url.Values{
			"form_token":        {tok},
			"staff_id":          {"sf-2"},
			"base_salary":       {"3000.00"},
			"allowance_housing": {"250.00"},
			"deduction_tax":     {"10.00"},
			"effective_from":    {"2026-11-01"},
		}

		req := httptest.NewRequest(http.MethodPost, "/admin/payroll/salary", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(&http.Cookie{
			Name:  "access_token",
			Value: makeHandlerTestJWT("school_admin", "admin.user", "Admin User", "Riverside Academy"),
		})

		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK (with HX-Redirect), got: %d", resp.StatusCode)
		}
		if resp.Header.Get("HX-Redirect") != "/admin/payroll?tab=salary" {
			t.Fatalf("expected HX-Redirect to /admin/payroll?tab=salary, got: %s", resp.Header.Get("HX-Redirect"))
		}
		if !gateway.called("POST /api/v1/salary-structures") {
			t.Error("gateway POST /api/v1/salary-structures was not called")
		}
	})

	t.Run("validation failure returns error message", func(t *testing.T) {
		gateway := newFakePayrollGateway()
		app := payrollApp(t, gateway)

		tok := formtoken.Issue("admin.user", "payroll.salary", "")

		// Zero base salary
		form := url.Values{
			"form_token":  {tok},
			"staff_id":    {"sf-2"},
			"base_salary": {"0"},
		}

		req := httptest.NewRequest(http.MethodPost, "/admin/payroll/salary", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{
			Name:  "access_token",
			Value: makeHandlerTestJWT("school_admin", "admin.user", "Admin User", "Riverside Academy"),
		})

		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		bodyBytes, _ := io.ReadAll(resp.Body)
		body := string(bodyBytes)

		assertContains(t, body, "Base salary must be greater than zero")
		if gateway.called("POST /api/v1/salary-structures") {
			t.Error("gateway was called despite invalid input")
		}
	})

	t.Run("double submit does not call gateway twice", func(t *testing.T) {
		gateway := newFakePayrollGateway()
		app := payrollApp(t, gateway)

		tok := formtoken.Issue("admin.user", "payroll.salary", "")

		form := url.Values{
			"form_token":     {tok},
			"staff_id":       {"sf-2"},
			"base_salary":    {"3000.00"},
			"effective_from": {"2026-11-01"},
		}

		sendReq := func() *http.Response {
			req := httptest.NewRequest(http.MethodPost, "/admin/payroll/salary", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("HX-Request", "true")
			req.AddCookie(&http.Cookie{
				Name:  "access_token",
				Value: makeHandlerTestJWT("school_admin", "admin.user", "Admin User", "Riverside Academy"),
			})
			resp, _ := app.Test(req, 5000)
			return resp
		}

		resp1 := sendReq()
		resp1.Body.Close()

		// Second post with the same consumed token
		resp2 := sendReq()
		defer resp2.Body.Close()

		if count := gateway.callCount("POST /api/v1/salary-structures"); count != 1 {
			t.Fatalf("expected exactly 1 gateway call on double post, got: %d", count)
		}

		bodyBytes, _ := io.ReadAll(resp2.Body)
		body := string(bodyBytes)
		assertContains(t, body, "Form expired or already submitted", `name="form_token"`)
	})

	t.Run("rejected form token re-renders with fresh token", func(t *testing.T) {
		gateway := newFakePayrollGateway()
		app := payrollApp(t, gateway)

		form := url.Values{
			"form_token":     {"invalid-expired-token"},
			"staff_id":       {"sf-2"},
			"base_salary":    {"3000.00"},
			"effective_from": {"2026-11-01"},
		}

		req := httptest.NewRequest(http.MethodPost, "/admin/payroll/salary", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(&http.Cookie{
			Name:  "access_token",
			Value: makeHandlerTestJWT("school_admin", "admin.user", "Admin User", "Riverside Academy"),
		})

		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got: %d", resp.StatusCode)
		}

		bodyBytes, _ := io.ReadAll(resp.Body)
		body := string(bodyBytes)

		assertContains(t, body, "Form expired or already submitted", `role="alert"`, `name="form_token"`)
		if gateway.called("POST /api/v1/salary-structures") {
			t.Error("gateway was called on rejected form token")
		}
	})
}

func TestPayrollSalary_Update(t *testing.T) {
	gateway := newFakePayrollGateway()
	app := payrollApp(t, gateway)

	tok := formtoken.Issue("admin.user", "payroll.salary", "")

	form := url.Values{
		"form_token":     {tok},
		"base_salary":    {"2800.00"},
		"effective_from": {"2026-12-01"},
		"is_active":      {"true"},
	}

	req := httptest.NewRequest(http.MethodPost, "/admin/payroll/salary/ss-101", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.AddCookie(&http.Cookie{
		Name:  "access_token",
		Value: makeHandlerTestJWT("school_admin", "admin.user", "Admin User", "Riverside Academy"),
	})

	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got: %d", resp.StatusCode)
	}
	if !gateway.called("PUT /api/v1/salary-structures/ss-101") {
		t.Error("gateway PUT was not called")
	}
}

func TestPayrollSalary_Delete(t *testing.T) {
	t.Run("happy path deletes and redirects", func(t *testing.T) {
		gateway := newFakePayrollGateway()
		app := payrollApp(t, gateway)

		tok := formtoken.Issue("admin.user", "payroll.salary", "")

		form := url.Values{
			"form_token": {tok},
		}

		req := httptest.NewRequest(http.MethodPost, "/admin/payroll/salary/ss-101/delete", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(&http.Cookie{
			Name:  "access_token",
			Value: makeHandlerTestJWT("school_admin", "admin.user", "Admin User", "Riverside Academy"),
		})

		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got: %d", resp.StatusCode)
		}
		if resp.Header.Get("HX-Redirect") != "/admin/payroll?tab=salary" {
			t.Fatalf("expected HX-Redirect to /admin/payroll?tab=salary, got: %s", resp.Header.Get("HX-Redirect"))
		}
		if !gateway.called("DELETE /api/v1/salary-structures/ss-101") {
			t.Error("gateway DELETE was not called")
		}
	})

	t.Run("rejected form token renders error state with fresh token", func(t *testing.T) {
		gateway := newFakePayrollGateway()
		app := payrollApp(t, gateway)

		form := url.Values{
			"form_token": {"expired-or-invalid-token"},
		}

		req := httptest.NewRequest(http.MethodPost, "/admin/payroll/salary/ss-101/delete", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(&http.Cookie{
			Name:  "access_token",
			Value: makeHandlerTestJWT("school_admin", "admin.user", "Admin User", "Riverside Academy"),
		})

		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got: %d", resp.StatusCode)
		}

		bodyBytes, _ := io.ReadAll(resp.Body)
		body := string(bodyBytes)

		assertContains(t, body, "Form expired or already submitted", `role="alert"`, `name="form_token"`)
		if gateway.called("DELETE /api/v1/salary-structures/ss-101") {
			t.Error("gateway DELETE was called despite rejected token")
		}
	})

	t.Run("backend 404 renders apperr message and no Go error leak", func(t *testing.T) {
		gateway := newFakePayrollGateway()
		const notFoundMsg = "salary structure not found"
		gateway.overrides["DELETE /api/v1/salary-structures/ss-101"] = func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": notFoundMsg})
		}
		app := payrollApp(t, gateway)

		tok := formtoken.Issue("admin.user", "payroll.salary", "")
		form := url.Values{
			"form_token": {tok},
		}

		req := httptest.NewRequest(http.MethodPost, "/admin/payroll/salary/ss-101/delete", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(&http.Cookie{
			Name:  "access_token",
			Value: makeHandlerTestJWT("school_admin", "admin.user", "Admin User", "Riverside Academy"),
		})

		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got: %d", resp.StatusCode)
		}

		bodyBytes, _ := io.ReadAll(resp.Body)
		body := string(bodyBytes)

		// Renders apperr error message, role="alert", fresh token
		assertContains(t, body, notFoundMsg, `role="alert"`, `name="form_token"`)
		// Asserts no internal Go error leaks
		if strings.Contains(body, "status 404") || strings.Contains(body, "gateway returned") {
			t.Fatalf("internal Go error leaked into HTML: %s", body)
		}
	})

	t.Run("backend 500 renders generic error and no Go error leak", func(t *testing.T) {
		gateway := newFakePayrollGateway()
		const internalError = "pq: database disk full on node-3 (connection reset)"
		gateway.overrides["DELETE /api/v1/salary-structures/ss-101"] = func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": internalError})
		}
		app := payrollApp(t, gateway)

		tok := formtoken.Issue("admin.user", "payroll.salary", "")
		form := url.Values{
			"form_token": {tok},
		}

		req := httptest.NewRequest(http.MethodPost, "/admin/payroll/salary/ss-101/delete", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(&http.Cookie{
			Name:  "access_token",
			Value: makeHandlerTestJWT("school_admin", "admin.user", "Admin User", "Riverside Academy"),
		})

		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got: %d", resp.StatusCode)
		}

		bodyBytes, _ := io.ReadAll(resp.Body)
		body := string(bodyBytes)

		// Shows generic user-facing error message, role="alert", fresh token
		assertContains(t, body, "Your changes", "saved", `role="alert"`, `name="form_token"`)
		// Asserts internal Go error string is NOT leaked
		if strings.Contains(body, internalError) || strings.Contains(body, "pq:") || strings.Contains(body, "gateway returned status") {
			t.Fatalf("internal Go error leaked into HTML: %s", body)
		}
	})

	t.Run("backend 503 renders generic error and no Go error leak", func(t *testing.T) {
		gateway := newFakePayrollGateway()
		const serviceDown = "upstream payroll-service connection timeout"
		gateway.overrides["DELETE /api/v1/salary-structures/ss-101"] = func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": serviceDown})
		}
		app := payrollApp(t, gateway)

		tok := formtoken.Issue("admin.user", "payroll.salary", "")
		form := url.Values{
			"form_token": {tok},
		}

		req := httptest.NewRequest(http.MethodPost, "/admin/payroll/salary/ss-101/delete", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(&http.Cookie{
			Name:  "access_token",
			Value: makeHandlerTestJWT("school_admin", "admin.user", "Admin User", "Riverside Academy"),
		})

		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got: %d", resp.StatusCode)
		}

		bodyBytes, _ := io.ReadAll(resp.Body)
		body := string(bodyBytes)

		// Shows generic user-facing error message, role="alert", fresh token
		assertContains(t, body, "Your changes", "saved", `role="alert"`, `name="form_token"`)
		// Asserts internal Go error string is NOT leaked
		if strings.Contains(body, serviceDown) || strings.Contains(body, "gateway returned status") {
			t.Fatalf("internal Go error leaked into HTML: %s", body)
		}
	})
}
