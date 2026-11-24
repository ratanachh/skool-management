package handler_test

import (
	"encoding/json"
	"io"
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

// rawPortalError is a backend error string that must never reach the HTML (W5).
const rawPortalError = "pq: connection refused on member-db 10.0.0.7:5432"

// fakeParentGateway serves the portal endpoints used by the parent dashboard and children pages.
type fakeParentGateway struct {
	mu         sync.Mutex
	calls      map[string]int
	children   []domain.PortalStudent
	attendance map[string]*domain.PortalAttendanceView
	invoices   map[string][]domain.PortalInvoice
	currency   string
	// status overrides keyed by URL path; a non-zero value answers with that status.
	fail map[string]int
}

func newFakeParentGateway() *fakeParentGateway {
	return &fakeParentGateway{
		calls: make(map[string]int),
		children: []domain.PortalStudent{
			{ID: "stu-1", AdmissionNumber: "ADM-7731", FirstName: "Dara", LastName: "Sok", ClassName: "Year Six", SectionName: "Blue", PhotoURL: "https://cdn.example.test/dara.png"},
			{ID: "stu-2", AdmissionNumber: "ADM-7732", FirstName: "Vanna", LastName: "Chan", ClassName: "Year Two", SectionName: "Red"},
		},
		attendance: map[string]*domain.PortalAttendanceView{
			"stu-1": {Stats: &domain.PortalAttendanceStats{StudentID: "stu-1", TotalDaysRecorded: 41, PresentDays: 37, AbsentDays: 2, LateDays: 1, ExcusedDays: 1, AttendancePercentage: 92.68}},
			"stu-2": {Stats: &domain.PortalAttendanceStats{StudentID: "stu-2", TotalDaysRecorded: 19, PresentDays: 19, AttendancePercentage: 100}},
		},
		invoices: map[string][]domain.PortalInvoice{
			"stu-1": {
				{ID: "inv-a", Status: "PARTIALLY_PAID", TotalAmount: 1500, AmountPaid: 250, AmountDue: 1250},
				{ID: "inv-b", Status: "ISSUED", TotalAmount: 20.5, AmountDue: 20.5},
				{ID: "inv-c", Status: "CANCELLED", TotalAmount: 9999, AmountDue: 9999},
			},
			"stu-2": {
				{ID: "inv-d", Status: "PAID", TotalAmount: 300, AmountPaid: 300, AmountDue: 0},
			},
		},
		currency: "USD",
		fail:     make(map[string]int),
	}
}

func (g *fakeParentGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	g.calls[r.URL.Path]++
	status := g.fail[r.URL.Path]
	g.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if status != 0 {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": rawPortalError})
		return
	}

	var data any
	path := r.URL.Path
	switch {
	case path == "/api/v1/tenants/me/currency":
		data = map[string]any{"currency": g.currency}
	case path == "/api/v1/parent/children":
		data = g.children
	case strings.HasPrefix(path, "/api/v1/parent/children/") && strings.HasSuffix(path, "/attendance"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/v1/parent/children/"), "/attendance")
		view := g.attendance[id]
		if view == nil {
			view = &domain.PortalAttendanceView{Stats: &domain.PortalAttendanceStats{StudentID: id}}
		}
		data = view
	case strings.HasPrefix(path, "/api/v1/parent/children/") && strings.HasSuffix(path, "/invoices"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/v1/parent/children/"), "/invoices")
		inv := g.invoices[id]
		if inv == nil {
			inv = []domain.PortalInvoice{}
		}
		data = inv
	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "not found"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
}

func (g *fakeParentGateway) callCount(path string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls[path]
}

func parentApp(t *testing.T, gateway http.Handler) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(gateway)
	t.Cleanup(srv.Close)
	cfg := newTestConfig(srv.URL)
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, srv.Client())).SetupRoutes(app)
	return app
}

func getAs(t *testing.T, app *fiber.App, role string, path string, lang ...string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT(role, role+".user", "Sophea Lim", "Riverside Academy")})
	if len(lang) > 0 {
		req.AddCookie(&http.Cookie{Name: "skool_lang", Value: lang[0]})
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request %s failed: %v", path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func assertNotContains(t *testing.T, body string, unwanted ...string) {
	t.Helper()
	for _, text := range unwanted {
		if strings.Contains(body, text) {
			t.Errorf("page must not contain %q", text)
		}
	}
}

// Every figure the old mock pages showed (W7).
var parentMockFigures = []string{"$3,850.00", "Alex Morgan", "Sarah Jenkins", "3.92", "99.1%", "STU-2026-0891", "INV-9021", "Midterm Exam Schedule", "Greenwood High • Grade 11", "1 Student"}

func TestParentDashboard_DataReturned(t *testing.T) {
	for _, path := range []string{"/parent/", "/"} {
		t.Run(path, func(t *testing.T) {
			gw := newFakeParentGateway()
			app := parentApp(t, gw)

			status, body := getAs(t, app, "parent", path)
			if status != http.StatusOK {
				t.Fatalf("expected 200, got %d", status)
			}
			assertContains(t, body,
				"Hello, Sophea Lim",
				"Dara Sok", "Year Six · Blue", "Vanna Chan", "Year Two · Red",
				// stu-1 attendance
				"92.7%", ">37<", ">2<",
				// stu-1 outstanding = 1250 + 20.5, cancelled invoice excluded (W9 formatter, USD)
				"$1,270.50",
				// stu-2 has invoices but nothing outstanding
				"Nothing due",
				// photo with alt = child name; initials avatar for child without photo
				`src="https://cdn.example.test/dara.png"`, `alt="Dara Sok"`, ">VC<",
				// per-child links with ?child=
				`href="/parent/attendance?child=stu-1"`, `href="/parent/progress?child=stu-2"`, `href="/parent/tuition?child=stu-1"`,
			)
			assertNotContains(t, body, parentMockFigures...)
			assertNotContains(t, body, "$11,269.50", "9,999")
			if n := strings.Count(body, `data-testid="child-card"`); n != 2 {
				t.Errorf("expected 2 child cards, got %d", n)
			}
			if gw.callCount("/api/v1/parent/children/stu-2/invoices") != 1 || gw.callCount("/api/v1/parent/children/stu-1/attendance") != 1 {
				t.Errorf("expected one attendance and one invoice call per child")
			}
		})
	}
}

func TestParentDashboard_KhmerCurrency(t *testing.T) {
	gw := newFakeParentGateway()
	gw.currency = "KHR"
	gw.children = gw.children[:1]
	gw.invoices["stu-1"] = []domain.PortalInvoice{{ID: "inv-k", Status: "ISSUED", AmountDue: 85000}}
	app := parentApp(t, gw)

	_, body := getAs(t, app, "parent", "/parent/", "km")
	assertContains(t, body, "៛85,000", "សួស្តី Sophea Lim")
	assertNotContains(t, body, "$")
}

func TestParentDashboard_NoChildren(t *testing.T) {
	gw := newFakeParentGateway()
	gw.children = []domain.PortalStudent{}
	app := parentApp(t, gw)

	status, body := getAs(t, app, "parent", "/parent/")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	assertContains(t, body, `data-testid="list-empty"`, "No children linked to your account. Contact your school.")
	assertNotContains(t, body, `data-testid="child-card"`)
	assertNotContains(t, body, parentMockFigures...)
}

func TestParentDashboard_PerChildEmptyBlocks(t *testing.T) {
	gw := newFakeParentGateway()
	gw.attendance["stu-2"] = &domain.PortalAttendanceView{Stats: &domain.PortalAttendanceStats{StudentID: "stu-2"}}
	gw.invoices["stu-2"] = []domain.PortalInvoice{}
	app := parentApp(t, gw)

	_, body := getAs(t, app, "parent", "/parent/")
	assertContains(t, body, "No attendance recorded yet", "No invoices yet", "$1,270.50", "92.7%")
	if strings.Count(body, "No attendance recorded yet") != 1 || strings.Count(body, "No invoices yet") != 1 {
		t.Errorf("empty messages must appear only on the child without data")
	}
	assertNotContains(t, body, "0.0%")
}

func TestParentDashboard_OnlyCancelledInvoicesIsNoInvoices(t *testing.T) {
	gw := newFakeParentGateway()
	gw.children = gw.children[:1]
	gw.invoices["stu-1"] = []domain.PortalInvoice{{ID: "inv-x", Status: "cancelled", AmountDue: 400}}
	app := parentApp(t, gw)

	_, body := getAs(t, app, "parent", "/parent/")
	assertContains(t, body, "No invoices yet")
	assertNotContains(t, body, "$400.00")
}

func TestParentDashboard_ChildrenCallFails(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			gw := newFakeParentGateway()
			gw.fail["/api/v1/parent/children"] = status
			app := parentApp(t, gw)

			code, body := getAs(t, app, "parent", "/parent/")
			if code != http.StatusOK {
				t.Fatalf("expected 200 error page, got %d", code)
			}
			assertContains(t, body, `data-testid="list-error"`, "Something went wrong")
			assertNotContains(t, body, rawPortalError, "pq:", `data-testid="child-card"`)
			assertNotContains(t, body, parentMockFigures...)
		})
	}
}

func TestParentDashboard_OneChildBlockFails(t *testing.T) {
	gw := newFakeParentGateway()
	gw.fail["/api/v1/parent/children/stu-2/attendance"] = http.StatusServiceUnavailable
	gw.fail["/api/v1/parent/children/stu-1/invoices"] = http.StatusInternalServerError
	app := parentApp(t, gw)

	_, body := getAs(t, app, "parent", "/parent/")
	if n := strings.Count(body, `data-testid="child-card"`); n != 2 {
		t.Fatalf("both cards must render, got %d", n)
	}
	// stu-1 attendance still renders, stu-2 fees still renders.
	assertContains(t, body, "92.7%", "Nothing due")
	if n := strings.Count(body, "Something went wrong"); n != 2 {
		t.Errorf("expected 2 inline block errors, got %d", n)
	}
	assertNotContains(t, body, rawPortalError, `data-testid="list-error"`, "$1,270.50")
}

func TestParentDashboard_CurrencyFailsShowsFeeErrorNotGuess(t *testing.T) {
	gw := newFakeParentGateway()
	gw.fail["/api/v1/tenants/me/currency"] = http.StatusServiceUnavailable
	app := parentApp(t, gw)

	_, body := getAs(t, app, "parent", "/parent/")
	assertContains(t, body, "92.7%")
	assertNotContains(t, body, "$1,270.50", "1,270.50", rawPortalError)
	if gw.callCount("/api/v1/parent/children/stu-1/invoices") != 0 {
		t.Errorf("invoices must not be fetched when currency is unknown")
	}
}

func TestParentPages_ForbiddenForOtherRoles(t *testing.T) {
	gw := newFakeParentGateway()
	app := parentApp(t, gw)
	for _, role := range []string{"school_admin", "teacher", "student"} {
		for _, path := range []string{"/parent/", "/parent/children"} {
			t.Run(role+path, func(t *testing.T) {
				status, body := getAs(t, app, role, path)
				if status != http.StatusNotFound && status != http.StatusForbidden {
					t.Errorf("expected 403/404, got %d", status)
				}
				assertNotContains(t, body, "Dara Sok")
			})
		}
	}
	if gw.callCount("/api/v1/parent/children") != 0 {
		t.Errorf("parent endpoints must not be called for other roles")
	}
}
