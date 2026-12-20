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
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

type onboardingFakeGateway struct {
	mu              sync.Mutex
	calls           []string
	onboardingSteps []int
	schoolStep      int
	schoolStatus    string
	classes         []domain.GradeClass
	sections        []domain.Section
	terms           []domain.AcademicTerm
	failMethod      string
	failPath        string
	failStatus      int
	failMessage     string
}

func newOnboardingFakeGateway() *onboardingFakeGateway {
	return &onboardingFakeGateway{
		schoolStep:   0,
		schoolStatus: "TRIAL",
	}
}

func (g *onboardingFakeGateway) recordCall(method, path string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, method+" "+path)
}

func (g *onboardingFakeGateway) callCount(prefix string) int {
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

func (g *onboardingFakeGateway) getOnboardingSteps() []int {
	g.mu.Lock()
	defer g.mu.Unlock()
	copied := make([]int, len(g.onboardingSteps))
	copy(copied, g.onboardingSteps)
	return copied
}

func (g *onboardingFakeGateway) hasCall(callKey string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range g.calls {
		if c == callKey {
			return true
		}
	}
	return false
}

func (g *onboardingFakeGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.recordCall(r.Method, r.URL.Path)

	g.mu.Lock()
	if g.failPath != "" && (r.URL.Path == g.failPath || strings.HasPrefix(r.URL.Path, g.failPath)) {
		if g.failMethod == "" || r.Method == g.failMethod {
			status := g.failStatus
			msg := g.failMessage
			g.mu.Unlock()
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": msg})
			return
		}
	}
	step := g.schoolStep
	status := g.schoolStatus
	g.mu.Unlock()

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tenants/me":
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": domain.SchoolTenant{
				ID:             "tenant-1",
				Name:           "Riverside Academy",
				Email:          "admin@riverside.edu",
				Phone:          "+85512345678",
				Address:        "Phnom Penh",
				Status:         status,
				OnboardingStep: step,
				Regional: domain.TenantRegional{
					Country:         "KH",
					Currency:        "USD",
					Timezone:        "Asia/Phnom_Penh",
					DefaultLanguage: "en",
				},
				Branding: domain.TenantBranding{
					PrimaryColor: "#2563EB",
					AccentColor:  "#3B82F6",
				},
			},
		})

	case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/tenants/me":
		var update domain.TenantSettingsUpdate
		_ = json.NewDecoder(r.Body).Decode(&update)
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": domain.SchoolTenant{
				ID:             "tenant-1",
				Name:           "Updated School",
				Email:          "new@riverside.edu",
				Phone:          "+85512345678",
				Address:        "Phnom Penh",
				Status:         status,
				OnboardingStep: step,
				Regional: domain.TenantRegional{
					Currency:        "USD",
					Timezone:        "Asia/Phnom_Penh",
					DefaultLanguage: "en",
				},
			},
		})

	case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/onboarding"):
		var req domain.CompleteOnboardingStepRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		g.mu.Lock()
		g.onboardingSteps = append(g.onboardingSteps, req.Step)
		// Enforce the onboarding step order rule:
		// - step <= current is no-op (leaves stored step unchanged)
		// - step != current + 1 returns 400 ErrOnboardingStepOutOfOrder
		// - step == current + 1 advances step; step 5 moves status to ACTIVE
		if req.Step <= g.schoolStep {
			// no-op: re-saving at or below current step leaves stored step unchanged
		} else if req.Step != g.schoolStep+1 {
			g.mu.Unlock()
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": false,
				"error":   "complete the previous onboarding step first",
			})
			return
		} else {
			g.schoolStep = req.Step
			if req.Step == 5 {
				g.schoolStatus = "ACTIVE"
			}
		}
		curStep := g.schoolStep
		curStatus := g.schoolStatus
		g.mu.Unlock()

		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": domain.SchoolTenant{
				ID:             "tenant-1",
				Name:           "Riverside Academy",
				Status:         curStatus,
				OnboardingStep: curStep,
			},
		})

	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/academic/years/active":
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": domain.AcademicYear{
				ID:        "year-1",
				Name:      "2026-2027",
				StartDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
				EndDate:   time.Date(2027, 6, 30, 0, 0, 0, 0, time.UTC),
				IsCurrent: true,
			},
		})

	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/academic/years":
		var req domain.CreateAcademicYearRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": domain.AcademicYear{
				ID:        "year-new",
				Name:      req.Name,
				StartDate: req.StartDate,
				EndDate:   req.EndDate,
				IsCurrent: true,
			},
		})

	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/set-active"):
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true})

	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/academic/terms":
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data":    g.terms,
		})

	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/academic/terms":
		var req domain.CreateAcademicTermRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": domain.AcademicTerm{
				ID:        "term-new",
				Name:      req.Name,
				StartDate: req.StartDate,
				EndDate:   req.EndDate,
			},
		})

	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/academic/classes":
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data":    g.classes,
		})

	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/academic/sections":
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data":    g.sections,
		})

	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/academic/classes":
		var req domain.CreateClassRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		g.mu.Lock()
		g.classes = append(g.classes, domain.GradeClass{ID: "class-new", Name: req.Name, GradeLevel: req.GradeLevel})
		g.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true})

	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/academic/sections":
		var req domain.CreateSectionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		g.mu.Lock()
		g.sections = append(g.sections, domain.Section{ID: "sec-new", ClassID: req.ClassID, Name: req.Name, Capacity: req.Capacity})
		g.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true})

	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/users":
		var req domain.ProvisionUserRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": domain.ProvisionedUser{
				ID:         "usr-new-123",
				ExternalID: "ext-123",
			},
		})

	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "not found"})
	}
}

func setupOnboardingTestApp(t *testing.T, gw http.Handler) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(acceptsSessions(gw))
	t.Cleanup(srv.Close)

	cfg := newTestConfig(srv.URL)
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, srv.Client())).SetupRoutes(app)
	return app
}

func doOnboardingRequest(
	t *testing.T,
	app *fiber.App,
	method string,
	path string,
	form url.Values,
	cookie ...*http.Cookie,
) (*http.Response, string) {
	t.Helper()
	var reader io.Reader
	if form != nil {
		reader = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, path, reader)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.AddCookie(&http.Cookie{
		Name:  "access_token",
		Value: makeHandlerTestJWT("school_admin", "admin-user", "Administrator", "Riverside Academy"),
	})
	for _, c := range cookie {
		req.AddCookie(c)
	}

	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, path, err)
	}
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func TestAdminOnboarding_ResumeAtStepPlusOne(t *testing.T) {
	steps := []struct {
		schoolStep int
		wantTitle  string
	}{
		{schoolStep: 0, wantTitle: "School info"},
		{schoolStep: 1, wantTitle: "Academic calendar"},
		{schoolStep: 2, wantTitle: "Classes"},
		{schoolStep: 3, wantTitle: "Admin users"},
	}

	for _, tt := range steps {
		t.Run("resume at "+tt.wantTitle, func(t *testing.T) {
			gw := newOnboardingFakeGateway()
			gw.schoolStep = tt.schoolStep
			app := setupOnboardingTestApp(t, gw)

			resp, body := doOnboardingRequest(t, app, http.MethodGet, "/admin/onboarding", nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("expected status 200, got %d", resp.StatusCode)
			}
			if !strings.Contains(body, tt.wantTitle) {
				t.Errorf("expected body to contain %q, but did not find it", tt.wantTitle)
			}
		})
	}
}

func TestAdminOnboarding_ReopenStep(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.schoolStep = 3 // completed steps 1, 2, 3
	app := setupOnboardingTestApp(t, gw)

	// Reopen step 1
	resp, body := doOnboardingRequest(t, app, http.MethodGet, "/admin/onboarding?step=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("step 1: expected 200, got %d", resp.StatusCode)
	}
	if !strings.Contains(body, "School info") {
		t.Errorf("expected step 1 content, got %s", body)
	}

	// Reopen step 2
	resp, body = doOnboardingRequest(t, app, http.MethodGet, "/admin/onboarding?step=2", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("step 2: expected 200, got %d", resp.StatusCode)
	}
	if !strings.Contains(body, "Academic calendar") {
		t.Errorf("expected step 2 content")
	}

	// Reopen step 3
	resp, body = doOnboardingRequest(t, app, http.MethodGet, "/admin/onboarding?step=3", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("step 3: expected 200, got %d", resp.StatusCode)
	}
	if !strings.Contains(body, "Classes") {
		t.Errorf("expected step 3 content")
	}
}

const (
	testUserID   = "usr-admin-user"
	testTenantID = "tenant-1"
)

func TestAdminOnboarding_Step1_SaveDataThenStep(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.schoolStep = 0
	app := setupOnboardingTestApp(t, gw)

	tok := formtoken.Issue(testUserID, "onboarding.step.1", testTenantID)
	form := url.Values{
		"form_token":       {tok},
		"step":             {"1"},
		"name":             {"New Riverside Academy"},
		"email":            {"admin@riverside.edu"},
		"phone":            {"+85512345678"},
		"address":          {"Preah Norodom Blvd"},
		"primary_color":    {"#2563EB"},
		"accent_color":     {"#3B82F6"},
		"currency":         {"USD"},
		"default_language": {"en"},
		"timezone":         {"Asia/Phnom_Penh"},
	}

	resp, _ := doOnboardingRequest(t, app, http.MethodPost, "/admin/onboarding", form)
	if resp.StatusCode != http.StatusSeeOther && resp.StatusCode != http.StatusOK {
		t.Fatalf("expected redirect or 200, got %d", resp.StatusCode)
	}

	// Assert data call was made
	if !gw.hasCall("PATCH /api/v1/tenants/me") {
		t.Error("expected PATCH /api/v1/tenants/me was called")
	}
	// Assert step call was made
	if gw.callCount("POST /api/v1/tenants/") == 0 {
		t.Error("expected CompleteOnboardingStep call was made")
	}
}

func TestAdminOnboarding_Step1_DataCallFails_StaysNoStepCall(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.schoolStep = 0
	gw.failMethod = http.MethodPatch
	gw.failPath = "/api/v1/tenants/me"
	gw.failStatus = http.StatusInternalServerError
	gw.failMessage = "database connection error"
	app := setupOnboardingTestApp(t, gw)

	tok := formtoken.Issue(testUserID, "onboarding.step.1", testTenantID)
	form := url.Values{
		"form_token":       {tok},
		"step":             {"1"},
		"name":             {"Unique School Name Typed By Admin"},
		"email":            {"admin@riverside.edu"},
		"phone":            {"+85512345678"},
		"currency":         {"USD"},
		"default_language": {"en"},
		"timezone":         {"Asia/Phnom_Penh"},
	}

	resp, body := doOnboardingRequest(t, app, http.MethodPost, "/admin/onboarding", form)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 to stay on step, got %d", resp.StatusCode)
	}

	// 1. Stays on step 1
	if !strings.Contains(body, "School info") {
		t.Error("expected wizard to stay on step 1")
	}
	// 2. Input values are kept
	if !strings.Contains(body, "Unique School Name Typed By Admin") {
		t.Error("expected typed school name to be kept in the form")
	}
	// 3. No step call made
	if gw.callCount("POST /api/v1/tenants/") > 0 {
		t.Error("CompleteOnboardingStep must NOT be called when data save fails")
	}
	// 4. No Go error text in response body
	if strings.Contains(body, "database connection error") {
		t.Error("raw Go error text must not be shown in response body")
	}
}

func TestAdminOnboarding_Step1_StepCallFails_Stays(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.schoolStep = 0
	gw.failMethod = http.MethodPost
	gw.failPath = "/api/v1/tenants/tenant-1/onboarding"
	gw.failStatus = http.StatusBadRequest
	gw.failMessage = "complete the previous onboarding step first"
	app := setupOnboardingTestApp(t, gw)

	tok := formtoken.Issue(testUserID, "onboarding.step.1", testTenantID)
	form := url.Values{
		"form_token":       {tok},
		"step":             {"1"},
		"name":             {"Kept Name Value"},
		"email":            {"admin@riverside.edu"},
		"phone":            {"+85512345678"},
		"currency":         {"USD"},
		"default_language": {"en"},
		"timezone":         {"Asia/Phnom_Penh"},
	}

	resp, body := doOnboardingRequest(t, app, http.MethodPost, "/admin/onboarding", form)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 to stay on step, got %d", resp.StatusCode)
	}

	if !strings.Contains(body, "School info") {
		t.Error("expected wizard to stay on step 1")
	}
	if !strings.Contains(body, "Kept Name Value") {
		t.Error("expected values to be kept")
	}
	if !strings.Contains(body, "complete the previous onboarding step first") {
		t.Error("expected validation message to be shown")
	}
}

func TestAdminOnboarding_Step1_FieldValidation_BeforeAnyCall(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.schoolStep = 0
	app := setupOnboardingTestApp(t, gw)

	tok := formtoken.Issue(testUserID, "onboarding.step.1", testTenantID)
	// Missing name and phone
	form := url.Values{
		"form_token": {tok},
		"step":       {"1"},
		"email":      {"not-an-email"},
	}

	resp, body := doOnboardingRequest(t, app, http.MethodPost, "/admin/onboarding", form)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	// Assert no backend calls made
	if gw.hasCall("PATCH /api/v1/tenants/me") || gw.callCount("POST /api/v1/tenants/") > 0 {
		t.Error("backend must NOT be called when field validation fails")
	}

	// Assert localized field error is shown
	if !strings.Contains(body, "School name is required") {
		t.Error("expected field error for missing school name")
	}
}

func TestAdminOnboarding_Step2_SaveDataThenStep(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.schoolStep = 1
	app := setupOnboardingTestApp(t, gw)

	tok := formtoken.Issue(testUserID, "onboarding.step.2", testTenantID)
	form := url.Values{
		"form_token":        {tok},
		"step":              {"2"},
		"year_name":         {"2026-2027"},
		"start_date":        {"2026-09-01"},
		"end_date":          {"2027-06-30"},
		"term_name[]":       {"Term 1", "Term 2"},
		"term_start_date[]": {"2026-09-01", "2027-02-01"},
		"term_end_date[]":   {"2027-01-31", "2027-06-30"},
	}

	resp, _ := doOnboardingRequest(t, app, http.MethodPost, "/admin/onboarding", form)
	if resp.StatusCode != http.StatusSeeOther && resp.StatusCode != http.StatusOK {
		t.Fatalf("expected redirect or 200, got %d", resp.StatusCode)
	}

	if !gw.hasCall("POST /api/v1/academic/years") {
		t.Error("expected POST /api/v1/academic/years was called")
	}
	if !gw.hasCall("POST /api/v1/academic/terms") {
		t.Error("expected POST /api/v1/academic/terms was called")
	}
	if gw.callCount("POST /api/v1/tenants/") == 0 {
		t.Error("expected CompleteOnboardingStep call was made")
	}
}

func TestAdminOnboarding_Step2_DataCallFails_StaysNoStepCall(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.schoolStep = 1
	gw.failMethod = http.MethodPost
	gw.failPath = "/api/v1/academic/years"
	gw.failStatus = http.StatusInternalServerError
	gw.failMessage = "database failure"
	app := setupOnboardingTestApp(t, gw)

	tok := formtoken.Issue(testUserID, "onboarding.step.2", testTenantID)
	form := url.Values{
		"form_token":        {tok},
		"step":              {"2"},
		"year_name":         {"2026-2027 Kept"},
		"start_date":        {"2026-09-01"},
		"end_date":          {"2027-06-30"},
		"term_name[]":       {"Term 1"},
		"term_start_date[]": {"2026-09-01"},
		"term_end_date[]":   {"2027-01-31"},
	}

	resp, body := doOnboardingRequest(t, app, http.MethodPost, "/admin/onboarding", form)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	if !strings.Contains(body, "Academic calendar") {
		t.Error("expected wizard to stay on step 2")
	}
	if !strings.Contains(body, "2026-2027 Kept") {
		t.Error("expected typed year name to be kept")
	}
	if gw.callCount("POST /api/v1/tenants/") > 0 {
		t.Error("CompleteOnboardingStep must not be called when data call fails")
	}
}

func TestAdminOnboarding_Step3_SaveDataThenStep(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.schoolStep = 2
	app := setupOnboardingTestApp(t, gw)

	tok := formtoken.Issue(testUserID, "onboarding.step.3", testTenantID)
	form := url.Values{
		"form_token":         {tok},
		"step":               {"3"},
		"class_name":         {"Grade 10"},
		"grade_level":        {"10"},
		"section_name[]":     {"Section A"},
		"section_capacity[]": {"35"},
	}

	resp, _ := doOnboardingRequest(t, app, http.MethodPost, "/admin/onboarding", form)
	if resp.StatusCode != http.StatusSeeOther && resp.StatusCode != http.StatusOK {
		t.Fatalf("expected redirect or 200, got %d", resp.StatusCode)
	}

	if !gw.hasCall("POST /api/v1/academic/classes") {
		t.Error("expected class creation call")
	}
	if gw.callCount("POST /api/v1/tenants/") == 0 {
		t.Error("expected CompleteOnboardingStep call")
	}
}

func TestAdminOnboarding_Step4_AddUser_SessionOnly(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.schoolStep = 3
	app := setupOnboardingTestApp(t, gw)

	tok := formtoken.Issue(testUserID, "onboarding.step.4", testTenantID)
	form := url.Values{
		"form_token": {tok},
		"step":       {"4"},
		"action":     {"add_user"},
		"first_name": {"Alice"},
		"last_name":  {"Teacher"},
		"user_email": {"alice@riverside.edu"},
		"user_role":  {"TEACHER"},
	}

	resp, body := doOnboardingRequest(t, app, http.MethodPost, "/admin/onboarding", form)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	// 1. User provision call was made
	if !gw.hasCall("POST /api/v1/auth/users") {
		t.Error("expected ProvisionUser was called")
	}
	// 2. Added user is rendered in session list
	if !strings.Contains(body, "Alice Teacher") || !strings.Contains(body, "alice@riverside.edu") {
		t.Error("expected Alice Teacher to appear in session users list")
	}
	// 3. CompleteOnboardingStep was NOT called
	if gw.callCount("POST /api/v1/tenants/") > 0 {
		t.Error("CompleteOnboardingStep must NOT be called on add_user")
	}

	// When reopened via fresh GET: session users list is empty
	getResp, getBody := doOnboardingRequest(t, app, http.MethodGet, "/admin/onboarding?step=4", nil)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET expected 200, got %d", getResp.StatusCode)
	}
	if strings.Contains(getBody, "Alice Teacher") {
		t.Error("reopening step 4 must not show earlier users from previous session")
	}
	if !strings.Contains(getBody, "Users added earlier") {
		t.Error("expected UX B1 notListed note when reopened")
	}
}

func TestAdminOnboarding_Step4_FinishSetup_OnlyOnLastStep(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.schoolStep = 3
	app := setupOnboardingTestApp(t, gw)

	tok := formtoken.Issue(testUserID, "onboarding.step.4", testTenantID)
	form := url.Values{
		"form_token": {tok},
		"step":       {"4"},
		"action":     {"finish"},
	}

	resp, body := doOnboardingRequest(t, app, http.MethodPost, "/admin/onboarding", form)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	// 1. Assert step 4 then step 5 were sent in order
	steps := gw.getOnboardingSteps()
	if len(steps) != 2 || steps[0] != 4 || steps[1] != 5 {
		t.Errorf("expected onboarding steps [4, 5] sent in order, got: %v", steps)
	}

	// 2. School step is 5 and status becomes ACTIVE
	if gw.schoolStep != 5 {
		t.Errorf("expected schoolStep to be 5, got %d", gw.schoolStep)
	}
	if gw.schoolStatus != "ACTIVE" {
		t.Errorf("expected schoolStatus to be ACTIVE, got %s", gw.schoolStatus)
	}

	// 3. Response shows ACTIVE status badge and ready message
	if !strings.Contains(body, "ACTIVE") {
		t.Error("expected ACTIVE status badge on finish")
	}
	if !strings.Contains(body, "Your school is ready") {
		t.Error("expected ready message")
	}
}

// TestAdminOnboarding_Step4_Finish_SendsStep4ThenStep5_StatusActive directly verifies
// the onboarding state machine requirement: starting at schoolStep = 3, clicking Finish
// must send step 4 first, then step 5, and the school status becomes ACTIVE.
func TestAdminOnboarding_Step4_Finish_SendsStep4ThenStep5_StatusActive(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.schoolStep = 3 // Starting at schoolStep = 3
	app := setupOnboardingTestApp(t, gw)

	tok := formtoken.Issue(testUserID, "onboarding.step.4", testTenantID)
	form := url.Values{
		"form_token": {tok},
		"step":       {"4"},
		"action":     {"finish"},
	}

	resp, body := doOnboardingRequest(t, app, http.MethodPost, "/admin/onboarding", form)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	// Assert step 4 then step 5 are sent in order
	steps := gw.getOnboardingSteps()
	if len(steps) != 2 {
		t.Fatalf("expected exactly 2 CompleteOnboardingStep calls, got %d: %v", len(steps), steps)
	}
	if steps[0] != 4 {
		t.Errorf("expected first step call to be 4, got %d", steps[0])
	}
	if steps[1] != 5 {
		t.Errorf("expected second step call to be 5, got %d", steps[1])
	}

	// Assert school status becomes ACTIVE and school step is 5
	if gw.schoolStatus != "ACTIVE" {
		t.Errorf("expected school status to become ACTIVE, got %q", gw.schoolStatus)
	}
	if gw.schoolStep != 5 {
		t.Errorf("expected final schoolStep to be 5, got %d", gw.schoolStep)
	}

	// Assert completion view rendered
	if !strings.Contains(body, "ACTIVE") {
		t.Error("expected body to contain ACTIVE status badge")
	}
	if !strings.Contains(body, "Your school is ready") {
		t.Error("expected body to contain 'Your school is ready'")
	}
}

func TestAdminOnboarding_DoublePost_OneCallPerStep(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.schoolStep = 0
	app := setupOnboardingTestApp(t, gw)

	tok := formtoken.Issue(testUserID, "onboarding.step.1", testTenantID)
	form := url.Values{
		"form_token":       {tok},
		"step":             {"1"},
		"name":             {"Double Post Test"},
		"email":            {"admin@riverside.edu"},
		"phone":            {"+85512345678"},
		"currency":         {"USD"},
		"default_language": {"en"},
		"timezone":         {"Asia/Phnom_Penh"},
	}

	// First submit
	resp1, _ := doOnboardingRequest(t, app, http.MethodPost, "/admin/onboarding", form)
	if resp1.StatusCode != http.StatusSeeOther && resp1.StatusCode != http.StatusOK {
		t.Fatalf("first submit failed with status %d", resp1.StatusCode)
	}

	// Second submit with EXACT same token
	resp2, _ := doOnboardingRequest(t, app, http.MethodPost, "/admin/onboarding", form)
	if resp2.StatusCode != http.StatusOK && resp2.StatusCode != http.StatusSeeOther {
		t.Fatalf("second submit failed with status %d", resp2.StatusCode)
	}

	// Exactly one PATCH /api/v1/tenants/me call made!
	patchCalls := 0
	for _, call := range gw.calls {
		if call == "PATCH /api/v1/tenants/me" {
			patchCalls++
		}
	}
	if patchCalls != 1 {
		t.Errorf("expected exactly 1 call to PATCH /api/v1/tenants/me, got %d", patchCalls)
	}
}

func TestAdminOnboarding_RoleGuard(t *testing.T) {
	gw := newOnboardingFakeGateway()
	app := setupOnboardingTestApp(t, gw)

	roles := []string{"teacher", "student", "parent"}
	for _, role := range roles {
		t.Run(role+" rejected with not found", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/admin/onboarding", nil)
			req.AddCookie(&http.Cookie{
				Name:  "access_token",
				Value: makeHandlerTestJWT(role, "user1", "User One"),
			})
			resp, _ := app.Test(req, 5000)
			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("expected 404 for role %s, got %d", role, resp.StatusCode)
			}
		})
	}
}

// TestAdminOnboarding_StepDataBackendError_500 verifies W4 and W5:
// on 500 backend error when loading tenant on GET, a localized generic error
// is rendered and no raw Go error text leaks into the response body.
func TestAdminOnboarding_StepDataBackendError_500(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.failMethod = http.MethodGet
	gw.failPath = "/api/v1/tenants/me"
	gw.failStatus = http.StatusInternalServerError
	gw.failMessage = "database connection failure 500"

	app := setupOnboardingTestApp(t, gw)

	resp, body := doOnboardingRequest(t, app, http.MethodGet, "/admin/onboarding", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	// Should show localized retry error message from onboarding.stepDataFailed
	if !strings.Contains(body, "Failed to load step data") {
		t.Errorf("expected localized error message 'Failed to load step data' in body, got: %s", body)
	}

	// Raw backend error string must NOT leak to client
	if strings.Contains(body, "database connection failure") {
		t.Errorf("raw backend error text leaked into response body: %s", body)
	}
}

// TestAdminOnboarding_StepDataBackendError_502 verifies W4 and W5:
// on 502 Bad Gateway when loading step data on GET, a localized generic error
// is rendered and no upstream error text leaks.
func TestAdminOnboarding_StepDataBackendError_502(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.schoolStep = 2 // Step 2 completed, opening step 3
	gw.failMethod = http.MethodGet
	gw.failPath = "/api/v1/academic/classes"
	gw.failStatus = http.StatusBadGateway
	gw.failMessage = "upstream gateway unavailable 502"

	app := setupOnboardingTestApp(t, gw)

	resp, body := doOnboardingRequest(t, app, http.MethodGet, "/admin/onboarding?step=3", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	if !strings.Contains(body, "Failed to load step data") {
		t.Errorf("expected localized error message 'Failed to load step data' in body, got: %s", body)
	}

	if strings.Contains(body, "upstream gateway unavailable") {
		t.Errorf("raw backend error text leaked into response body: %s", body)
	}
}

// TestAdminOnboarding_Step3_EmptyClasses verifies W4 and W10:
// When opening step 3 and no classes exist yet, the shared localized empty state is rendered.
func TestAdminOnboarding_Step3_EmptyClasses(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.schoolStep = 2
	gw.classes = nil // empty classes list

	app := setupOnboardingTestApp(t, gw)

	resp, body := doOnboardingRequest(t, app, http.MethodGet, "/admin/onboarding?step=3", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	// Localized empty state for classes
	if !strings.Contains(body, "No classes added yet") {
		t.Errorf("expected localized empty state 'No classes added yet', got: %s", body)
	}
}

// TestAdminOnboarding_TenantIsolation verifies tenant isolation:
// School admin requests are strictly scoped to the authenticated school tenant.
func TestAdminOnboarding_TenantIsolation(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.schoolStep = 0
	app := setupOnboardingTestApp(t, gw)

	resp, body := doOnboardingRequest(t, app, http.MethodGet, "/admin/onboarding", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	// Must load authenticated school's data
	if !strings.Contains(body, "Riverside Academy") {
		t.Errorf("expected body to contain school name 'Riverside Academy'")
	}

	// Gateway call must be to /api/v1/tenants/me
	if !gw.hasCall("GET /api/v1/tenants/me") {
		t.Errorf("expected call to GET /api/v1/tenants/me for tenant scoping")
	}
}
