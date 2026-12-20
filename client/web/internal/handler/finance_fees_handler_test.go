package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

type fakeFinanceGateway struct {
	mu            sync.Mutex
	calls         []string
	bodies        map[string]string
	overrides     map[string]http.HandlerFunc
	structures    []domain.FeeStructure
	discounts     []domain.StudentDiscount
	academicYears []domain.AcademicYear
	classes       []domain.GradeClass
	students      []domain.Student
}

func newFakeFinanceGateway() *fakeFinanceGateway {
	return &fakeFinanceGateway{
		bodies:    make(map[string]string),
		overrides: make(map[string]http.HandlerFunc),
		structures: []domain.FeeStructure{
			{
				ID:             "fs-1",
				Name:           "Tuition Fee Term 1",
				AcademicYearID: "ay-1",
				ClassID:        "c1",
				FeeHeadType:    domain.FeeHeadTuition,
				Amount:         150.0,
				Cycle:          domain.FeeCycleTermly,
				DueDayOffset:   14,
				IsActive:       true,
			},
		},
		discounts: []domain.StudentDiscount{
			{
				ID:          "disc-1",
				StudentID:   "st1",
				StudentName: "Dara Chan",
				Name:        "Merit Scholarship",
				Type:        domain.DiscountTypePercentage,
				Value:       20.0,
				Reason:      domain.DiscountReasonMerit,
				IsActive:    true,
			},
		},
		academicYears: []domain.AcademicYear{
			{ID: "ay-1", Name: "2026-2027", IsCurrent: true},
		},
		classes: []domain.GradeClass{
			{ID: "c1", Name: "Grade 9", Code: "G9"},
		},
		students: []domain.Student{
			{ID: "st1", FirstName: "Dara", LastName: "Chan", AdmissionNumber: "ADM-001"},
		},
	}
}

func (g *fakeFinanceGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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

	data := func(value any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data":    value,
		})
	}

	switch key {
	case "GET /api/v1/tenants/me":
		data(map[string]any{
			"id":        "t-1",
			"name":      "Riverside Academy",
			"subdomain": "riverside",
			"branding":  map[string]any{"primary_color": "#112233"},
			"regional":  map[string]any{"currency": "USD", "default_language": "en"},
		})
	case "GET /api/v1/tenants/me/currency":
		data(map[string]string{"currency": "USD"})
	case "GET /api/v1/fee-structures":
		g.mu.Lock()
		defer g.mu.Unlock()
		data(g.structures)
	case "POST /api/v1/fee-structures":
		var req domain.CreateFeeStructureRequest
		_ = json.Unmarshal(body, &req)
		created := domain.FeeStructure{
			ID:             "fs-new",
			Name:           req.Name,
			AcademicYearID: req.AcademicYearID,
			ClassID:        req.ClassID,
			FeeHeadType:    req.FeeHeadType,
			Amount:         req.Amount,
			Cycle:          req.Cycle,
			DueDayOffset:   req.DueDayOffset,
			IsActive:       true,
		}
		w.WriteHeader(http.StatusCreated)
		data(created)
	case "PUT /api/v1/fee-structures/fs-1":
		var req domain.UpdateFeeStructureRequest
		_ = json.Unmarshal(body, &req)
		updated := domain.FeeStructure{
			ID:           "fs-1",
			Name:         req.Name,
			FeeHeadType:  req.FeeHeadType,
			Amount:       req.Amount,
			Cycle:        req.Cycle,
			DueDayOffset: req.DueDayOffset,
			IsActive:     true,
		}
		data(updated)
	case "DELETE /api/v1/fee-structures/fs-1":
		data(map[string]bool{"deleted": true})
	case "GET /api/v1/discounts":
		g.mu.Lock()
		defer g.mu.Unlock()
		data(g.discounts)
	case "POST /api/v1/discounts":
		var req domain.CreateDiscountRequest
		_ = json.Unmarshal(body, &req)
		created := domain.StudentDiscount{
			ID:        "disc-new",
			StudentID: req.StudentID,
			Name:      req.Name,
			Type:      req.Type,
			Value:     req.Value,
			Reason:    req.Reason,
			IsActive:  true,
		}
		w.WriteHeader(http.StatusCreated)
		data(created)
	case "PUT /api/v1/discounts/disc-1":
		var req domain.UpdateDiscountRequest
		_ = json.Unmarshal(body, &req)
		updated := domain.StudentDiscount{
			ID:       "disc-1",
			Name:     req.Name,
			Type:     req.Type,
			Value:    req.Value,
			Reason:   req.Reason,
			IsActive: true,
		}
		data(updated)
	case "DELETE /api/v1/discounts/disc-1":
		data(map[string]bool{"deleted": true})
	case "GET /api/v1/academic/years":
		g.mu.Lock()
		defer g.mu.Unlock()
		data(g.academicYears)
	case "GET /api/v1/academic/classes":
		g.mu.Lock()
		defer g.mu.Unlock()
		data(g.classes)
	case "GET /api/v1/students":
		g.mu.Lock()
		defer g.mu.Unlock()
		data(g.students)
	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "not found"})
	}
}

func (g *fakeFinanceGateway) countCalls(prefix string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	count := 0
	for _, call := range g.calls {
		if strings.HasPrefix(call, prefix) {
			count++
		}
	}
	return count
}

func (g *fakeFinanceGateway) hasCall(call string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range g.calls {
		if c == call {
			return true
		}
	}
	return false
}

func testFinanceApp(t *testing.T, gw http.Handler) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(acceptsSessions(gw))
	t.Cleanup(srv.Close)

	cfg := newTestConfig(srv.URL)
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, srv.Client())).SetupRoutes(app)
	return app
}

func requestWithRole(t *testing.T, app *fiber.App, role string, method string, path string, form url.Values) (*http.Response, string) {
	t.Helper()
	var reader io.Reader
	if form != nil {
		reader = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, path, reader)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
	}
	req.AddCookie(&http.Cookie{
		Name:  "access_token",
		Value: makeHandlerTestJWT(role, "user."+role, "Test "+role, "Riverside Academy"),
	})

	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

// -------------------------------------------------------------
// Tests for the fee structure and discount pages
// -------------------------------------------------------------

func TestFinanceFeesHandler_View(t *testing.T) {
	t.Run("Fee structures tab list rendered", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		app := testFinanceApp(t, gw)

		resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/fees", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("got status %d, want 200", resp.StatusCode)
		}
		if !strings.Contains(body, "Tuition Fee Term 1") {
			t.Errorf("body missing fee structure name: %s", body)
		}
		if !strings.Contains(body, "Grade 9") {
			t.Errorf("body missing class name: %s", body)
		}
	})

	t.Run("Discounts tab list rendered", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		app := testFinanceApp(t, gw)

		resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/fees?tab=discounts", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("got status %d, want 200", resp.StatusCode)
		}
		if !strings.Contains(body, "Merit Scholarship") {
			t.Errorf("body missing discount name: %s", body)
		}
		if !strings.Contains(body, "Dara Chan") {
			t.Errorf("body missing student name: %s", body)
		}
	})

	t.Run("Empty fee structures state", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		gw.structures = nil
		app := testFinanceApp(t, gw)

		resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/fees", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("got status %d, want 200", resp.StatusCode)
		}
		if !strings.Contains(body, "No fee structures yet") {
			t.Errorf("expected empty state message, got: %s", body)
		}
	})

	t.Run("Empty discounts state", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		gw.discounts = nil
		app := testFinanceApp(t, gw)

		resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/fees?tab=discounts", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("got status %d, want 200", resp.StatusCode)
		}
		if !strings.Contains(body, "No discounts yet") {
			t.Errorf("expected empty state message, got: %s", body)
		}
	})

	t.Run("Fee structures backend 500 error shows error state and no Go error", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		gw.overrides["GET /api/v1/fee-structures"] = func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "sql: connection failed internal stack trace"})
		}
		app := testFinanceApp(t, gw)

		resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/fees", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("got status %d, want 200", resp.StatusCode)
		}
		// Must not contain raw Go error text
		if strings.Contains(body, "sql: connection failed") {
			t.Errorf("Go error leaked into response body: %s", body)
		}
		// Must show generic error state
		if !strings.Contains(body, "list-error") && !strings.Contains(body, "Something went wrong") {
			t.Errorf("expected error state in body: %s", body)
		}
	})

	t.Run("Fee structures backend 502 error shows error state and no Go error", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		gw.overrides["GET /api/v1/fee-structures"] = func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "bad gateway upstream error"})
		}
		app := testFinanceApp(t, gw)

		resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/fees", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("got status %d, want 200", resp.StatusCode)
		}
		if strings.Contains(body, "bad gateway upstream error") {
			t.Errorf("Go error leaked into response body: %s", body)
		}
		if !strings.Contains(body, "list-error") && !strings.Contains(body, "Something went wrong") {
			t.Errorf("expected error state in body: %s", body)
		}
	})

	t.Run("Fee structures backend 503 error shows error state and no Go error", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		gw.overrides["GET /api/v1/fee-structures"] = func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "service unavailable timeout"})
		}
		app := testFinanceApp(t, gw)

		resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/fees", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("got status %d, want 200", resp.StatusCode)
		}
		if strings.Contains(body, "service unavailable timeout") {
			t.Errorf("Go error leaked into response body: %s", body)
		}
		if !strings.Contains(body, "list-error") && !strings.Contains(body, "Something went wrong") {
			t.Errorf("expected error state in body: %s", body)
		}
	})

	t.Run("Discounts backend 500 error shows error state and no Go error", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		gw.overrides["GET /api/v1/discounts"] = func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "internal discount database error"})
		}
		app := testFinanceApp(t, gw)

		resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/fees?tab=discounts", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("got status %d, want 200", resp.StatusCode)
		}
		if strings.Contains(body, "internal discount database error") {
			t.Errorf("Go error leaked into response body: %s", body)
		}
		if !strings.Contains(body, "list-error") && !strings.Contains(body, "Something went wrong") {
			t.Errorf("expected error state in body: %s", body)
		}
	})

	t.Run("Discounts backend 502 error shows error state and no Go error", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		gw.overrides["GET /api/v1/discounts"] = func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "bad gateway upstream discount error"})
		}
		app := testFinanceApp(t, gw)

		resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/fees?tab=discounts", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("got status %d, want 200", resp.StatusCode)
		}
		if strings.Contains(body, "bad gateway upstream discount error") {
			t.Errorf("Go error leaked into response body: %s", body)
		}
		if !strings.Contains(body, "list-error") && !strings.Contains(body, "Something went wrong") {
			t.Errorf("expected error state in body: %s", body)
		}
	})

	t.Run("Discounts backend 503 error shows error state and no Go error", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		gw.overrides["GET /api/v1/discounts"] = func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "service unavailable timeout"})
		}
		app := testFinanceApp(t, gw)

		resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/fees?tab=discounts", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("got status %d, want 200", resp.StatusCode)
		}
		if strings.Contains(body, "service unavailable timeout") {
			t.Errorf("Go error leaked into response body: %s", body)
		}
		if !strings.Contains(body, "list-error") && !strings.Contains(body, "Something went wrong") {
			t.Errorf("expected error state in body: %s", body)
		}
	})
}

func TestFinanceFeesHandler_RoleForbidden(t *testing.T) {
	nonAdminRoles := []string{"teacher", "parent", "student"}
	for _, role := range nonAdminRoles {
		t.Run(role+" forbidden from /admin/fees", func(t *testing.T) {
			gw := newFakeFinanceGateway()
			app := testFinanceApp(t, gw)

			resp, _ := requestWithRole(t, app, role, http.MethodGet, "/admin/fees", nil)
			if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusForbidden {
				t.Errorf("role %s got status %d, want 404/403", role, resp.StatusCode)
			}
		})
	}
}

const testAdminUserID = "usr-user.school_admin"

func TestFinanceFeesHandler_Actions(t *testing.T) {
	t.Run("Create fee structure success", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		app := testFinanceApp(t, gw)

		token := formtoken.Issue(testAdminUserID, "fees", "admin")
		form := url.Values{
			"form_token":       {token},
			"name":             {"Lab Fee"},
			"academic_year_id": {"ay-1"},
			"class_id":         {"c1"},
			"fee_head_type":    {"LAB"},
			"amount":           {"60.00"},
			"cycle":            {"TERMLY"},
			"due_day_offset":   {"10"},
		}

		resp, _ := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/fees/structures", form)
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("got status %d", resp.StatusCode)
		}
		if !gw.hasCall("POST /api/v1/fee-structures") {
			t.Error("expected POST /api/v1/fee-structures call to gateway")
		}
	})

	t.Run("Create fee structure apperr shown next to form", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		gw.overrides["POST /api/v1/fee-structures"] = func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "fee structure name, amount, and academic_year_id are required"})
		}
		app := testFinanceApp(t, gw)

		token := formtoken.Issue(testAdminUserID, "fees", "admin")
		form := url.Values{
			"form_token": {token},
			"name":       {"Bad Fee"},
			"amount":     {"10.00"},
		}

		resp, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/fees/structures", form)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("got status %d", resp.StatusCode)
		}
		if !strings.Contains(body, "fee structure name, amount, and academic_year_id are required") {
			t.Errorf("expected validation message in error slot: %s", body)
		}
	})

	t.Run("Create fee structure double submit produces one backend call", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		app := testFinanceApp(t, gw)

		token := formtoken.Issue(testAdminUserID, "fees", "admin")
		form := url.Values{
			"form_token": {token},
			"name":       {"Library Fee"},
			"amount":     {"25.00"},
		}

		// First post
		requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/fees/structures", form)
		// Second post with same token
		requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/fees/structures", form)

		if count := gw.countCalls("POST /api/v1/fee-structures"); count != 1 {
			t.Errorf("expected exactly 1 gateway call on double post, got %d", count)
		}
	})

	t.Run("Update fee structure success", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		app := testFinanceApp(t, gw)

		token := formtoken.Issue(testAdminUserID, "fees", "admin")
		form := url.Values{
			"form_token":     {token},
			"name":           {"Tuition Updated"},
			"amount":         {"175.00"},
			"cycle":          {"TERMLY"},
			"due_day_offset": {"15"},
		}

		resp, _ := requestWithRole(t, app, "school_admin", http.MethodPut, "/admin/fees/structures/fs-1", form)
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("got status %d", resp.StatusCode)
		}
		if !gw.hasCall("PUT /api/v1/fee-structures/fs-1") {
			t.Error("expected PUT /api/v1/fee-structures/fs-1 call to gateway")
		}
	})

	t.Run("Delete fee structure success", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		app := testFinanceApp(t, gw)

		token := formtoken.Issue(testAdminUserID, "fees", "admin")
		form := url.Values{
			"form_token": {token},
		}

		resp, _ := requestWithRole(t, app, "school_admin", http.MethodDelete, "/admin/fees/structures/fs-1", form)
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("got status %d", resp.StatusCode)
		}
		if !gw.hasCall("DELETE /api/v1/fee-structures/fs-1") {
			t.Error("expected DELETE /api/v1/fee-structures/fs-1 call to gateway")
		}
	})

	t.Run("Create discount success", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		app := testFinanceApp(t, gw)

		token := formtoken.Issue(testAdminUserID, "fees", "admin")
		form := url.Values{
			"form_token": {token},
			"name":       {"Sibling Concession"},
			"student_id": {"st1"},
			"type":       {"PERCENTAGE"},
			"value":      {"10"},
			"reason":     {"SIBLING"},
		}

		resp, _ := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/fees/discounts", form)
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("got status %d", resp.StatusCode)
		}
		if !gw.hasCall("POST /api/v1/discounts") {
			t.Error("expected POST /api/v1/discounts call to gateway")
		}
	})

	t.Run("Create discount double submit produces one backend call", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		app := testFinanceApp(t, gw)

		token := formtoken.Issue(testAdminUserID, "fees", "admin")
		form := url.Values{
			"form_token": {token},
			"name":       {"Financial Aid"},
			"student_id": {"st1"},
			"type":       {"FLAT"},
			"value":      {"50.00"},
			"reason":     {"FINANCIAL_AID"},
		}

		requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/fees/discounts", form)
		requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/fees/discounts", form)

		if count := gw.countCalls("POST /api/v1/discounts"); count != 1 {
			t.Errorf("expected exactly 1 gateway call on double post, got %d", count)
		}
	})

	t.Run("Update discount success", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		app := testFinanceApp(t, gw)

		token := formtoken.Issue(testAdminUserID, "fees", "admin")
		form := url.Values{
			"form_token": {token},
			"name":       {"Updated Scholarship"},
			"type":       {"PERCENTAGE"},
			"value":      {"25"},
			"reason":     {"MERIT"},
		}

		resp, _ := requestWithRole(t, app, "school_admin", http.MethodPut, "/admin/fees/discounts/disc-1", form)
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("got status %d", resp.StatusCode)
		}
		if !gw.hasCall("PUT /api/v1/discounts/disc-1") {
			t.Error("expected PUT /api/v1/discounts/disc-1 call to gateway")
		}
	})

	t.Run("Delete discount success", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		app := testFinanceApp(t, gw)

		token := formtoken.Issue(testAdminUserID, "fees", "admin")
		form := url.Values{
			"form_token": {token},
		}

		resp, _ := requestWithRole(t, app, "school_admin", http.MethodDelete, "/admin/fees/discounts/disc-1", form)
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("got status %d", resp.StatusCode)
		}
		if !gw.hasCall("DELETE /api/v1/discounts/disc-1") {
			t.Error("expected DELETE /api/v1/discounts/disc-1 call to gateway")
		}
	})

	t.Run("Browser POST delete fee structure form", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		app := testFinanceApp(t, gw)

		token := formtoken.Issue(testAdminUserID, "fees", "admin")
		form := url.Values{
			"form_token": {token},
			"_method":    {"DELETE"},
		}

		resp, _ := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/fees/structures/fs-1/delete", form)
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("got status %d", resp.StatusCode)
		}
		if !gw.hasCall("DELETE /api/v1/fee-structures/fs-1") {
			t.Error("expected DELETE /api/v1/fee-structures/fs-1 call to gateway")
		}
	})

	t.Run("Browser POST delete discount form", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		app := testFinanceApp(t, gw)

		token := formtoken.Issue(testAdminUserID, "fees", "admin")
		form := url.Values{
			"form_token": {token},
			"_method":    {"DELETE"},
		}

		resp, _ := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/fees/discounts/disc-1/delete", form)
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("got status %d", resp.StatusCode)
		}
		if !gw.hasCall("DELETE /api/v1/discounts/disc-1") {
			t.Error("expected DELETE /api/v1/discounts/disc-1 call to gateway")
		}
	})

	t.Run("Create fee structure retry after validation error preserves token", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		app := testFinanceApp(t, gw)

		token := formtoken.Issue(testAdminUserID, "fees", "admin")
		invalidForm := url.Values{
			"form_token": {token},
			"name":       {""}, // empty name fails validation
			"amount":     {"50.00"},
		}

		resp, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/fees/structures", invalidForm)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 for validation error swap, got %d", resp.StatusCode)
		}
		if gw.countCalls("POST /api/v1/fee-structures") != 0 {
			t.Error("expected 0 gateway calls on validation failure")
		}
		if !strings.Contains(body, "Name is required") {
			t.Errorf("expected name required error, got %s", body)
		}

		// Retry with same token and valid name
		validForm := url.Values{
			"form_token": {token},
			"name":       {"Valid Fee"},
			"amount":     {"50.00"},
		}
		resp2, _ := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/fees/structures", validForm)
		if resp2.StatusCode != http.StatusOK && resp2.StatusCode != http.StatusSeeOther {
			t.Fatalf("expected success on retry with same token, got %d", resp2.StatusCode)
		}
		if gw.countCalls("POST /api/v1/fee-structures") != 1 {
			t.Errorf("expected 1 gateway call on successful retry, got %d", gw.countCalls("POST /api/v1/fee-structures"))
		}
	})

	t.Run("Create discount retry after validation error preserves token", func(t *testing.T) {
		gw := newFakeFinanceGateway()
		app := testFinanceApp(t, gw)

		token := formtoken.Issue(testAdminUserID, "fees", "admin")
		invalidForm := url.Values{
			"form_token": {token},
			"student_id": {""}, // empty student ID fails validation
			"name":       {"Special Discount"},
			"type":       {"PERCENTAGE"},
			"value":      {"15"},
		}

		resp, _ := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/fees/discounts", invalidForm)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 for validation error swap, got %d", resp.StatusCode)
		}
		if gw.countCalls("POST /api/v1/discounts") != 0 {
			t.Error("expected 0 gateway calls on validation failure")
		}

		// Retry with same token and valid student ID
		validForm := url.Values{
			"form_token": {token},
			"student_id": {"st1"},
			"name":       {"Special Discount"},
			"type":       {"PERCENTAGE"},
			"value":      {"15"},
		}
		resp2, _ := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/fees/discounts", validForm)
		if resp2.StatusCode != http.StatusOK && resp2.StatusCode != http.StatusSeeOther {
			t.Fatalf("expected success on retry with same token, got %d", resp2.StatusCode)
		}
		if gw.countCalls("POST /api/v1/discounts") != 1 {
			t.Errorf("expected 1 gateway call on successful retry, got %d", gw.countCalls("POST /api/v1/discounts"))
		}
	})
}

// faultyTransport sits between the web client and the fake gateway. For a request it is told to
// fail it returns that error without reaching the gateway, as a timeout or a broken connection
// does; it counts every attempt either way.
type faultyTransport struct {
	next     http.RoundTripper
	mu       sync.Mutex
	fail     map[string]error
	attempts map[string]int
}

func (f *faultyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	key := r.Method + " " + r.URL.Path
	f.mu.Lock()
	f.attempts[key]++
	err := f.fail[key]
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return f.next.RoundTrip(r)
}

func (f *faultyTransport) setFail(key string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.fail, key)
		return
	}
	f.fail[key] = err
}

func (f *faultyTransport) attemptsOf(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempts[key]
}

func testFinanceAppWithTransport(t *testing.T, gw http.Handler) (*fiber.App, *faultyTransport) {
	t.Helper()
	srv := httptest.NewServer(acceptsSessions(gw))
	t.Cleanup(srv.Close)

	transport := &faultyTransport{next: srv.Client().Transport, fail: map[string]error{}, attempts: map[string]int{}}
	cfg := newTestConfig(srv.URL)
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, &http.Client{Transport: transport})).SetupRoutes(app)
	return app, transport
}

// feesFormCases lists every form on the fees page with a valid input and the finance call it makes.
func feesFormCases() []struct {
	name    string
	method  string
	path    string
	backend string
	form    url.Values
	landing string
} {
	structure := url.Values{
		"name": {"Lab Fee"}, "academic_year_id": {"ay-1"}, "amount": {"60.00"},
		"late_fine_type": {"PERCENTAGE"}, "late_fine_value": {"5"},
	}
	discount := url.Values{"student_id": {"st1"}, "type": {"FLAT"}, "value": {"50.00"}}
	return []struct {
		name    string
		method  string
		path    string
		backend string
		form    url.Values
		landing string
	}{
		{"create fee structure", http.MethodPost, "/admin/fees/structures", "POST /api/v1/fee-structures", structure, "/admin/fees?tab=structures"},
		{"update fee structure", http.MethodPut, "/admin/fees/structures/fs-1", "PUT /api/v1/fee-structures/fs-1", structure, "/admin/fees?tab=structures"},
		{"delete fee structure", http.MethodPost, "/admin/fees/structures/fs-1/delete", "DELETE /api/v1/fee-structures/fs-1", url.Values{}, "/admin/fees?tab=structures"},
		{"create discount", http.MethodPost, "/admin/fees/discounts", "POST /api/v1/discounts", discount, "/admin/fees?tab=discounts"},
		{"update discount", http.MethodPut, "/admin/fees/discounts/disc-1", "PUT /api/v1/discounts/disc-1", discount, "/admin/fees?tab=discounts"},
		{"delete discount", http.MethodPost, "/admin/fees/discounts/disc-1/delete", "DELETE /api/v1/discounts/disc-1", url.Values{}, "/admin/fees?tab=discounts"},
	}
}

func withFeesToken(form url.Values) url.Values {
	out := url.Values{"form_token": {formtoken.Issue(testAdminUserID, "fees", "admin")}}
	for k, v := range form {
		out[k] = v
	}
	return out
}

// The token of a fees form is given back only when finance refused the input: the modal stays open
// and the same token works for the retry. After a 5xx, a timeout or a broken connection finance may
// already have saved, so the token stays spent and the retry is refused before it reaches finance;
// the same holds after a success.
func TestFinanceFeesHandler_TokenIsReleasedOnlyWhenFinanceRefusesTheInput(t *testing.T) {
	const refusal = "late fine value must be 0.01 to 9999999999.99 for FLAT, and above 0 and at most 100 for PERCENTAGE"
	const saveFailed = "be saved. Please try again shortly."
	const spent = "Something went wrong"

	outcomes := []struct {
		name        string
		status      int    // gateway reply; 0 when the transport fails instead
		transport   error  // error the transport returns instead of reaching the gateway
		emptyBody   bool   // the gateway reply has no body, so no message
		wantMessage string // message shown for the first submit
		wantRetryOK bool   // whether the same token works again
	}{
		{name: "400 refusal with a message", status: http.StatusBadRequest, wantMessage: refusal, wantRetryOK: true},
		{name: "422 refusal with a message", status: http.StatusUnprocessableEntity, wantMessage: refusal, wantRetryOK: true},
		{name: "404 refusal with a message", status: http.StatusNotFound, wantMessage: refusal, wantRetryOK: true},
		{name: "409 refusal with a message", status: http.StatusConflict, wantMessage: refusal, wantRetryOK: true},
		{name: "400 with an empty body", status: http.StatusBadRequest, emptyBody: true, wantMessage: saveFailed},
		{name: "409 with an empty body", status: http.StatusConflict, emptyBody: true, wantMessage: saveFailed},
		{name: "500 from finance with an empty body", status: http.StatusInternalServerError, emptyBody: true, wantMessage: saveFailed},
		{name: "500 from finance", status: http.StatusInternalServerError, wantMessage: saveFailed},
		{name: "503 from finance", status: http.StatusServiceUnavailable, wantMessage: saveFailed},
		{name: "timeout", transport: context.DeadlineExceeded, wantMessage: saveFailed},
		{name: "broken connection", transport: errors.New("connection reset by peer"), wantMessage: saveFailed},
	}

	for _, fc := range feesFormCases() {
		for _, oc := range outcomes {
			t.Run(fc.name+"/"+oc.name, func(t *testing.T) {
				gw := newFakeFinanceGateway()
				if oc.status != 0 {
					status, emptyBody := oc.status, oc.emptyBody
					gw.overrides[fc.backend] = func(w http.ResponseWriter, _ *http.Request) {
						if emptyBody {
							w.WriteHeader(status)
							return
						}
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(status)
						_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": refusal})
					}
				}
				app, transport := testFinanceAppWithTransport(t, gw)
				transport.setFail(fc.backend, oc.transport)
				form := withFeesToken(fc.form)

				resp, body := requestWithRole(t, app, "school_admin", fc.method, fc.path, form)
				if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Redirect") != "" {
					t.Fatalf("failed submit: status %d, HX-Redirect %q", resp.StatusCode, resp.Header.Get("HX-Redirect"))
				}
				if !strings.Contains(body, oc.wantMessage) {
					t.Errorf("failed submit: want %q, got %s", oc.wantMessage, body)
				}
				if strings.Contains(body, "<html") || strings.Contains(body, "<form") {
					t.Errorf("failed submit: want only the error fragment, got %s", body)
				}

				// Finance answers normally from now on.
				gw.mu.Lock()
				delete(gw.overrides, fc.backend)
				gw.mu.Unlock()
				transport.setFail(fc.backend, nil)

				resp, body = requestWithRole(t, app, "school_admin", fc.method, fc.path, form)
				if oc.wantRetryOK {
					if got := resp.Header.Get("HX-Redirect"); got != fc.landing {
						t.Fatalf("retry with the same token: HX-Redirect %q, want %q (body %s)", got, fc.landing, body)
					}
					if got := transport.attemptsOf(fc.backend); got != 2 {
						t.Errorf("finance calls: got %d, want 2 (refused, then the retry)", got)
					}
					// The success spends the token.
					resp, body = requestWithRole(t, app, "school_admin", fc.method, fc.path, form)
				} else if got := transport.attemptsOf(fc.backend); got != 1 {
					t.Errorf("finance calls: got %d, want 1 (the retry must not reach finance)", got)
				}
				if resp.Header.Get("HX-Redirect") != "" || !strings.Contains(body, spent) {
					t.Errorf("submit with a spent token: want it refused, got HX-Redirect %q body %s", resp.Header.Get("HX-Redirect"), body)
				}
			})
		}
	}
}

// A form the handler itself refuses, before any finance call, keeps its token for the retry.
func TestFinanceFeesHandler_LocalRefusalKeepsTheToken(t *testing.T) {
	invalid := map[string]url.Values{
		"create fee structure": {"name": {""}, "amount": {"60.00"}},
		"update fee structure": {"name": {"Lab Fee"}, "amount": {"abc"}},
		"create discount":      {"student_id": {""}, "type": {"FLAT"}, "value": {"50.00"}},
		"update discount":      {"type": {"PERCENTAGE"}, "value": {"101"}},
	}
	for _, fc := range feesFormCases() {
		bad, ok := invalid[fc.name]
		if !ok {
			continue // the delete forms have no input to check
		}
		t.Run(fc.name, func(t *testing.T) {
			gw := newFakeFinanceGateway()
			app, transport := testFinanceAppWithTransport(t, gw)
			token := formtoken.Issue(testAdminUserID, "fees", "admin")

			badForm := url.Values{"form_token": {token}}
			for k, v := range bad {
				badForm[k] = v
			}
			resp, body := requestWithRole(t, app, "school_admin", fc.method, fc.path, badForm)
			if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Redirect") != "" || transport.attemptsOf(fc.backend) != 0 {
				t.Fatalf("local refusal: status %d, HX-Redirect %q, finance calls %d, body %s",
					resp.StatusCode, resp.Header.Get("HX-Redirect"), transport.attemptsOf(fc.backend), body)
			}

			goodForm := url.Values{"form_token": {token}}
			for k, v := range fc.form {
				goodForm[k] = v
			}
			resp, body = requestWithRole(t, app, "school_admin", fc.method, fc.path, goodForm)
			if got := resp.Header.Get("HX-Redirect"); got != fc.landing {
				t.Fatalf("retry with the same token: HX-Redirect %q, want %q (body %s)", got, fc.landing, body)
			}
		})
	}
}

// Two submits of the same form at once, with one token: exactly one reaches finance.
func TestFinanceFeesHandler_ParallelSubmitsWithOneTokenCallFinanceOnce(t *testing.T) {
	gw := newFakeFinanceGateway()
	release := make(chan struct{})
	var once sync.Once
	gw.overrides["POST /api/v1/fee-structures"] = func(w http.ResponseWriter, _ *http.Request) {
		// Hold the first submit in flight while the second one arrives. Should both reach finance,
		// the wait ends after a while and the call count fails the test.
		select {
		case <-release:
		case <-time.After(2 * time.Second):
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"id": "fs-new"}})
	}
	app, transport := testFinanceAppWithTransport(t, gw)
	form := withFeesToken(url.Values{"name": {"Lab Fee"}, "academic_year_id": {"ay-1"}, "amount": {"60.00"}})

	var wg sync.WaitGroup
	redirects := make(chan string, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/admin/fees/structures", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("HX-Request", "true")
			req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("school_admin", "user.school_admin", "Test school_admin", "Riverside Academy")})
			resp, err := app.Test(req, 5000)
			if err != nil {
				t.Errorf("request failed: %v", err)
				return
			}
			_ = resp.Body.Close()
			redirects <- resp.Header.Get("HX-Redirect")
			// The refused submit answers at once; then let the held one finish.
			once.Do(func() { close(release) })
		}()
	}
	wg.Wait()
	close(redirects)

	saved := 0
	for r := range redirects {
		if r != "" {
			saved++
		}
	}
	if saved != 1 {
		t.Errorf("saved submits: got %d, want 1", saved)
	}
	if got := transport.attemptsOf("POST /api/v1/fee-structures"); got != 1 {
		t.Errorf("finance calls: got %d, want 1", got)
	}
}
