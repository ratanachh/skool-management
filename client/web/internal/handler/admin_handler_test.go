package handler_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

// fakeSchoolGateway answers like the API gateway for a school named "Riverside Academy", recording
// every call it receives. A test overrides individual routes to simulate rejections and failures.
type fakeSchoolGateway struct {
	mu        sync.Mutex
	calls     []string
	bodies    map[string]string
	overrides map[string]http.HandlerFunc
}

func (g *fakeSchoolGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	key := r.Method + " " + r.URL.Path
	g.mu.Lock()
	g.calls = append(g.calls, key)
	if g.bodies == nil {
		g.bodies = map[string]string{}
	}
	g.bodies[key] = string(body)
	override := g.overrides[key]
	g.mu.Unlock()
	if override != nil {
		override(w, r)
		return
	}

	data := func(value string, meta ...string) {
		w.Header().Set("Content-Type", "application/json")
		out := `{"success":true,"data":` + value
		if len(meta) > 0 {
			out += `,"meta":` + meta[0]
		}
		_, _ = w.Write([]byte(out + `}`))
	}
	switch key {
	case "GET /api/v1/auth/me":
		data(`{"id":"u"}`)
	case "GET /api/v1/tenants/me", "PATCH /api/v1/tenants/me":
		data(`{"id":"t-1","name":"Riverside Academy","subdomain":"riverside","email":"office@riverside.edu","status":"ACTIVE","plan_id":"growth",
			"quota":{"max_students":500,"max_teachers":40,"max_storage_mb":1000},
			"branding":{"logo_url":"/api/v1/assets/public/t-1/logo.png","primary_color":"#112233","accent_color":"#445566"},
			"regional":{"country":"KH","currency":"KHR","timezone":"Asia/Phnom_Penh","default_language":"en"},
			"policies":{"require_staff_2fa":true,"parent_self_registration":false}}`)
	case "GET /api/v1/students/stats":
		data(`{"total":1200,"active":1180,"by_status":{"ENROLLED":1180,"WITHDRAWN":20},"sections":[{"class_id":"c1","section_id":"s1","count":27}]}`)
	case "GET /api/v1/staff/stats":
		data(`{"total":90,"by_status":{"ACTIVE":88,"ON_LEAVE":2},"by_role":{"TEACHER":77},"department_count":9}`)
	case "GET /api/v1/finance-reports/collection-summary":
		data(`{"total_collected":98765}`)
	case "GET /api/v1/academic/classes":
		data(`[{"id":"c1","name":"Year Nine","code":"Y9","grade_level":9},{"id":"c2","name":"Year Empty","code":"Y0","grade_level":1}]`)
	case "GET /api/v1/academic/sections":
		data(`[{"id":"s1","class_id":"c1","name":"Blue","capacity":30,"room_number":"R-7","head_teacher_id":"u-amara"},{"id":"s2","class_id":"c1","name":"Red","capacity":25}]`)
	case "GET /api/v1/academic/subjects":
		data(`[{"id":"sub-1","code":"BIO","name":"Biology"}]`)
	case "GET /api/v1/academic/years/active":
		data(`{"id":"y1","name":"2030-2031","start_date":"2030-08-01T00:00:00Z","end_date":"2031-05-01T00:00:00Z","is_current":true}`)
	case "GET /api/v1/academic/terms":
		data(`[{"id":"tm1","name":"Monsoon Term","start_date":"2030-08-01T00:00:00Z","end_date":"2030-12-01T00:00:00Z","is_current":true}]`)
	case "GET /api/v1/attendance/summary":
		data(`{"date":"` + r.URL.Query().Get("date") + `","total":{"total_students":27,"present_count":20,"late_count":3,"absent_count":3,"excused_count":1,"attendance_percentage":85.2},
			"sections":[{"class_id":"c1","section_id":"s1","total_students":27,"present_count":20,"late_count":3,"absent_count":3,"excused_count":1,"attendance_percentage":85.2}]}`)
	case "GET /api/v1/auth/audit-logs":
		data(`[{"id":"l1","username":"amara@riverside.edu","action":"USER_LOGIN","timestamp":"` + time.Now().Add(-10*time.Minute).Format(time.RFC3339) + `"}]`)
	case "GET /api/v1/students":
		data(`[{"id":"st1","admission_number":"ADM-777","first_name":"Dara","last_name":"Chan","class_id":"c1","section_id":"s1","guardian_name":"Sok Chan","status":"ENROLLED"}]`, `{"total":41,"page":2,"page_size":20,"total_pages":3}`)
	case "GET /api/v1/students/st1":
		data(`{"id":"st1","admission_number":"ADM-777","first_name":"Dara","last_name":"Chan","class_id":"c1","section_id":"s1","guardian_name":"Sok Chan","guardian_email":"sok@example.com","status":"ENROLLED"}`)
	case "GET /api/v1/staff":
		if r.URL.Query().Get("page") == "" {
			data(`[{"id":"sf1","user_id":"u-amara","employee_code":"EMP-9","first_name":"Amara","last_name":"Teacher","email":"amara@riverside.edu","role":"TEACHER","status":"ACTIVE"}]`)
			return
		}
		data(`[{"id":"sf1","user_id":"u-amara","employee_code":"EMP-9","first_name":"Amara","last_name":"Teacher","email":"amara@riverside.edu","department":"Sciences","role":"TEACHER","status":"ACTIVE","subject_ids":["sub-1"]}]`, `{"total":1,"page":1,"page_size":20,"total_pages":1}`)
	case "GET /api/v1/staff/sf1":
		data(`{"id":"sf1","employee_code":"EMP-9","first_name":"Amara","last_name":"Teacher","email":"amara@riverside.edu","role":"TEACHER","status":"ACTIVE"}`)
	case "POST /api/v1/admissions":
		data(`{"id":"st-new"}`)
	case "POST /api/v1/staff":
		data(`{"id":"sf-new"}`)
	case "PUT /api/v1/staff/sf-new":
		data(`{"id":"sf-new"}`)
	case "POST /api/v1/auth/users":
		data(`{"id":"usr-new","external_id":"idp-new"}`)
	case "POST /api/v1/auth/users/usr-new/password-reset", "POST /api/v1/academic/classes", "POST /api/v1/academic/sections":
		data(`{}`)
	case "POST /api/v1/assets/upload":
		data(`{"url":"/api/v1/assets/public/t-1/branding/new.png"}`)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (g *fakeSchoolGateway) body(key string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.bodies[key]
}

func (g *fakeSchoolGateway) called(key string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, call := range g.calls {
		if call == key {
			return true
		}
	}
	return false
}

func rejectWith(status int, message string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": message})
	}
}

// acceptsSessions answers the profile call for a fake gateway that does not model it, so a test
// about what a page does with the gateway's data has a session the gateway accepted. A fake that
// answers the profile itself, with a profile or a 401, keeps its answer.
func acceptsSessions(gateway http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/auth/me" {
			gateway.ServeHTTP(w, r)
			return
		}
		rec := httptest.NewRecorder()
		gateway.ServeHTTP(rec, r)
		var own struct {
			Success bool            `json:"success"`
			Data    json.RawMessage `json:"data"`
		}
		answered := rec.Code == http.StatusUnauthorized ||
			rec.Code == http.StatusOK && json.Unmarshal(rec.Body.Bytes(), &own) == nil && own.Success && bytes.HasPrefix(bytes.TrimSpace(own.Data), []byte("{"))
		if answered {
			for name, values := range rec.Header() {
				w.Header()[name] = values
			}
			w.WriteHeader(rec.Code)
			_, _ = w.Write(rec.Body.Bytes())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"data":{"id":"u"}}`))
	})
}

func adminApp(t *testing.T, gateway http.Handler) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(acceptsSessions(gateway))
	t.Cleanup(srv.Close)
	cfg := newTestConfig(srv.URL)
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, srv.Client())).SetupRoutes(app)
	return app
}

func adminRequest(t *testing.T, app *fiber.App, method string, path string, form url.Values) (*http.Response, string) {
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
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("school_admin", "riverside.admin", "Riverside Admin", "Riverside Academy")})
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, path, err)
	}
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func assertContains(t *testing.T, body string, wanted ...string) {
	t.Helper()
	for _, text := range wanted {
		if !strings.Contains(body, text) {
			t.Errorf("page is missing %q", text)
		}
	}
}

func TestAdminPages_ShowLiveSchoolData(t *testing.T) {
	// Every hard-coded value the pages used to show must be gone.
	staticValues := []string{"Greenwood", "Sarah Jenkins", "Michael Chen", "Alex Morgan", "1,248", "$42,500", "Honor Roll", "Open Positions", "skool.app", "2026-10-10", "Fall Semester"}

	tests := []struct {
		name string
		path string
		want []string
	}{
		{name: "overview", path: "/admin", want: []string{"Riverside Academy", "1,180", "77", "៛98,765", "Year Nine", "85.2%", "amara@riverside.edu", "signed in", "1,180 / 500"}},
		{name: "students", path: "/admin/students", want: []string{"Dara Chan", "ADM-777", "Year Nine - Blue", "Sok Chan", "Enrolled", "1,180", "41 results", "Page 2 of 3"}},
		{name: "student table", path: "/admin/students/table?q=dara&page=2", want: []string{"Dara Chan", "ADM-777"}},
		{name: "student detail", path: "/admin/students/st1", want: []string{"Dara Chan", "sok@example.com", "Year Nine - Blue"}},
		{name: "teachers", path: "/admin/teachers", want: []string{"Amara Teacher", "EMP-9", "Sciences", "Biology", "77", "9"}},
		{name: "teacher detail", path: "/admin/teachers/sf1", want: []string{"Amara Teacher", "amara@riverside.edu"}},
		{name: "classes", path: "/admin/classes", want: []string{"Year Nine", "Blue", "R-7", "Amara Teacher", "27 / 30", "0 / 25", "Year Empty", "No sections yet"}},
		{name: "attendance", path: "/admin/attendance?date=2030-09-01", want: []string{"85.2%", "Year Nine - Blue", "Year Nine - Red", "Not recorded", "2030-09-01"}},
		{name: "settings", path: "/admin/settings", want: []string{"Riverside Academy", "office@riverside.edu", "riverside", "growth", "Asia/Phnom_Penh", "2030-2031", "Monsoon Term", "#112233"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := adminApp(t, &fakeSchoolGateway{})
			resp, body := adminRequest(t, app, http.MethodGet, tt.path, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d", resp.StatusCode)
			}
			assertContains(t, body, tt.want...)
			for _, static := range staticValues {
				if strings.Contains(body, static) {
					t.Errorf("page still shows hard-coded %q", static)
				}
			}
		})
	}
}

func TestAdminPages_ApplySchoolBranding(t *testing.T) {
	app := adminApp(t, &fakeSchoolGateway{})
	_, body := adminRequest(t, app, http.MethodGet, "/admin", nil)
	assertContains(t, body, ".school-btn{background-color:#112233", ".school-accent{color:#445566", `src="/api/v1/assets/public/t-1/logo.png"`)
}

func TestAdminPages_GatewayFailureSaysUnavailable(t *testing.T) {
	gateway := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })

	tests := []struct {
		path       string
		wantStatus int
	}{
		{path: "/admin", wantStatus: 200},
		{path: "/admin/students", wantStatus: 200},
		{path: "/admin/students/table", wantStatus: 200},
		{path: "/admin/teachers", wantStatus: 200},
		{path: "/admin/teachers/table", wantStatus: 200},
		{path: "/admin/classes", wantStatus: 200},
		{path: "/admin/attendance", wantStatus: 200},
		{path: "/admin/settings", wantStatus: http.StatusBadGateway},
		{path: "/admin/students/st1", wantStatus: http.StatusBadGateway},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			app := adminApp(t, acceptsSessions(gateway))
			resp, body := adminRequest(t, app, http.MethodGet, tt.path, nil)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			assertContains(t, body, "couldn&#39;t be loaded")
			for _, mockName := range mockSchoolNames {
				if strings.Contains(body, mockName) {
					t.Errorf("a real-gateway page shows mock school %q", mockName)
				}
			}
		})
	}
}

func TestAdminDetail_RecordOfAnotherSchoolIsNotFound(t *testing.T) {
	gateway := &fakeSchoolGateway{overrides: map[string]http.HandlerFunc{"GET /api/v1/students/other": rejectWith(404, "student not found")}}
	resp, body := adminRequest(t, adminApp(t, gateway), http.MethodGet, "/admin/students/other", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
	assertContains(t, body, "part of your school")
}

func TestAdminPages_RequireSchoolAdminRole(t *testing.T) {
	gateway := &fakeSchoolGateway{}
	app := adminApp(t, gateway)
	for _, path := range []string{"/admin/students/table", "/admin/settings"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("teacher", "t", "T")})
		resp, err := app.Test(req, 5000)
		if err != nil || resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status = %v, err = %v, want 404", path, resp.StatusCode, err)
		}
	}
	form := url.Values{"section": {"policies"}}
	req := httptest.NewRequest(http.MethodPut, "/admin/settings", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("teacher", "t", "T")})
	if resp, err := app.Test(req, 5000); err != nil || resp.StatusCode != http.StatusNotFound {
		t.Errorf("teacher saving settings: status = %v, err = %v, want 404", resp.StatusCode, err)
	}
	if gateway.called("PATCH /api/v1/tenants/me") {
		t.Error("a teacher's settings change reached the gateway")
	}
}

func TestAdminCreateStudent(t *testing.T) {
	t.Run("sends class and section from the single picker", func(t *testing.T) {
		gateway := &fakeSchoolGateway{}
		resp, _ := adminRequest(t, adminApp(t, gateway), http.MethodPost, "/admin/students", url.Values{
			"first_name": {" Dara "}, "last_name": {"Chan"}, "gender": {"MALE"}, "date_of_birth": {"2012-05-01"}, "placement": {"c1|s1"},
		})
		if got := resp.Header.Get("HX-Redirect"); got != "/admin/students/st-new" {
			t.Fatalf("HX-Redirect = %q", got)
		}
		var sent map[string]any
		if err := json.Unmarshal([]byte(gateway.body("POST /api/v1/admissions")), &sent); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if sent["first_name"] != "Dara" || sent["class_id"] != "c1" || sent["section_id"] != "s1" {
			t.Errorf("unexpected admission: %v", sent)
		}
	})

	failures := []struct {
		name string
		form url.Values
		want string
		sent bool
	}{
		{name: "missing name", form: url.Values{"first_name": {"Dara"}}, want: "name are required"},
		{name: "bad date", form: url.Values{"first_name": {"D"}, "last_name": {"C"}, "date_of_birth": {"soon"}}, want: "valid date"},
		{name: "api rejection is shown", form: url.Values{"first_name": {"D"}, "last_name": {"C"}}, want: "quota exceeded", sent: true},
	}
	for _, tt := range failures {
		t.Run(tt.name, func(t *testing.T) {
			gateway := &fakeSchoolGateway{overrides: map[string]http.HandlerFunc{"POST /api/v1/admissions": rejectWith(400, "quota exceeded")}}
			resp, body := adminRequest(t, adminApp(t, gateway), http.MethodPost, "/admin/students", tt.form)
			if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Redirect") != "" {
				t.Errorf("status = %d, redirect = %q; the form should stay open", resp.StatusCode, resp.Header.Get("HX-Redirect"))
			}
			assertContains(t, body, tt.want)
			if gateway.called("POST /api/v1/admissions") != tt.sent {
				t.Errorf("reached the gateway = %v, want %v", !tt.sent, tt.sent)
			}
		})
	}

	t.Run("storage failure details stay out of the page", func(t *testing.T) {
		gateway := &fakeSchoolGateway{overrides: map[string]http.HandlerFunc{"POST /api/v1/admissions": rejectWith(500, "pq: relation students is broken")}}
		_, body := adminRequest(t, adminApp(t, gateway), http.MethodPost, "/admin/students", url.Values{"first_name": {"D"}, "last_name": {"C"}})
		if strings.Contains(body, "pq:") {
			t.Errorf("page exposes a storage error: %s", body)
		}
		assertContains(t, body, "couldn&#39;t be saved")
	})
}

func TestAdminCreateTeacher(t *testing.T) {
	form := url.Values{"first_name": {"Vanna"}, "last_name": {"Sok"}, "email": {"Vanna@School.edu"}, "invite": {"true"}}

	t.Run("creates the record, the login, the link and the invitation", func(t *testing.T) {
		gateway := &fakeSchoolGateway{}
		resp, _ := adminRequest(t, adminApp(t, gateway), http.MethodPost, "/admin/teachers", form)
		if got := resp.Header.Get("HX-Redirect"); got != "/admin/teachers/sf-new" {
			t.Fatalf("HX-Redirect = %q", got)
		}
		wanted := []string{"POST /api/v1/staff", "POST /api/v1/auth/users", "PUT /api/v1/staff/sf-new", "POST /api/v1/auth/users/usr-new/password-reset"}
		if got := strings.Join(gateway.calls[len(gateway.calls)-4:], ","); got != strings.Join(wanted, ",") {
			t.Errorf("calls = %s", got)
		}
		var user map[string]any
		if err := json.Unmarshal([]byte(gateway.body("POST /api/v1/auth/users")), &user); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if user["role"] != "TEACHER" || user["email"] != "vanna@school.edu" {
			t.Errorf("unexpected login request: %v", user)
		}
		for _, forbidden := range []string{"password", "tenant_id", "permissions"} {
			if _, found := user[forbidden]; found {
				t.Errorf("the web client must not send %q", forbidden)
			}
		}
		if got := gateway.body("PUT /api/v1/staff/sf-new"); !strings.Contains(got, "idp-new") {
			t.Errorf("staff record isn't linked to the login's IdP ID: %s", got)
		}
	})

	t.Run("without an invitation no login is created", func(t *testing.T) {
		gateway := &fakeSchoolGateway{}
		noInvite := url.Values{"first_name": {"V"}, "last_name": {"S"}, "email": {"v@s.edu"}}
		adminRequest(t, adminApp(t, gateway), http.MethodPost, "/admin/teachers", noInvite)
		if gateway.called("POST /api/v1/auth/users") {
			t.Error("a login was created without the invitation being chosen")
		}
	})

	t.Run("a failed login keeps the record and says so", func(t *testing.T) {
		gateway := &fakeSchoolGateway{overrides: map[string]http.HandlerFunc{"POST /api/v1/auth/users": rejectWith(409, "email already exists")}}
		resp, _ := adminRequest(t, adminApp(t, gateway), http.MethodPost, "/admin/teachers", form)
		if got := resp.Header.Get("HX-Redirect"); got != "/admin/teachers/sf-new?login=failed" {
			t.Fatalf("HX-Redirect = %q", got)
		}
	})
}

func TestAdminCreateClassAndSection(t *testing.T) {
	gateway := &fakeSchoolGateway{}
	app := adminApp(t, gateway)

	resp, _ := adminRequest(t, app, http.MethodPost, "/admin/classes", url.Values{"name": {"Year 1"}, "code": {"Y1"}, "grade_level": {"1"}})
	if resp.Header.Get("HX-Redirect") != "/admin/classes" {
		t.Errorf("class: HX-Redirect = %q", resp.Header.Get("HX-Redirect"))
	}
	resp, _ = adminRequest(t, app, http.MethodPost, "/admin/sections", url.Values{"class_id": {"c1"}, "name": {"A"}, "capacity": {"30"}})
	if resp.Header.Get("HX-Redirect") != "/admin/classes" {
		t.Errorf("section: HX-Redirect = %q", resp.Header.Get("HX-Redirect"))
	}

	_, body := adminRequest(t, app, http.MethodPost, "/admin/sections", url.Values{"class_id": {"c1"}, "name": {"A"}, "capacity": {"many"}})
	assertContains(t, body, "whole number")
}

func TestAdminUpdateSettings(t *testing.T) {
	tests := []struct {
		name       string
		form       url.Values
		wantFields map[string]any
		wantAbsent []string
	}{
		{
			name:       "profile section sends only profile fields",
			form:       url.Values{"section": {"profile"}, "name": {" New Name "}, "email": {"a@b.edu"}, "primary_color": {"#000000"}, "require_staff_2fa": {"true"}},
			wantFields: map[string]any{"name": "New Name", "email": "a@b.edu"},
			wantAbsent: []string{"primary_color", "require_staff_2fa", "timezone"},
		},
		{
			name:       "unticked policies are sent as off",
			form:       url.Values{"section": {"policies"}},
			wantFields: map[string]any{"require_staff_2fa": false, "parent_self_registration": false},
			wantAbsent: []string{"name"},
		},
		{
			name:       "regional section",
			form:       url.Values{"section": {"regional"}, "timezone": {"UTC"}, "currency": {"USD"}, "country": {"KH"}, "default_language": {"km"}},
			wantFields: map[string]any{"timezone": "UTC", "default_language": "km"},
			wantAbsent: []string{"logo_url"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gateway := &fakeSchoolGateway{}
			resp, body := adminRequest(t, adminApp(t, gateway), http.MethodPut, "/admin/settings", tt.form)
			if resp.StatusCode != http.StatusOK {
				t.Errorf("status = %d, want 200", resp.StatusCode)
			}
			assertContains(t, body, "data-toast-success=\"true\"")
			assertContains(t, body, "School settings successfully updated")
			var sent map[string]any
			if err := json.Unmarshal([]byte(gateway.body("PATCH /api/v1/tenants/me")), &sent); err != nil {
				t.Fatalf("decode: %v", err)
			}
			for field, want := range tt.wantFields {
				if sent[field] != want {
					t.Errorf("%s = %v, want %v", field, sent[field], want)
				}
			}
			for _, field := range tt.wantAbsent {
				if _, found := sent[field]; found {
					t.Errorf("%s shouldn't be sent", field)
				}
			}
		})
	}

	t.Run("unknown section is refused", func(t *testing.T) {
		gateway := &fakeSchoolGateway{}
		resp, _ := adminRequest(t, adminApp(t, gateway), http.MethodPut, "/admin/settings", url.Values{"section": {"plan"}})
		if resp.StatusCode != http.StatusBadRequest || gateway.called("PATCH /api/v1/tenants/me") {
			t.Errorf("status = %d, reached gateway = %v", resp.StatusCode, gateway.called("PATCH /api/v1/tenants/me"))
		}
	})

	t.Run("api rejection shows in a toast", func(t *testing.T) {
		gateway := &fakeSchoolGateway{overrides: map[string]http.HandlerFunc{"PATCH /api/v1/tenants/me": rejectWith(400, "contact email is not valid")}}
		resp, body := adminRequest(t, adminApp(t, gateway), http.MethodPut, "/admin/settings", url.Values{"section": {"profile"}, "name": {"N"}, "email": {"x"}})
		if resp.Header.Get("HX-Refresh") != "" {
			t.Error("a rejected save shouldn't refresh the page")
		}
		assertContains(t, body, "contact email is not valid")
	})
}

func TestAdminUploadLogo(t *testing.T) {
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)
	tests := []struct {
		name     string
		content  []byte
		wantSave bool
		wantText string
	}{
		{name: "png is saved", content: png, wantSave: true},
		{name: "svg is refused even when named png", content: []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`), wantText: "PNG, JPEG or WebP"},
		{name: "oversized file is refused", content: append(append([]byte{}, png...), make([]byte, 2*1024*1024)...), wantText: "2 MB or smaller"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gateway := &fakeSchoolGateway{}
			app := adminApp(t, gateway)

			var buf bytes.Buffer
			form := multipart.NewWriter(&buf)
			part, err := form.CreateFormFile("logo", "../../school logo.png")
			if err != nil {
				t.Fatalf("form: %v", err)
			}
			if _, err := part.Write(tt.content); err != nil {
				t.Fatalf("form: %v", err)
			}
			form.Close()

			req := httptest.NewRequest(http.MethodPost, "/admin/settings/logo", &buf)
			req.Header.Set("Content-Type", form.FormDataContentType())
			req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("school_admin", "a", "A")})
			resp, err := app.Test(req, 5000)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			body, _ := io.ReadAll(resp.Body)

			if got := gateway.called("POST /api/v1/assets/upload"); got != tt.wantSave {
				t.Errorf("uploaded = %v, want %v", got, tt.wantSave)
			}
			if tt.wantSave {
				assertContains(t, string(body), "data-toast-success=\"true\"")
				if !strings.Contains(gateway.body("PATCH /api/v1/tenants/me"), "/api/v1/assets/public/t-1/branding/new.png") {
					t.Errorf("logo URL wasn't saved: %s", gateway.body("PATCH /api/v1/tenants/me"))
				}
				if !strings.Contains(gateway.body("POST /api/v1/assets/upload"), `filename="school-logo.png"`) {
					t.Errorf("file name wasn't sanitized")
				}
			} else {
				assertContains(t, string(body), tt.wantText)
			}
		})
	}
}

func TestAdminDeleteLogo(t *testing.T) {
	t.Run("clears the logo URL and returns toast", func(t *testing.T) {
		gateway := &fakeSchoolGateway{}
		app := adminApp(t, gateway)

		req := httptest.NewRequest(http.MethodDelete, "/admin/settings/logo", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("school_admin", "a", "A")})
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)

		if resp.StatusCode != http.StatusOK {
			t.Errorf("status = %d, want 200", resp.StatusCode)
		}
		assertContains(t, string(body), "data-toast-success=\"true\"")
		assertContains(t, string(body), "School logo has been removed")
		if !gateway.called("PATCH /api/v1/tenants/me") {
			t.Error("gateway was not called to clear logo")
		}
		var sent map[string]any
		if err := json.Unmarshal([]byte(gateway.body("PATCH /api/v1/tenants/me")), &sent); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if sent["logo_url"] != "" {
			t.Errorf("logo_url = %v, want empty string", sent["logo_url"])
		}
	})

	t.Run("gateway failure renders error toast", func(t *testing.T) {
		gateway := &fakeSchoolGateway{overrides: map[string]http.HandlerFunc{
			"PATCH /api/v1/tenants/me": rejectWith(500, "database down"),
		}}
		app := adminApp(t, gateway)

		req := httptest.NewRequest(http.MethodDelete, "/admin/settings/logo", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("school_admin", "a", "A")})
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)

		assertContains(t, string(body), "data-toast-success=\"false\"")
	})
}

func TestAdminAttendance_DateHandling(t *testing.T) {
	gateway := &fakeSchoolGateway{}
	_, body := adminRequest(t, adminApp(t, gateway), http.MethodGet, "/admin/attendance?date=not-a-date", nil)
	location, err := time.LoadLocation("Asia/Phnom_Penh")
	if err != nil {
		t.Fatalf("load timezone: %v", err)
	}
	// A bad date falls back to today in the school's timezone rather than reaching the API.
	assertContains(t, body, time.Now().In(location).Format("2006-01-02"))
}

// On a phone the attendance table gives way to one card per section with the same figures; the
// table is kept for wider screens.
func TestAdminAttendanceShowsSectionCardsOnPhones(t *testing.T) {
	_, body := adminRequest(t, adminApp(t, &fakeSchoolGateway{}), http.MethodGet, "/admin/attendance?date=2030-09-01", nil)
	assertContains(t, body, `class="hidden md:block overflow-x-auto"`, `class="md:hidden divide-y divide-white/5"`)
	cards := strings.Split(body, `data-testid="attendance-section-card"`)
	if len(cards) != 3 {
		t.Fatalf("section cards = %d, want 2", len(cards)-1)
	}
	assertContains(t, cards[1], "Year Nine - Blue", "85.2%", "Present")
	assertContains(t, cards[2], "Year Nine - Red", "Not recorded")
}

func TestAdminPages_SchoolNameFromAPIBeatsStaleToken(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/admin", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("school_admin", "a", "A", "Name Before Rename")})
	resp, err := adminApp(t, &fakeSchoolGateway{}).Test(req, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	assertContains(t, string(body), "Riverside Academy")
	if strings.Contains(string(body), "Name Before Rename") {
		t.Error("page shows the school's old name from the token")
	}
}

func TestAdminWrites_GatewayOutageIsNotFakedByMockFallback(t *testing.T) {
	srv := httptest.NewServer(acceptsSessions(failingGateway(http.StatusServiceUnavailable)))
	t.Cleanup(srv.Close)
	cfg := newTestConfig(srv.URL)
	cfg.Environment = "test"
	cfg.MockFallback = true
	app := fiber.New()
	app.Use(middleware.I18n())
	fallbackHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("HX-Redirect", "/admin/students/fake-success")
		w.WriteHeader(http.StatusOK)
	})
	handler.NewDashboardHandler(cfg, client.NewGatewayClient(cfg, fallbackHandler)).SetupRoutes(app)

	resp, body := adminRequest(t, app, http.MethodPost, "/admin/students", url.Values{"first_name": {"D"}, "last_name": {"C"}})
	if resp.Header.Get("HX-Redirect") != "" {
		t.Fatalf("a save during an outage looked successful (redirect %q)", resp.Header.Get("HX-Redirect"))
	}
	assertContains(t, body, "couldn&#39;t be saved")
}

func TestSchoolRecord_SaveShowsAtOnceToEveryAdminOfThatSchoolOnly(t *testing.T) {
	f := newKeptDataFixture(t)
	second, other := sessionToken("SCHOOL_ADMIN", "school-1", "second"), sessionToken("SCHOOL_ADMIN", "school-2", "x")
	f.gw.set(func() { f.gw.accepted[second] = "school-1"; f.gw.accepted[other] = "school-2" })
	shows := func(token string, want string) {
		t.Helper()
		if _, body := f.do(http.MethodGet, "/admin/settings", token, nil); !strings.Contains(body, want) {
			t.Errorf("page does not show %q", want)
		}
	}
	shows(second, "KEPT-1")
	shows(other, "KEPT-2")
	f.do(http.MethodPut, "/admin/settings", f.admin, url.Values{"section": {"profile"}, "name": {"Renamed School"}})
	shows(second, "Renamed School")
	shows(other, "KEPT-2")

	// An onboarding step saves the school's name and records the step.
	_, page := f.do(http.MethodGet, "/admin/onboarding", f.admin, nil)
	_, after, _ := strings.Cut(page, `name="form_token" value="`)
	formToken, _, _ := strings.Cut(after, `"`)
	resp, _ := f.do(http.MethodPost, "/admin/onboarding/step/1", f.admin, url.Values{
		"form_token": {formToken},
		"name":       {"Onboarded School"}, "school_name": {"Onboarded School"}, "email": {"a@example.test"}, "phone": {"012345678"},
		"address": {"Street"}, "country": {"KH"}, "currency": {"USD"}, "timezone": {"Asia/Phnom_Penh"}, "default_language": {"en"},
		"primary_color": {"#112233"}, "accent_color": {"#445566"},
	})
	if f.gw.count(&f.gw.steps) == 0 {
		t.Fatalf("the step was not recorded: status %d", resp.StatusCode)
	}
	shows(second, "Onboarded School")
	shows(other, "KEPT-2")
}

func TestSchoolRecord_AfterSignOutRoleAndPermissionChangesAndDisabledAccount(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(f *keptDataFixture) string
		status int
	}{
		{"sign-out", func(f *keptDataFixture) string {
			f.do(http.MethodPost, "/logout", f.admin, nil)
			f.gw.set(func() { f.gw.accepted = map[string]string{} })
			return f.admin
		}, http.StatusFound},
		{"permission change", func(f *keptDataFixture) string {
			f.gw.set(func() { f.gw.denied = true })
			return f.admin
		}, http.StatusBadGateway},
		{"role change", func(f *keptDataFixture) string {
			teacher := sessionToken("TEACHER", "school-1", "ok")
			f.gw.set(func() { f.gw.accepted[teacher] = "school-1" })
			return teacher
		}, http.StatusNotFound},
		{"disabled account, next page", func(f *keptDataFixture) string {
			f.gw.set(func() { f.gw.accepted = map[string]string{} })
			return f.admin
		}, http.StatusBadGateway},
		{"disabled account, page after", func(f *keptDataFixture) string {
			f.gw.set(func() { f.gw.accepted = map[string]string{} })
			f.do(http.MethodGet, "/admin/students", f.admin, nil)
			return f.admin
		}, http.StatusFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newKeptDataFixture(t)
			token := tt.change(f)
			resp, body := f.do(http.MethodGet, "/admin/settings", token, nil)
			if resp.StatusCode != tt.status || strings.Contains(body, "KEPT-") {
				t.Errorf("status %d, want %d; record shown: %v", resp.StatusCode, tt.status, strings.Contains(body, "KEPT-"))
			}
		})
	}
}

func logoUpload(t *testing.T) (string, io.Reader) {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("logo", "new.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("\x89PNG\r\n\x1a\n0000000000000000"))
	_ = form.Close()
	return form.FormDataContentType(), &body
}

func TestSchoolRecord_EveryWriteShowsAtOnceToAnotherAdminOfThatSchoolOnly(t *testing.T) {
	w := newScriptedWeb(t)
	second, other := sessionToken("SCHOOL_ADMIN", "school-1", "second"), sessionToken("SCHOOL_ADMIN", "school-2", "x")
	w.gw.with(func() { w.gw.accepted[second], w.gw.accepted[other] = "school-1", "school-2" })
	w.get("/admin/settings", second)
	w.get("/admin/settings", other)
	expect := func(what string, want string, gone string) {
		t.Helper()
		if _, body := w.get("/admin/settings", second); !strings.Contains(body, want) || gone != "" && strings.Contains(body, gone) {
			t.Errorf("%s: the second admin does not see the change", what)
		}
		_, body := w.get("/admin/settings", other)
		if !strings.Contains(body, "KEPTNAME-school-2") || !strings.Contains(body, "KEPTLOGO-school-2") || strings.Contains(body, "school-1") {
			t.Errorf("%s: the other school's page changed", what)
		}
	}
	w.post(http.MethodPut, "/admin/settings", w.admin, url.Values{"section": {"profile"}, "name": {"Renamed School"}}, nil)
	expect("settings save", "Renamed School", "KEPTNAME-school-1")

	w.gw.with(func() { w.gw.schools["school-1"]["status"] = "PENDING" })
	contentType, upload := logoUpload(t)
	w.send(http.MethodPost, "/admin/settings/logo", w.admin, contentType, upload, nil)
	expect("logo upload", "NEW-LOGO.png", "KEPTLOGO-school-1")
	w.post(http.MethodDelete, "/admin/settings/logo", w.admin, url.Values{}, nil)
	expect("logo delete", "Renamed School", "NEW-LOGO.png")

	steps := []url.Values{
		{"name": {"Stepped School"}, "school_name": {"Stepped School"}, "email": {"a@example.test"}, "phone": {"012345678"}, "address": {"Street"}, "country": {"KH"}, "currency": {"USD"}, "timezone": {"Asia/Phnom_Penh"}, "default_language": {"en"}, "primary_color": {"#112233"}, "accent_color": {"#445566"}},
		{"year_name": {"2026"}, "start_date": {"2026-01-01"}, "end_date": {"2026-12-31"}, "term_name[]": {"T1"}, "term_start_date[]": {"2026-01-01"}, "term_end_date[]": {"2026-06-01"}},
		{"class_name": {"Grade 1"}, "grade_level": {"1"}, "section_name[]": {"A"}, "section_capacity[]": {"30"}},
		{"action": {"finish"}},
	}
	for i, form := range steps {
		step := i + 1
		path := fmt.Sprintf("/admin/onboarding/step/%d", step)
		form.Set("form_token", formtoken.Issue("user", fmt.Sprintf("onboarding.step.%d", step), "school-1"))
		w.gw.with(func() {
			if step == 4 {
				w.gw.schools["school-1"]["onboarding_step"] = 3
			}
		})
		resp, _ := w.post(http.MethodPost, path, w.admin, form, nil)
		want := step
		if step == 4 {
			want = 5
		}
		got := 0
		w.gw.with(func() { got, _ = w.gw.schools["school-1"]["onboarding_step"].(int) })
		if got != want && (step != 4 || got < 4) {
			t.Errorf("step %d: school is at step %d, status %d", step, got, resp.StatusCode)
		}
		// The second admin's wizard opens where the first one left it.
		_, body := w.get("/admin/onboarding", second)
		if step < 4 && !strings.Contains(body, fmt.Sprintf("/admin/onboarding/step/%d", step+1)) && !strings.Contains(body, fmt.Sprintf(`name="step" value="%d"`, step+1)) {
			t.Errorf("step %d: the second admin's wizard did not move on", step)
		}
		if step == 1 {
			expect("onboarding step 1", "Stepped School", "Renamed School")
		}
		_, body = w.get("/admin/onboarding", other)
		if strings.Contains(body, "Stepped") || !strings.Contains(body, "KEPTNAME-school-2") {
			t.Errorf("step %d: the other school's wizard changed", step)
		}
	}
}

// Each page asks for the record once, so a page costs one profile call at most and one record call.
func TestSchoolRecord_IsReadOncePerPage(t *testing.T) {
	w := newScriptedWeb(t)
	pages, total := 0, 0
	for _, call := range protectedRoutes(w.app) {
		role := roleOf(call.path)
		if role == "SUPER_ADMIN" {
			continue
		}
		token := sessionToken(role, "school-1", "reader")
		w.gw.with(func() { w.gw.accepted[token] = "school-1" })
		w.get("/", token)
		w.gw.with(func() { w.gw.calls = nil })
		w.post(call.method, call.path, token, filledForm(call.method, call.path), nil)
		all := w.gw.callsWith(func(gatewayCall) bool { return true })
		reads := w.gw.callsWith(func(c gatewayCall) bool { return c.method == http.MethodGet && c.path == "/api/v1/tenants/me" })
		if len(reads) > 1 {
			t.Errorf("%s %s reads the record %d times", call.method, call.path, len(reads))
		}
		if len(reads) > 0 && call.method == http.MethodGet {
			pages++
			total += len(all)
		}
	}
	t.Logf("%d pages read the record, %d gateway calls in all", pages, total)
	if pages < 19 {
		t.Errorf("only %d pages read the record", pages)
	}
}

// Pages of other roles show the school's public name, kept by subdomain: a save must drop it.
func TestPublicSchoolName_IsAskedAgainAfterASaveOrAnOnboardingStep(t *testing.T) {
	w := newScriptedWeb(t)
	teacher := sessionToken("TEACHER", "school-1", "teacher")
	w.gw.with(func() { w.gw.accepted[teacher] = "school-1"; w.gw.schools["school-1"]["subdomain"] = "alpha" })
	named := func(when string) string {
		t.Helper()
		_, body := w.get("/teacher", teacher)
		_, after, ok := strings.Cut(body, "PUBLIC-")
		if !ok {
			t.Fatalf("%s: the teacher page does not name the school", when)
		}
		name, _, _ := strings.Cut(after, "<")
		return strings.TrimSpace(name)
	}
	first := named("warm")
	if named("again") != first {
		t.Fatal("the name is not kept between pages, so this test proves nothing")
	}
	w.post(http.MethodPut, "/admin/settings", w.admin, url.Values{"section": {"profile"}, "name": {"Renamed School"}}, nil)
	saved := named("after a save")
	if saved == first {
		t.Error("a settings save left the old public name")
	}
	// Step 3 writes nothing to the settings, so only the step itself can drop the kept name.
	w.gw.with(func() {
		w.gw.schools["school-1"]["onboarding_step"] = 2
		w.gw.schools["school-1"]["status"] = "PENDING"
	})
	w.post(http.MethodPost, "/admin/onboarding/step/3", w.admin, url.Values{
		"form_token": {formtoken.Issue("user", "onboarding.step.3", "school-1")},
		"class_name": {"Grade 1"}, "grade_level": {"1"}, "section_name[]": {"A"}, "section_capacity[]": {"30"},
	}, nil)
	if named("after an onboarding step") == saved {
		t.Error("an onboarding step left the old public name")
	}
}
