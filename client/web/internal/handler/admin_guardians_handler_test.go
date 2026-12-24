package handler_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// guardianGatewayReply answers a gateway call with data in the success envelope.
func guardianGatewayReply(data string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"data":` + data + `}`))
	}
}

// newGuardiansGateway is the school gateway with student st1's guardians: Sok Chan, the primary
// mother with a parent login, and Vann Chan, the father without one; the sibling Bora Chan; and Kim
// Ly, a guardian of the school not linked to st1.
func newGuardiansGateway() *fakeSchoolGateway {
	return &fakeSchoolGateway{overrides: map[string]http.HandlerFunc{
		"GET /api/v1/students/st1/guardians": guardianGatewayReply(`[
			{"id":"g-sok","user_id":"kc-sok","first_name":"Sok","last_name":"Chan","relationship":"MOTHER","email":"sok@example.com","phone":"+855-12","is_primary":true},
			{"id":"g-vann","first_name":"Vann","last_name":"Chan","relationship":"FATHER","phone":"+855-13","is_primary":false}]`),
		"GET /api/v1/students/st1/siblings": guardianGatewayReply(`[{"id":"st2","admission_number":"ADM-778","first_name":"Bora","last_name":"Chan"}]`),
		"GET /api/v1/guardians": guardianGatewayReply(`[
			{"id":"g-sok","first_name":"Sok","last_name":"Chan"},
			{"id":"g-vann","first_name":"Vann","last_name":"Chan"},
			{"id":"g-kim","first_name":"Kim","last_name":"Ly","email":"kim@example.com"}]`),
		"POST /api/v1/guardians":                      guardianGatewayReply(`{"id":"g-new","first_name":"Mey","last_name":"Chan"}`),
		"POST /api/v1/students/st1/guardians":         guardianGatewayReply(`{"message":"ok"}`),
		"PUT /api/v1/guardians/g-vann":                guardianGatewayReply(`{"id":"g-vann"}`),
		"DELETE /api/v1/students/st1/guardians/g-sok": guardianGatewayReply(`{"message":"ok"}`),
	}}
}

func TestGuardiansPageListsGuardiansWithTheirLoginAndSiblings(t *testing.T) {
	resp, body := adminRequest(t, adminApp(t, newGuardiansGateway()), http.MethodGet, "/admin/students/st1/guardians?notice=unlinked", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	assertContains(t, body, "Guardians of Dara Chan", `data-testid="guardians-table"`,
		"Sok Chan", "Mother", "+855-12", "sok@example.com", "Primary",
		"Vann Chan", "Father", "+855-13",
		`data-login="yes"`, "Has a login", `data-login="no"`, "No login",
		`data-testid="siblings"`, "Bora Chan", "ADM-778", `href="/admin/students/st2"`,
		"Guardian unlinked.", "Make primary – Vann Chan")
	if strings.Contains(body, "Make primary – Sok Chan") {
		t.Error("the primary guardian is offered Make primary")
	}
	// Small screens show one card per guardian instead of the wide table, with the same actions.
	_, cards, found := strings.Cut(body, `data-testid="guardians-cards"`)
	if !found {
		t.Fatal("the page has no guardian cards for small screens")
	}
	cards, _, _ = strings.Cut(cards, "</ul>")
	assertContains(t, cards, `data-guardian-card="g-sok"`, "sok@example.com", `data-login="yes"`, "Unlink – Sok Chan",
		`data-guardian-card="g-vann"`, "+855-13", `data-login="no"`, "Edit – Vann Chan", "Make primary – Vann Chan")
	// Only the guardian not yet linked can be picked in the link dialog.
	if !strings.Contains(body, `<option value="g-kim">Kim Ly (kim@example.com)</option>`) {
		t.Error("the link dialog lacks the unlinked guardian")
	}
	if strings.Contains(body, `<option value="g-sok">`) || strings.Contains(body, `<option value="g-vann">`) {
		t.Error("the link dialog offers a guardian already linked")
	}
	// Unlinking the guardian with a login warns that the parent loses access.
	assertContains(t, body, "Sok Chan has a parent login. Unlinking ends their access to Dara Chan at once.")
	if strings.Contains(body, "Vann Chan has a parent login") {
		t.Error("the guardian without a login is said to have one")
	}
}

func TestGuardiansPageIgnoresAnUnknownNotice(t *testing.T) {
	_, body := adminRequest(t, adminApp(t, newGuardiansGateway()), http.MethodGet, "/admin/students/st1/guardians?notice=<script>", nil)
	if strings.Contains(body, "data-notice") || strings.Contains(body, "admin.guardians.notice") {
		t.Error("an unknown notice was shown")
	}
}

func TestStudentDetailLinksToItsGuardiansPage(t *testing.T) {
	_, body := adminRequest(t, adminApp(t, newGuardiansGateway()), http.MethodGet, "/admin/students/st1", nil)
	assertContains(t, body, `data-testid="manage-guardians"`, `href="/admin/students/st1/guardians"`, "Manage guardians")
}

func TestGuardiansPageEmptyAndUnavailable(t *testing.T) {
	t.Run("no guardian and no sibling", func(t *testing.T) {
		gateway := newGuardiansGateway()
		gateway.overrides["GET /api/v1/students/st1/guardians"] = guardianGatewayReply(`[]`)
		gateway.overrides["GET /api/v1/students/st1/siblings"] = guardianGatewayReply(`[]`)
		_, body := adminRequest(t, adminApp(t, gateway), http.MethodGet, "/admin/students/st1/guardians", nil)
		assertContains(t, body, "No guardian is linked to this pupil yet.", "No other pupil shares a guardian with this pupil.")
	})
	t.Run("every guardian is already linked", func(t *testing.T) {
		gateway := newGuardiansGateway()
		gateway.overrides["GET /api/v1/guardians"] = guardianGatewayReply(`[{"id":"g-sok"},{"id":"g-vann"}]`)
		_, body := adminRequest(t, adminApp(t, gateway), http.MethodGet, "/admin/students/st1/guardians", nil)
		assertContains(t, body, "Every guardian of your school is already linked to this pupil.")
	})
	t.Run("failed reads say unavailable, not empty", func(t *testing.T) {
		gateway := newGuardiansGateway()
		gateway.overrides["GET /api/v1/students/st1/guardians"] = rejectWith(http.StatusInternalServerError, "boom")
		gateway.overrides["GET /api/v1/students/st1/siblings"] = rejectWith(http.StatusInternalServerError, "boom")
		resp, body := adminRequest(t, adminApp(t, gateway), http.MethodGet, "/admin/students/st1/guardians", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		if strings.Contains(body, "No guardian is linked") || strings.Contains(body, "No other pupil") {
			t.Error("a failed read was shown as an empty list")
		}
		// The guardians list, the siblings list and the link dialog each say so.
		if got := strings.Count(body, "couldn&#39;t be loaded right now"); got != 3 {
			t.Errorf("%d unavailable notices, want 3", got)
		}
		if strings.Contains(body, `<option value="g-kim">`) {
			t.Error("guardians to link were offered without knowing who is linked")
		}
	})
}

func TestGuardiansPageOfAnotherSchoolsStudentIsNotFound(t *testing.T) {
	gateway := newGuardiansGateway()
	gateway.overrides["GET /api/v1/students/other"] = rejectWith(http.StatusNotFound, "student not found")
	resp, body := adminRequest(t, adminApp(t, gateway), http.MethodGet, "/admin/students/other/guardians", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
	assertContains(t, body, "part of your school")
	if gateway.called("GET /api/v1/students/other/guardians") {
		t.Error("the guardians of another school's student were asked for")
	}
}

func TestGuardianWritesSendWhatTheFormHolds(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		form     url.Values
		notice   string
		wantSent map[string]string // gateway call -> JSON body it must carry
	}{
		{
			name: "add a new guardian as primary", path: "/admin/students/st1/guardians", notice: "added",
			form: url.Values{"first_name": {" Mey "}, "last_name": {"Chan"}, "relationship": {"GRANDPARENT"}, "email": {"mey@example.com"}, "is_primary": {"true"}},
			wantSent: map[string]string{
				"POST /api/v1/guardians":              `{"first_name":"Mey","last_name":"Chan","relationship":"GRANDPARENT","email":"mey@example.com","emergency_contact":false}`,
				"POST /api/v1/students/st1/guardians": `{"guardian_id":"g-new","relationship":"GRANDPARENT","is_primary":true}`,
			},
		},
		{
			name: "link an existing guardian", path: "/admin/students/st1/guardians/link", notice: "linked",
			form:     url.Values{"guardian_id": {"g-kim"}, "relationship": {"LEGAL_GUARDIAN"}},
			wantSent: map[string]string{"POST /api/v1/students/st1/guardians": `{"guardian_id":"g-kim","relationship":"LEGAL_GUARDIAN","is_primary":false}`},
		},
		{
			name: "edit keeps the saved primary flag", path: "/admin/students/st1/guardians/g-vann", notice: "saved",
			form: url.Values{"first_name": {"Vann"}, "last_name": {"Chan"}, "relationship": {"OTHER"}, "phone": {"+855-99"}, "emergency_contact": {"true"}, "is_primary": {"true"}},
			wantSent: map[string]string{
				"PUT /api/v1/guardians/g-vann":        `{"first_name":"Vann","last_name":"Chan","relationship":"OTHER","phone":"+855-99","emergency_contact":true}`,
				"POST /api/v1/students/st1/guardians": `{"guardian_id":"g-vann","relationship":"OTHER","is_primary":false}`,
			},
		},
		{
			name: "make primary keeps the saved relationship", path: "/admin/students/st1/guardians/g-vann/primary", notice: "primary",
			form:     url.Values{"relationship": {"MOTHER"}},
			wantSent: map[string]string{"POST /api/v1/students/st1/guardians": `{"guardian_id":"g-vann","relationship":"FATHER","is_primary":true}`},
		},
		{
			name: "unlink", path: "/admin/students/st1/guardians/g-sok/unlink", notice: "unlinked",
			form:     url.Values{},
			wantSent: map[string]string{"DELETE /api/v1/students/st1/guardians/g-sok": ""},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newGuardiansGateway()
			resp, body := adminRequest(t, adminApp(t, gateway), http.MethodPost, tt.path, tt.form)
			if want := "/admin/students/st1/guardians?notice=" + tt.notice; resp.Header.Get("HX-Redirect") != want {
				t.Fatalf("HX-Redirect = %q, want %q (body %s)", resp.Header.Get("HX-Redirect"), want, body)
			}
			for call, want := range tt.wantSent {
				if !gateway.called(call) {
					t.Fatalf("%s was not sent", call)
				}
				if want == "" {
					continue
				}
				if got := strings.TrimSpace(gateway.body(call)); !sameJSON(t, got, want) {
					t.Errorf("%s body = %s, want %s", call, got, want)
				}
			}
		})
	}
}

func TestGuardianWritesShowTheirRefusalInTheDialog(t *testing.T) {
	tests := []struct {
		name      string
		path      string
		form      url.Values
		override  map[string]http.HandlerFunc
		wantText  string
		notCalled []string
	}{
		{name: "a new guardian without a last name", path: "/admin/students/st1/guardians", form: url.Values{"first_name": {"Mey"}},
			wantText: "First and last name are required.", notCalled: []string{"POST /api/v1/guardians"}},
		{name: "a link without a guardian", path: "/admin/students/st1/guardians/link", form: url.Values{"relationship": {"MOTHER"}},
			wantText: "Choose a guardian to link.", notCalled: []string{"POST /api/v1/students/st1/guardians"}},
		{name: "an edit of a guardian no longer linked", path: "/admin/students/st1/guardians/g-gone", form: url.Values{"first_name": {"A"}, "last_name": {"B"}},
			wantText: "no longer linked to the pupil", notCalled: []string{"PUT /api/v1/guardians/g-gone"}},
		{name: "an unlink the backend no longer finds", path: "/admin/students/st1/guardians/g-gone/unlink", form: url.Values{},
			override: map[string]http.HandlerFunc{"DELETE /api/v1/students/st1/guardians/g-gone": rejectWith(http.StatusNotFound, "guardian profile not found")},
			wantText: "no longer linked to the pupil"},
		{name: "a gateway failure", path: "/admin/students/st1/guardians/link", form: url.Values{"guardian_id": {"g-kim"}},
			override: map[string]http.HandlerFunc{"POST /api/v1/students/st1/guardians": rejectWith(http.StatusInternalServerError, "pq: secret detail")},
			wantText: "couldn"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newGuardiansGateway()
			for key, handler := range tt.override {
				gateway.overrides[key] = handler
			}
			resp, body := adminRequest(t, adminApp(t, gateway), http.MethodPost, tt.path, tt.form)
			if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Redirect") != "" {
				t.Fatalf("status = %d, redirect %q; want the form error", resp.StatusCode, resp.Header.Get("HX-Redirect"))
			}
			assertContains(t, body, `role="alert"`, tt.wantText)
			if strings.Contains(body, "pq: secret detail") {
				t.Error("the backend's internal error reached the page")
			}
			for _, call := range tt.notCalled {
				if gateway.called(call) {
					t.Errorf("%s was sent", call)
				}
			}
		})
	}
}

func TestGuardianPagesAndWritesAreNotFoundForOtherRoles(t *testing.T) {
	gateway := newGuardiansGateway()
	app := adminApp(t, gateway)
	for _, role := range []string{"teacher", "parent", "student"} {
		for _, call := range []struct{ method, path string }{
			{http.MethodGet, "/admin/students/st1/guardians"},
			{http.MethodPost, "/admin/students/st1/guardians/g-sok/unlink"},
			{http.MethodPost, "/admin/students/st1/guardians/g-vann"},
		} {
			req := httptest.NewRequest(call.method, call.path, strings.NewReader("first_name=A&last_name=B"))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT(role, "u", "U")})
			resp, err := app.Test(req, 5000)
			if err != nil || resp.StatusCode != http.StatusNotFound {
				t.Errorf("%s %s %s: status = %v, err = %v, want 404", role, call.method, call.path, resp.StatusCode, err)
			}
		}
	}
	for _, write := range []string{"DELETE /api/v1/students/st1/guardians/g-sok", "PUT /api/v1/guardians/g-vann", "GET /api/v1/students/st1/guardians"} {
		if gateway.called(write) {
			t.Errorf("another role reached the gateway: %s", write)
		}
	}
}

func TestGuardiansPageIsKhmerForAKhmerUser(t *testing.T) {
	app := adminApp(t, newGuardiansGateway())
	req := httptest.NewRequest(http.MethodGet, "/admin/students/st1/guardians", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("school_admin", "riverside.admin", "Riverside Admin", "Riverside Academy")})
	req.AddCookie(&http.Cookie{Name: "skool_lang", Value: "km"})
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, readErr := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if readErr != nil {
			break
		}
	}
	assertContains(t, sb.String(), "អាណាព្យាបាលរបស់ Dara Chan", "មានគណនីចូល", "គ្មានគណនីចូល", "ម្តាយ")
}

// sameJSON says two JSON documents hold the same values, whatever their key order.
func sameJSON(t *testing.T, got string, want string) bool {
	t.Helper()
	var a, b any
	if err := json.Unmarshal([]byte(got), &a); err != nil {
		return false
	}
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		t.Fatalf("bad wanted JSON %s: %v", want, err)
	}
	ga, _ := json.Marshal(a)
	gb, _ := json.Marshal(b)
	return string(ga) == string(gb)
}
