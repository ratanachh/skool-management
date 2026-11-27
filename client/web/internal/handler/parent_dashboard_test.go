package handler_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

// TestQA_GetDashboard_RoleBehavior verifies that GET / renders the real parent overview for PARENT,
// while keeping behavior for teacher and student untouched and without invoking parent endpoints (INC1-18).
func TestQA_GetDashboard_RoleBehavior(t *testing.T) {
	gw := newFakeParentGateway()
	app := parentApp(t, gw)

	// 1. As PARENT on GET /: renders real overview with children and figures.
	status, body := getAs(t, app, "parent", "/")
	if status != http.StatusOK {
		t.Fatalf("expected 200 for parent on GET /, got %d", status)
	}
	assertContains(t, body,
		"Hello, Sophea Lim",
		"Dara Sok", "Year Six · Blue",
		"$1,270.50", "92.7%",
	)
	assertNotContains(t, body, parentMockFigures...)
	if gw.callCount("/api/v1/parent/children") == 0 {
		t.Errorf("parent on GET / must invoke /parent/children")
	}

	// Reset calls count
	gw.mu.Lock()
	gw.calls = make(map[string]int)
	gw.mu.Unlock()

	// 2. As TEACHER on GET /: renders teacher portal, never invokes parent endpoints.
	tStatus, tBody := getAs(t, app, "teacher", "/")
	if tStatus != http.StatusOK {
		t.Fatalf("expected 200 for teacher on GET /, got %d", tStatus)
	}
	assertNotContains(t, tBody, "Dara Sok", "Vanna Chan", "Your children at a glance")
	if gw.callCount("/api/v1/parent/children") != 0 {
		t.Errorf("teacher on GET / must not invoke parent endpoints")
	}

	// 3. As STUDENT on GET /: renders student portal, never invokes parent endpoints.
	sStatus, sBody := getAs(t, app, "student", "/")
	if sStatus != http.StatusOK {
		t.Fatalf("expected 200 for student on GET /, got %d", sStatus)
	}
	assertNotContains(t, sBody, "Dara Sok", "Vanna Chan", "Your children at a glance")
	if gw.callCount("/api/v1/parent/children") != 0 {
		t.Errorf("student on GET / must not invoke parent endpoints")
	}
}

// TestQA_ParentDashboard_TokenForwarding verifies that the parent's bearer token from cookies
// is strictly forwarded to all upstream portal endpoints for multi-tenancy and guardian scoping (INC1-18).
func TestQA_ParentDashboard_TokenForwarding(t *testing.T) {
	var mu sync.Mutex
	authHeaders := make(map[string]string)

	gwSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		authHeaders[r.URL.Path] = r.Header.Get("Authorization")
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/tenants/me/currency":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"currency": "USD"}})
		case r.URL.Path == "/api/v1/parent/children":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": []domain.PortalStudent{
					{ID: "stu-qa-1", FirstName: "Sreypov", LastName: "Chhea", ClassName: "Year 10"},
				},
			})
		case strings.HasSuffix(r.URL.Path, "/attendance"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": &domain.PortalAttendanceView{
					Stats: &domain.PortalAttendanceStats{
						StudentID:            "stu-qa-1",
						TotalDaysRecorded:    10,
						PresentDays:          10,
						AttendancePercentage: 100.0,
					},
				},
			})
		case strings.HasSuffix(r.URL.Path, "/invoices"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": []domain.PortalInvoice{
					{ID: "inv-qa-1", Status: "ISSUED", TotalAmount: 500, AmountDue: 500},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gwSrv.Close()

	cfg := newTestConfig(gwSrv.URL)
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, gwSrv.Client())).SetupRoutes(app)

	expectedToken := makeHandlerTestJWT("parent", "parent.qa", "QA Parent", "Test School")
	req := httptest.NewRequest(http.MethodGet, "/parent/", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: expectedToken})

	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	mu.Lock()
	defer mu.Unlock()

	expectedAuth := "Bearer " + expectedToken
	expectedPaths := []string{
		"/api/v1/tenants/me/currency",
		"/api/v1/parent/children",
		"/api/v1/parent/children/stu-qa-1/attendance",
		"/api/v1/parent/children/stu-qa-1/invoices",
	}

	for _, path := range expectedPaths {
		gotAuth := authHeaders[path]
		if gotAuth != expectedAuth {
			t.Errorf("path %s: expected Authorization %q, got %q", path, expectedAuth, gotAuth)
		}
	}
}

// TestQA_ParentDashboard_CancelledInvoiceVariations tests that any whitespace or case variation
// of CANCELLED is excluded from outstanding fee balances (INC1-18).
func TestQA_ParentDashboard_CancelledInvoiceVariations(t *testing.T) {
	gw := newFakeParentGateway()
	gw.children = []domain.PortalStudent{
		{ID: "stu-1", FirstName: "Sok", LastName: "San", ClassName: "Year 3"},
	}
	gw.invoices["stu-1"] = []domain.PortalInvoice{
		{ID: "inv-1", Status: "CANCELLED", AmountDue: 1000},
		{ID: "inv-2", Status: "cancelled", AmountDue: 2000},
		{ID: "inv-3", Status: " Cancelled ", AmountDue: 3000},
		{ID: "inv-4", Status: "Cancelled\t", AmountDue: 4000},
		{ID: "inv-5", Status: "ISSUED", AmountDue: 150.25},
		{ID: "inv-6", Status: "PAID", AmountDue: 0},
	}
	app := parentApp(t, gw)

	status, body := getAs(t, app, "parent", "/parent/")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}

	// Only inv-5 (150.25) should count towards outstanding balance.
	assertContains(t, body, "$150.25")
	assertNotContains(t, body, "1,000", "2,000", "3,000", "4,000", "10,150")
}
