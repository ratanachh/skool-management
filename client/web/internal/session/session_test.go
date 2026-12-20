package session_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/session"
)

func makeTestJWT(claims map[string]any) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payloadBytes, _ := json.Marshal(claims)
	payload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig := base64.RawURLEncoding.EncodeToString([]byte("test-sig"))
	return fmt.Sprintf("%s.%s.%s", header, payload, sig)
}

func TestParseToken_HappyPath(t *testing.T) {
	jwt := makeTestJWT(map[string]any{
		"sub":                "usr-999",
		"preferred_username": "eleanor.admin",
		"name":               "Eleanor Vance",
		"email":              "eleanor@hillhouse.edu",
		"roles":              []string{"SCHOOL_ADMIN"},
		"tenant_id":          "tenant-100",
		"tenant_subdomain":   "hillhouse",
		"school_name":        "Hill House Academy",
	})

	sess, err := session.ParseToken(jwt)
	if err != nil {
		t.Fatalf("unexpected error parsing token: %v", err)
	}

	if sess.UserID != "usr-999" {
		t.Errorf("expected UserID usr-999, got %s", sess.UserID)
	}
	if sess.Username != "eleanor.admin" {
		t.Errorf("expected Username eleanor.admin, got %s", sess.Username)
	}
	if sess.FullName != "Eleanor Vance" {
		t.Errorf("expected FullName Eleanor Vance, got %s", sess.FullName)
	}
	if sess.Role != "admin" {
		t.Errorf("expected Role admin, got %s", sess.Role)
	}
	if sess.TenantSubdomain != "hillhouse" {
		t.Errorf("expected TenantSubdomain hillhouse, got %s", sess.TenantSubdomain)
	}
	if sess.SchoolName != "Hill House Academy" {
		t.Errorf("expected SchoolName Hill House Academy, got %s", sess.SchoolName)
	}
}

func TestParseToken_GivenAndFamilyNameFallback(t *testing.T) {
	jwt := makeTestJWT(map[string]any{
		"sub":              "usr-888",
		"given_name":       "Marcus",
		"family_name":      "Aurelius",
		"tenant_subdomain": "rome-academy",
		"school_name":      "Rome Academy",
		"realm_access": map[string]any{
			"roles": []string{"TEACHER"},
		},
	})

	sess, err := session.ParseToken(jwt)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if sess.FullName != "Marcus Aurelius" {
		t.Errorf("expected FullName Marcus Aurelius, got %s", sess.FullName)
	}
	if sess.Role != "teacher" {
		t.Errorf("expected Role teacher, got %s", sess.Role)
	}
	if sess.SchoolName != "Rome Academy" {
		t.Errorf("expected SchoolName Rome Academy, got %s", sess.SchoolName)
	}
}

func TestParseToken_MalformedToken(t *testing.T) {
	tests := []struct {
		name  string
		token string
	}{
		{"Empty string", ""},
		{"Single segment", "only-one-segment"},
		{"Invalid base64", "header.!!!invalid-base64!!!.sig"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := session.ParseToken(tt.token)
			if err == nil {
				t.Errorf("expected error for malformed token %q, got nil", tt.token)
			}
		})
	}
}

func TestFromContext_PrioritizesTokenOverCookies(t *testing.T) {
	jwt := makeTestJWT(map[string]any{
		"sub":                "usr-token-123",
		"preferred_username": "token_admin",
		"name":               "Token Admin Name",
		"role":               "SCHOOL_ADMIN",
		"tenant_subdomain":   "token-school",
		"school_name":        "Token School International",
	})

	app := fiber.New()
	var extracted *session.UserSession

	app.Get("/test", func(c *fiber.Ctx) error {
		extracted = session.FromContext(c)
		return c.SendStatus(fiber.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: jwt})
	req.AddCookie(&http.Cookie{Name: "user_name", Value: "cookie_user"})
	req.AddCookie(&http.Cookie{Name: "user_full_name", Value: "Cookie Full Name"})
	req.AddCookie(&http.Cookie{Name: "user_role", Value: "student"})

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	if extracted.FullName != "Token Admin Name" {
		t.Errorf("expected FullName 'Token Admin Name' from token, got %q", extracted.FullName)
	}
	if extracted.Username != "token_admin" {
		t.Errorf("expected Username 'token_admin' from token, got %q", extracted.Username)
	}
	if extracted.Role != "admin" {
		t.Errorf("expected Role 'admin' from token, got %q", extracted.Role)
	}
	if extracted.SchoolName != "Token School International" {
		t.Errorf("expected SchoolName 'Token School International', got %q", extracted.SchoolName)
	}
}

func TestFromContext_ReturnsNilWhenTokenAbsentOrInvalid(t *testing.T) {
	app := fiber.New()
	var extracted *session.UserSession

	app.Get("/test", func(c *fiber.Ctx) error {
		extracted = session.FromContext(c)
		return c.SendStatus(fiber.StatusOK)
	})

	// 1. Without token, even if plaintext cookies are provided (attacker tampering)
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.AddCookie(&http.Cookie{Name: "user_name", Value: "tampered_user"})
	req.AddCookie(&http.Cookie{Name: "user_role", Value: "superadmin"})

	_, _ = app.Test(req)
	if extracted != nil {
		t.Errorf("expected FromContext to return nil when access_token is missing, got %+v", extracted)
	}

	// 2. With invalid token
	reqInvalid := httptest.NewRequest(http.MethodGet, "/test", nil)
	reqInvalid.AddCookie(&http.Cookie{Name: "access_token", Value: "invalid.jwt.token"})
	_, _ = app.Test(reqInvalid)
	if extracted != nil {
		t.Errorf("expected FromContext to return nil for invalid token, got %+v", extracted)
	}
}

func TestFromContext_IgnoresPlaintextTenantCookie(t *testing.T) {
	jwt := makeTestJWT(map[string]any{
		"sub":                "usr-tenantless",
		"preferred_username": "jane",
		"role":               "TEACHER",
	})

	app := fiber.New()
	var extracted *session.UserSession

	app.Get("/test", func(c *fiber.Ctx) error {
		extracted = session.FromContext(c)
		return c.SendStatus(fiber.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: jwt})
	req.AddCookie(&http.Cookie{Name: "tenant_subdomain", Value: "oakridge"})

	_, _ = app.Test(req)

	if extracted == nil {
		t.Fatalf("expected valid session, got nil")
	}
	if extracted.TenantSubdomain != "" {
		t.Errorf("expected empty TenantSubdomain from cookie, got %q", extracted.TenantSubdomain)
	}
	if extracted.SchoolName != "" {
		t.Errorf("expected empty SchoolName from cookie, got %q", extracted.SchoolName)
	}
}

func TestFormatSchoolName(t *testing.T) {
	tests := []struct {
		subdomain string
		expected  string
	}{
		{"greenwood", "Greenwood"},
		{"oakridge", "Oakridge"},
		{"springfield", "Springfield"},
		{"admin", "Skool Cloud"},
		{"global", "Skool Cloud"},
		{"st-jude", "St Jude"},
		{"royal-high", "Royal High"},
	}

	for _, tt := range tests {
		t.Run(tt.subdomain, func(t *testing.T) {
			res := session.FormatSchoolName(tt.subdomain)
			if res != tt.expected {
				t.Errorf("for subdomain %q expected %q, got %q", tt.subdomain, tt.expected, res)
			}
		})
	}
}

func TestUserSession_NeedsRefresh(t *testing.T) {
	tests := []struct {
		name     string
		session  *session.UserSession
		nowUnix  int64
		expected bool
	}{
		{
			name:     "Nil session",
			session:  nil,
			nowUnix:  1000,
			expected: false,
		},
		{
			name: "Zero ExpiresAt",
			session: &session.UserSession{
				ExpiresAt: 0,
			},
			nowUnix:  1000,
			expected: false,
		},
		{
			name: "Expired token (now >= exp)",
			session: &session.UserSession{
				IssuedAt:  1000,
				ExpiresAt: 2000,
			},
			nowUnix:  2000,
			expected: true,
		},
		{
			name: "Way expired token (now > exp)",
			session: &session.UserSession{
				IssuedAt:  1000,
				ExpiresAt: 2000,
			},
			nowUnix:  2500,
			expected: true,
		},
		{
			name: "Fresh token (< 80% elapsed, e.g. 50%)",
			session: &session.UserSession{
				IssuedAt:  1000,
				ExpiresAt: 2000, // duration 1000s
			},
			nowUnix:  1500, // elapsed 500s (50%)
			expected: false,
		},
		{
			name: "Token at 79% elapsed",
			session: &session.UserSession{
				IssuedAt:  1000,
				ExpiresAt: 2000, // duration 1000s
			},
			nowUnix:  1790, // elapsed 790s (79%)
			expected: false,
		},
		{
			name: "Token at exactly 80% elapsed",
			session: &session.UserSession{
				IssuedAt:  1000,
				ExpiresAt: 2000, // duration 1000s
			},
			nowUnix:  1800, // elapsed 800s (80%)
			expected: true,
		},
		{
			name: "Token at 85% elapsed",
			session: &session.UserSession{
				IssuedAt:  1000,
				ExpiresAt: 2000, // duration 1000s
			},
			nowUnix:  1850, // elapsed 850s (85%)
			expected: true,
		},
		{
			name: "Missing iat with > 180s remaining",
			session: &session.UserSession{
				IssuedAt:  0,
				ExpiresAt: 2000,
			},
			nowUnix:  1800, // remaining 200s (> 180s)
			expected: false,
		},
		{
			name: "Missing iat with exactly 180s remaining",
			session: &session.UserSession{
				IssuedAt:  0,
				ExpiresAt: 2000,
			},
			nowUnix:  1820, // remaining 180s (<= 180s)
			expected: true,
		},
		{
			name: "Missing iat with 60s remaining",
			session: &session.UserSession{
				IssuedAt:  0,
				ExpiresAt: 2000,
			},
			nowUnix:  1940, // remaining 60s
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.session.NeedsRefresh(tt.nowUnix)
			if got != tt.expected {
				t.Errorf("NeedsRefresh(%d) = %v; expected %v", tt.nowUnix, got, tt.expected)
			}
		})
	}
}

// TestParseToken_ZitadelRoleAssertion: Zitadel puts roles under its project-roles claim (role key ->
// {orgID: domain}), not under "roles"; a token without any role must not be read as an admin.
func TestParseToken_ZitadelRoleAssertion(t *testing.T) {
	tests := []struct {
		name     string
		roles    map[string]any
		wantRole string
	}{
		{name: "school admin", roles: map[string]any{"SCHOOL_ADMIN": map[string]string{"org-1": "zitadel.localhost"}}, wantRole: "admin"},
		{name: "super admin", roles: map[string]any{"SUPER_ADMIN": map[string]string{"org-1": "zitadel.localhost"}}, wantRole: "superadmin"},
		{name: "teacher", roles: map[string]any{"TEACHER": map[string]string{"org-1": "zitadel.localhost"}}, wantRole: "teacher"},
		{name: "highest of several", roles: map[string]any{"PARENT": map[string]string{}, "TEACHER": map[string]string{}}, wantRole: "teacher"},
		{name: "no role claim", wantRole: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			claims := map[string]any{"sub": "397233649008771080", "exp": 4102444800}
			if tt.roles != nil {
				claims["urn:zitadel:iam:org:project:roles"] = tt.roles
			}
			sess, err := session.ParseToken(makeTestJWT(claims))
			if err != nil {
				t.Fatal(err)
			}
			if sess.Role != tt.wantRole {
				t.Errorf("Role = %q, want %q", sess.Role, tt.wantRole)
			}
		})
	}
}

// A token with no signature is never a session: nothing issues one, so only a forger sends it.
// The mock gateway alone reads such demo tokens, through ParseDemoToken.
func TestParseToken_RefusesUnsignedTokens(t *testing.T) {
	t.Parallel()

	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	payload := enc(`{"sub":"usr-1","role":"PARENT"}`)
	tests := []struct {
		name       string
		token      string
		wantSigned bool
	}{
		{name: "alg none with empty signature", token: enc(`{"alg":"none"}`) + "." + payload + "."},
		{name: "alg none with a signature", token: enc(`{"alg":"none"}`) + "." + payload + ".x"},
		{name: "alg NONE in capitals", token: enc(`{"alg":"NONE"}`) + "." + payload + ".x"},
		{name: "header without alg", token: enc(`{}`) + "." + payload + ".x"},
		{name: "header that is not JSON", token: "h." + payload + ".x"},
		{name: "two segments only", token: enc(`{"alg":"RS256"}`) + "." + payload},
		{name: "empty signature", token: enc(`{"alg":"RS256"}`) + "." + payload + "."},
		{name: "four segments", token: enc(`{"alg":"RS256"}`) + "." + payload + ".x.y"},
		{name: "signed token", token: enc(`{"alg":"RS256"}`) + "." + payload + ".x", wantSigned: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sess, err := session.ParseToken(tt.token)
			if tt.wantSigned {
				if err != nil || sess == nil || sess.UserID != "usr-1" {
					t.Fatalf("ParseToken = %+v, %v; want the session", sess, err)
				}
				return
			}
			if sess != nil || err == nil {
				t.Fatalf("ParseToken = %+v, %v; want refused", sess, err)
			}
		})
	}
}

func TestParseDemoToken_ReadsUnsignedTokens(t *testing.T) {
	t.Parallel()

	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	token := enc(`{"alg":"none"}`) + "." + enc(`{"sub":"usr-demo","role":"TEACHER"}`) + "."
	sess, err := session.ParseDemoToken(token)
	if err != nil || sess == nil {
		t.Fatalf("ParseDemoToken = %v, %v; want the demo session", sess, err)
	}
	if sess.UserID != "usr-demo" || sess.Role != "teacher" {
		t.Errorf("demo session = %q/%q, want usr-demo/teacher", sess.UserID, sess.Role)
	}
}
