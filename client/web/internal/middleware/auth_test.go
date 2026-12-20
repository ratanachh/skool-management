package middleware_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

// zitadelToken is shaped like a live Zitadel access token: a numeric sub, a role assertion, and
// no name, username, email or tenant claims.
func zitadelToken() string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	payload, _ := json.Marshal(map[string]any{
		"sub": "397233649008771080",
		"exp": 4102444800,
		"iat": 1700000000,
		"urn:zitadel:iam:org:project:roles": map[string]any{
			"SCHOOL_ADMIN": map[string]string{"397233381177360392": "zitadel.localhost"},
		},
	})
	return fmt.Sprintf("%s.%s.sig", header, base64.RawURLEncoding.EncodeToString(payload))
}

type refresherOnly struct{}

func (refresherOnly) RefreshToken(context.Context, string) (*domain.AuthResponse, error) {
	return nil, errors.New("not used")
}

type refresherWithProfile struct {
	refresherOnly
	profile *domain.UserAccount
	err     error
}

func (r refresherWithProfile) FetchProfile(context.Context, string) (*domain.UserAccount, error) {
	return r.profile, r.err
}

// tokenWithSchoolName is a Zitadel-shaped token that also claims a school name, which no real
// token carries and which must never name the installed app.
func tokenWithSchoolName(name string) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	payload, _ := json.Marshal(map[string]any{
		"sub":         "397233649008771080",
		"exp":         4102444800,
		"iat":         1700000000,
		"school_name": name,
		"urn:zitadel:iam:org:project:roles": map[string]any{
			"SCHOOL_ADMIN": map[string]string{"397233381177360392": "zitadel.localhost"},
		},
	})
	return fmt.Sprintf("%s.%s.sig", header, base64.RawURLEncoding.EncodeToString(payload))
}

type refresherWithTenant struct {
	refresherWithProfile
	tenants   map[string]*domain.TenantData
	lookupErr error
}

func (r refresherWithTenant) LookupTenant(_ context.Context, subdomain string) (*domain.TenantData, error) {
	if r.lookupErr != nil {
		return nil, r.lookupErr
	}
	return r.tenants[subdomain], nil
}

func TestRequireAuth_AppTitleComesFromTheVerifiedSchool(t *testing.T) {
	greenwoodProfile := &domain.UserAccount{Username: "greenwood.admin", Subdomain: "greenwood"}
	tenants := map[string]*domain.TenantData{
		"greenwood": {Subdomain: "greenwood", SchoolName: "Greenwood International School"},
	}
	tests := []struct {
		name           string
		refresher      middleware.TokenRefresher
		token          string
		wantShortName  string
		wantSchoolName string
	}{
		{name: "the school looked up for the accepted profile names the app",
			refresher: refresherWithTenant{refresherWithProfile: refresherWithProfile{profile: greenwoodProfile}, tenants: tenants},
			token:     zitadelToken(), wantShortName: "Greenwood", wantSchoolName: "Greenwood International School"},
		{name: "the looked-up school wins over a school name in the token",
			refresher: refresherWithTenant{refresherWithProfile: refresherWithProfile{profile: greenwoodProfile}, tenants: tenants},
			token:     tokenWithSchoolName("Oakridge STEM Academy"), wantShortName: "Greenwood", wantSchoolName: "Greenwood International School"},
		{name: "a school name only in the token never names the app",
			refresher: refresherWithProfile{profile: greenwoodProfile},
			token:     tokenWithSchoolName("Oakridge STEM Academy"), wantShortName: "", wantSchoolName: "Oakridge STEM Academy"},
		{name: "a failed lookup leaves the app unnamed",
			refresher: refresherWithTenant{refresherWithProfile: refresherWithProfile{profile: greenwoodProfile}, lookupErr: errors.New("gateway down")},
			token:     zitadelToken(), wantShortName: "", wantSchoolName: ""},
		{name: "a profile without a school leaves the app unnamed",
			refresher: refresherWithTenant{refresherWithProfile: refresherWithProfile{profile: &domain.UserAccount{Username: "platform.admin"}}, tenants: tenants},
			token:     zitadelToken(), wantShortName: "", wantSchoolName: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			app.Get("/", middleware.RequireAuth(tt.refresher), func(c *fiber.Ctx) error {
				return c.JSON(fiber.Map{
					"shortName":  i18n.AppShortNameFromContext(c.UserContext()),
					"schoolName": c.Locals("schoolName"),
				})
			})
			req := httptest.NewRequest("GET", "/", nil)
			req.Header.Set("Cookie", "access_token="+tt.token)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			var got map[string]any
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatalf("status %d, body %s", resp.StatusCode, body)
			}
			if got["shortName"] != tt.wantShortName {
				t.Errorf("app short name = %v, want %q", got["shortName"], tt.wantShortName)
			}
			if got["schoolName"] != tt.wantSchoolName {
				t.Errorf("school name = %v, want %q", got["schoolName"], tt.wantSchoolName)
			}
		})
	}
}

func TestRequireAuth_DisplayIdentity(t *testing.T) {
	robert := &domain.UserAccount{
		Username: "greenwood.admin", FullName: "Robert Greenwood", Email: "principal@greenwood.edu",
		Role: "STUDENT", TenantID: "tenant-greenwood-uuid-001", Subdomain: "greenwood",
	}
	tests := []struct {
		name          string
		refresher     middleware.TokenRefresher
		wantFullName  string
		wantUsername  string
		wantSubdomain string
	}{
		{name: "profile supplies name and school", refresher: refresherWithProfile{profile: robert},
			wantFullName: "Robert Greenwood", wantUsername: "greenwood.admin", wantSubdomain: "greenwood"},
		{name: "profile without a full name falls back to the username", refresher: refresherWithProfile{profile: &domain.UserAccount{Username: "greenwood.admin"}},
			wantFullName: "greenwood.admin", wantUsername: "greenwood.admin"},
		{name: "refresher without profile support keeps the token's values", refresher: refresherOnly{},
			wantFullName: "397233649008771080", wantUsername: "397233649008771080"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			app.Get("/", middleware.RequireAuth(tt.refresher), func(c *fiber.Ctx) error {
				return c.JSON(fiber.Map{
					"fullName":  c.Locals("fullName"),
					"username":  c.Locals("username"),
					"subdomain": c.Locals("tenantSubdomain"),
					"role":      c.Locals("role"),
				})
			})
			req := httptest.NewRequest("GET", "/", nil)
			req.Header.Set("Cookie", "access_token="+zitadelToken())
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			var got map[string]any
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatalf("status %d, body %s", resp.StatusCode, body)
			}
			if got["fullName"] != tt.wantFullName || got["username"] != tt.wantUsername {
				t.Errorf("fullName=%v username=%v, want %q/%q", got["fullName"], got["username"], tt.wantFullName, tt.wantUsername)
			}
			if tt.wantSubdomain != "" && got["subdomain"] != tt.wantSubdomain {
				t.Errorf("subdomain = %v, want %q", got["subdomain"], tt.wantSubdomain)
			}
			if got["role"] != "admin" {
				t.Errorf("role = %v; the role must come from the token, not the profile", got["role"])
			}
		})
	}
}

// forgedToken is an HS256 token with a junk signature, which the web server can't check: only the
// gateway can tell that it is forged.
func forgedToken() string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload, _ := json.Marshal(map[string]any{
		"sub": "forged-user", "exp": 4102444800, "iat": 1700000000,
		"name": "Forged Admin", "preferred_username": "forged.admin", "email": "forged@example.com",
		"school_name": "Forged School", "tenant_subdomain": "forged",
		"urn:zitadel:iam:org:project:roles": map[string]any{
			"SCHOOL_ADMIN": map[string]string{"397233381177360392": "zitadel.localhost"},
		},
	})
	return fmt.Sprintf("%s.%s.junk-signature", header, base64.RawURLEncoding.EncodeToString(payload))
}

// A session the gateway could not verify, because it is down or failed, is never shown: no page
// runs and nothing from the token is sent. The answer is the neutral service-unavailable page in the
// user's language, never the PWA's lost-connection text: the server is down, not the user's internet.
// The cookies stay, so the page works again later.
func TestRequireAuth_AnUnverifiedSessionIsNeverShown(t *testing.T) {
	tests := []struct {
		name      string
		refresher middleware.TokenRefresher
	}{
		{name: "gateway unreachable", refresher: refresherWithProfile{err: errors.New("dial tcp 10.0.0.7:8080: connect: connection refused")}},
		{name: "gateway timeout", refresher: refresherWithProfile{err: context.DeadlineExceeded}},
		{name: "gateway failure", refresher: refresherWithProfile{err: gatewayStatus(http.StatusInternalServerError)}},
		{name: "gateway forbids", refresher: refresherWithProfile{err: gatewayStatus(http.StatusForbidden)}},
		{name: "no profile and no error", refresher: refresherWithProfile{}},
		{name: "a profile with an error", refresher: refresherWithProfile{profile: &domain.UserAccount{Username: "x"}, err: errors.New("fault")}},
	}
	for _, tt := range tests {
		for _, c := range []struct {
			htmx bool
			lang string
		}{{false, "en"}, {true, "en"}, {false, "km"}, {true, "km"}} {
			htmx, lang := c.htmx, c.lang
			t.Run(fmt.Sprintf("%s, htmx %v, %s", tt.name, htmx, lang), func(t *testing.T) {
				reached := false
				app := fiber.New()
				app.Get("/admin/", middleware.RequireAuth(tt.refresher), func(c *fiber.Ctx) error {
					reached = true
					return c.SendString(fmt.Sprint(c.Locals("fullName")))
				})
				req := httptest.NewRequest(http.MethodGet, "/admin/", nil)
				req.AddCookie(&http.Cookie{Name: "access_token", Value: forgedToken()})
				req.AddCookie(&http.Cookie{Name: "refresh_token", Value: "r"})
				req.AddCookie(&http.Cookie{Name: "skool_lang", Value: lang})
				if htmx {
					req.Header.Set("HX-Request", "true")
				}
				resp, err := app.Test(req)
				if err != nil {
					t.Fatal(err)
				}
				body, _ := io.ReadAll(resp.Body)
				if reached {
					t.Fatal("the page ran for an unverified session")
				}
				if resp.StatusCode != http.StatusServiceUnavailable {
					t.Errorf("status = %d, want 503", resp.StatusCode)
				}
				for _, claim := range []string{"Forged", "forged", "10.0.0.7"} {
					if strings.Contains(string(body), claim) {
						t.Errorf("the answer shows %q", claim)
					}
				}
				for _, key := range []string{"error.serviceUnavailable", "error.serviceUnavailableDesc"} {
					if want := i18n.T(lang, key); !strings.Contains(string(body), want) {
						t.Errorf("the answer lacks %s %q", key, want)
					}
				}
				for _, key := range []string{"pwa.offline.title", "pwa.offline.message"} {
					if offline := i18n.T(lang, key); strings.Contains(string(body), offline) {
						t.Errorf("the answer blames the user's connection with %s %q", key, offline)
					}
				}
				if got := resp.Header.Get("Cache-Control"); got != "no-store" {
					t.Errorf("Cache-Control = %q, want no-store", got)
				}
				if cookies := resp.Header.Values("Set-Cookie"); len(cookies) != 0 {
					t.Errorf("cookies changed: %v", cookies)
				}
			})
		}
	}
}

func TestRequireRole_UnauthorizedReturnsNotFound(t *testing.T) {
	app := fiber.New()
	app.Get("/admin-only", func(c *fiber.Ctx) error {
		c.Locals("role", "student")
		return c.Next()
	}, middleware.RequireRole("admin", "school_admin"), func(c *fiber.Ctx) error {
		return c.SendString("secret admin page")
	})

	app.Get("/teacher-only", func(c *fiber.Ctx) error {
		c.Locals("role", "teacher")
		return c.Next()
	}, middleware.RequireRole("teacher"), func(c *fiber.Ctx) error {
		return c.SendString("teacher page")
	})

	t.Run("authorized role succeeds", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/teacher-only", nil)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != fiber.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
		body, _ := io.ReadAll(resp.Body)
		if string(body) != "teacher page" {
			t.Fatalf("expected 'teacher page', got %q", string(body))
		}
	})

	t.Run("unauthorized role returns 404 HTML", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/admin-only", nil)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != fiber.StatusNotFound {
			t.Fatalf("expected 404 StatusNotFound, got %d", resp.StatusCode)
		}
		body, _ := io.ReadAll(resp.Body)
		if !strings.Contains(string(body), "Page Not Found") {
			t.Fatalf("expected 'Page Not Found' in HTML body, got %s", string(body))
		}
	})

	t.Run("unauthorized role with JSON accept returns 404 JSON", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/admin-only", nil)
		req.Header.Set("Accept", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != fiber.StatusNotFound {
			t.Fatalf("expected 404 StatusNotFound, got %d", resp.StatusCode)
		}
		var got map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if got["error"] != "Page Not Found" {
			t.Fatalf("expected error='Page Not Found', got %v", got)
		}
	})
}

// fetcherFunc is a refresher that also asks the gateway for the profile.
type fetcherFunc struct {
	refresherOnly
	fetch func() (*domain.UserAccount, error)
}

func (f fetcherFunc) FetchProfile(context.Context, string) (*domain.UserAccount, error) {
	return f.fetch()
}

type gatewayStatus int

func (s gatewayStatus) Error() string   { return "gateway answered" }
func (s gatewayStatus) StatusCode() int { return int(s) }

// A large form is read only for a session the gateway accepted, before anything in its group runs.
func TestRequireAuth_LargeFormsNeedAnAcceptedSession(t *testing.T) {
	answer := func(profile *domain.UserAccount, err error) middleware.TokenRefresher {
		return fetcherFunc{fetch: func() (*domain.UserAccount, error) { return profile, err }}
	}
	refreshers := map[string][]middleware.TokenRefresher{
		"accepted":               {answer(&domain.UserAccount{}, nil)},
		"403":                    {answer(nil, gatewayStatus(403))},
		"413":                    {answer(nil, gatewayStatus(413))},
		"431":                    {answer(nil, gatewayStatus(431))},
		"500":                    {answer(nil, gatewayStatus(500))},
		"503":                    {answer(nil, gatewayStatus(503))},
		"timeout":                {answer(nil, context.DeadlineExceeded)},
		"no profile":             {answer(nil, nil)},
		"a profile and an error": {answer(&domain.UserAccount{}, errors.New("fault"))},
		"does not ask":           {refresherOnly{}},
		"no refresher":           nil,
		"nil refresher":          {nil},
	}
	const form = "application/x-www-form-urlencoded"
	for name, refresher := range refreshers {
		reached, inGroup := false, false
		app := fiber.New(fiber.Config{DisablePreParseMultipartForm: true})
		app.Post("/*", middleware.RequireAuth(refresher...), func(c *fiber.Ctx) error { inGroup = true; return c.Next() }, func(c *fiber.Ctx) error { reached = true; return nil })
		for _, tt := range []struct {
			what        string
			contentType string
			body        string
			large       bool
		}{
			{"no body", form, "", false},
			{"8 KB", form, strings.Repeat("text="+strings.Repeat("a", 251)+"&", 31) + "text=" + strings.Repeat("a", 220), false},
			{"over 8 KB", form, strings.Repeat("text="+strings.Repeat("a", 251)+"&", 31) + "text=" + strings.Repeat("a", 221), true},
			{"longest field", form, "text=" + strings.Repeat("a", 320), false},
			{"a longer field", form, "text=" + strings.Repeat("a", 321), true},
			{"a longer second field", form, "text=a&text=" + strings.Repeat("a", 321), true},
			{"a longer password", form, "password=" + strings.Repeat("a", 1025), true},
			{"a longer name", form, strings.Repeat("a", 65), true},
			{"a longer field in the query", form, "?text=" + strings.Repeat("a", 321), true},
			{"many pairs in the query", form, "?" + strings.Repeat("&", 100), true},
			{"100 fields", form, strings.Repeat("a&", 99) + "a", false},
			{"101 fields", form, strings.Repeat("a&", 100) + "a", true},
			{"multipart", "multipart/form-data; boundary=x", "--x--", true},
			{"multipart, case", "Multipart/Form-Data; boundary=x", "--x--", true},
		} {
			reached, inGroup = false, false
			body, query := tt.body, ""
			if strings.HasPrefix(body, "?") {
				body, query = "", body
			}
			req := httptest.NewRequest(http.MethodPost, "/admin/x"+query, strings.NewReader(body))
			req.Header.Set("Content-Type", tt.contentType)
			req.AddCookie(&http.Cookie{Name: "access_token", Value: tokenOf("SCHOOL_ADMIN")})
			resp, err := app.Test(req, 5000)
			if err != nil {
				t.Fatal(err)
			}
			// A session the gateway was asked about and did not accept reaches nothing.
			asked := name != "does not ask" && name != "no refresher" && name != "nil refresher"
			want := name == "accepted" || (!asked && !tt.large)
			if reached != want || inGroup != want || (!want && tt.large && !asked) != (resp.StatusCode == http.StatusRequestEntityTooLarge) {
				t.Errorf("%s, %s: %d, reached %v, in the group %v, want %v", name, tt.what, resp.StatusCode, reached, inGroup, want)
			}
		}
	}
}
