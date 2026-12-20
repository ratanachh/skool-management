package middleware_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

// zitadelLikeToken is a bearer token shaped like a real Zitadel access token: a subject and
// project roles, but no tenant, email or name.
func zitadelLikeToken(userID string, role rbac.Role) string {
	claims := iamclaims.TokenClaims{UserID: userID, Roles: []string{string(role)}}
	s, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(mockSigningSecret))
	return "Bearer " + s
}

func TestUserIdentityMiddleware(t *testing.T) {
	app := fiber.New()
	app.Use(middleware.UserIdentityMiddleware(hmacVerifier{}, servicetokentest.Verifier("member-service")))
	echo := func(c *fiber.Ctx) error {
		out := map[string]string{}
		for _, k := range []string{"user_id", "user_role", "user_email", "user_name", "tenant_id", "tenant_subdomain"} {
			if v, ok := c.Locals(k).(string); ok {
				out[k] = v
			}
		}
		return c.JSON(out)
	}
	app.Get("/api/v1/things", echo)
	app.Get("/api/v1/auth/login", echo) // public route

	gateway := servicetokentest.Signer()
	assert := func(signer *servicetoken.IdentitySigner, audience string, id servicetoken.Identity) string {
		token, err := signer.SignIdentity(audience, id)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	sarah := servicetoken.Identity{
		UserID: "kc-sarah.teacher", Email: "sarah.jenkins@greenwood.edu", Name: "Sarah Jenkins",
		TenantID: "tenant-greenwood-uuid-001", TenantSubdomain: "greenwood",
	}
	sarahToken := zitadelLikeToken("kc-sarah.teacher", rbac.RoleTeacher)
	// A genuine service token from the gateway (its service-token key, not its identity key): it
	// must never pass as an identity assertion.
	serviceToken, err := servicetokentest.ServiceSigner(servicetoken.GatewaySubject).Sign("member-service", "tenant-greenwood-uuid-001")
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name       string
		path       string
		headers    map[string]string
		wantStatus int
		want       map[string]string // expected locals; nil skips the check
	}{
		{
			name:       "token and matching assertion: user and role from the token, tenant and profile from the assertion",
			path:       "/api/v1/things",
			headers:    map[string]string{"Authorization": sarahToken, servicetoken.GatewayHeader: assert(gateway, "member-service", sarah)},
			wantStatus: 200,
			want: map[string]string{
				"user_id": "kc-sarah.teacher", "user_role": "TEACHER", "user_email": "sarah.jenkins@greenwood.edu",
				"user_name": "Sarah Jenkins", "tenant_id": "tenant-greenwood-uuid-001", "tenant_subdomain": "greenwood",
			},
		},
		{
			name: "raw tenant and profile headers are ignored",
			path: "/api/v1/things",
			headers: map[string]string{
				"Authorization": sarahToken, "X-User-ID": "kc-sarah.teacher", "X-Tenant-ID": "tenant-other",
				"X-Tenant-Subdomain": "other", "X-User-Email": "spoof@example.com", "X-User-Name": "Spoof", "X-User-Role": "SUPER_ADMIN",
			},
			wantStatus: 200,
			want:       map[string]string{"user_id": "kc-sarah.teacher", "user_role": "TEACHER"},
		},
		{
			name: "assertion beats a conflicting tenant header",
			path: "/api/v1/things",
			headers: map[string]string{
				"Authorization": sarahToken, servicetoken.GatewayHeader: assert(gateway, "member-service", sarah), "X-Tenant-ID": "tenant-other",
			},
			wantStatus: 200,
		},
		{
			name:       "token claims fill in when there is no assertion",
			path:       "/api/v1/things",
			headers:    map[string]string{"Authorization": generateMockBearerToken(rbac.RoleTeacher, "sarah.teacher")},
			wantStatus: 200,
			want: map[string]string{
				"user_id": "kc-sarah.teacher", "user_role": "TEACHER", "user_email": "sarah.teacher@greenwood.edu",
				"user_name": "sarah.teacher", "tenant_id": "tenant-greenwood-uuid-001", "tenant_subdomain": "greenwood",
			},
		},
		{
			name: "super admin's tenant choice comes through the assertion",
			path: "/api/v1/things",
			headers: map[string]string{
				"Authorization":            zitadelLikeToken("kc-root", rbac.RoleSuperAdmin),
				servicetoken.GatewayHeader: assert(gateway, "member-service", servicetoken.Identity{UserID: "kc-root", TenantID: "tenant-picked"}),
			},
			wantStatus: 200,
			want:       map[string]string{"user_id": "kc-root", "user_role": "SUPER_ADMIN", "tenant_id": "tenant-picked"},
		},
		{
			name:       "assertion for a different user than the token is rejected",
			path:       "/api/v1/things",
			headers:    map[string]string{"Authorization": zitadelLikeToken("kc-mallory", rbac.RoleTeacher), servicetoken.GatewayHeader: assert(gateway, "member-service", sarah)},
			wantStatus: 401,
		},
		{
			name:       "token for a different user than X-User-ID is rejected",
			path:       "/api/v1/things",
			headers:    map[string]string{"Authorization": sarahToken, "X-User-ID": "kc-superadmin"},
			wantStatus: 401,
		},
		{
			name:       "valid token without a role is forbidden",
			path:       "/api/v1/things",
			headers:    map[string]string{"Authorization": zitadelLikeToken("kc-no-role", rbac.Role(""))},
			wantStatus: 403,
		},
		{
			name:       "valid token with an unknown role is forbidden",
			path:       "/api/v1/things",
			headers:    map[string]string{"Authorization": zitadelLikeToken("kc-wizard", rbac.Role("WIZARD"))},
			wantStatus: 403,
		},
		{
			name:       "public route with a role-less token continues anonymously",
			path:       "/api/v1/auth/login",
			headers:    map[string]string{"Authorization": zitadelLikeToken("kc-no-role", rbac.Role(""))},
			wantStatus: 200,
			want:       map[string]string{},
		},
		{
			name:       "forged token is rejected",
			path:       "/api/v1/things",
			headers:    map[string]string{"Authorization": forgedBearerToken()},
			wantStatus: 401,
		},
		{
			name:       "X-User-ID without a token is rejected",
			path:       "/api/v1/things",
			headers:    map[string]string{"X-User-ID": "kc-sarah.teacher"},
			wantStatus: 401,
		},
		{
			name:       "assertion naming a user without a token is rejected",
			path:       "/api/v1/things",
			headers:    map[string]string{servicetoken.GatewayHeader: assert(gateway, "member-service", sarah)},
			wantStatus: 401,
		},
		{
			name:       "assertion signed with another secret is rejected",
			path:       "/api/v1/things",
			headers:    map[string]string{"Authorization": sarahToken, servicetoken.GatewayHeader: assert(servicetokentest.ForeignSigner(), "member-service", sarah)},
			wantStatus: 401,
		},
		{
			name:       "assertion addressed to another service is rejected",
			path:       "/api/v1/things",
			headers:    map[string]string{"Authorization": sarahToken, servicetoken.GatewayHeader: assert(gateway, "finance-service", sarah)},
			wantStatus: 401,
		},
		{
			name:       "assertion from a service other than the gateway is rejected",
			path:       "/api/v1/things",
			headers:    map[string]string{"Authorization": sarahToken, servicetoken.GatewayHeader: assert(servicetokentest.ForeignSigner(), "member-service", sarah)},
			wantStatus: 401,
		},
		{
			name:       "a service token is not an identity assertion",
			path:       "/api/v1/things",
			headers:    map[string]string{"Authorization": sarahToken, servicetoken.GatewayHeader: serviceToken},
			wantStatus: 401,
		},
		{
			name:       "anonymous request with only a tenant header gets no tenant",
			path:       "/api/v1/things",
			headers:    map[string]string{"X-Tenant-ID": "tenant-greenwood-uuid-001"},
			wantStatus: 200,
			want:       map[string]string{},
		},
		{
			name:       "anonymous request with a tenant-only assertion gets that tenant",
			path:       "/api/v1/things",
			headers:    map[string]string{servicetoken.GatewayHeader: assert(gateway, "member-service", servicetoken.Identity{TenantID: "tenant-greenwood-uuid-001", TenantSubdomain: "greenwood"})},
			wantStatus: 200,
			want:       map[string]string{"tenant_id": "tenant-greenwood-uuid-001", "tenant_subdomain": "greenwood"},
		},
		{
			name:       "public route with a bad token and a bad assertion continues anonymously",
			path:       "/api/v1/auth/login",
			headers:    map[string]string{"Authorization": forgedBearerToken(), "X-User-ID": "kc-mallory", servicetoken.GatewayHeader: "garbage"},
			wantStatus: 200,
			want:       map[string]string{},
		},
		{
			name:       "public route with a mismatched assertion continues anonymously",
			path:       "/api/v1/auth/login",
			headers:    map[string]string{"Authorization": zitadelLikeToken("kc-mallory", rbac.RoleTeacher), servicetoken.GatewayHeader: assert(gateway, "member-service", sarah)},
			wantStatus: 200,
			want:       map[string]string{},
		},
		{
			name:       "public route with a valid token still gets identity",
			path:       "/api/v1/auth/login",
			headers:    map[string]string{"Authorization": sarahToken, servicetoken.GatewayHeader: assert(gateway, "member-service", sarah)},
			wantStatus: 200,
			want: map[string]string{
				"user_id": "kc-sarah.teacher", "user_role": "TEACHER", "user_email": "sarah.jenkins@greenwood.edu",
				"user_name": "Sarah Jenkins", "tenant_id": "tenant-greenwood-uuid-001", "tenant_subdomain": "greenwood",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d (%s), want %d", resp.StatusCode, raw, tt.wantStatus)
			}
			var got map[string]string
			if resp.StatusCode == 200 {
				if err := json.Unmarshal(raw, &got); err != nil {
					t.Fatalf("decode %s: %v", raw, err)
				}
			}
			if tt.name == "assertion beats a conflicting tenant header" && got["tenant_id"] != "tenant-greenwood-uuid-001" {
				t.Errorf("tenant_id = %q, want the asserted tenant", got["tenant_id"])
			}
			if tt.want == nil {
				return
			}
			if len(got) != len(tt.want) {
				t.Errorf("locals = %v, want %v", got, tt.want)
			}
			for k, v := range tt.want {
				if got[k] != v {
					t.Errorf("%s = %q, want %q", k, got[k], v)
				}
			}
		})
	}
}

func TestCustomPermissions_ComeOnlyFromTheSignedAssertion(t *testing.T) {
	const required = rbac.PermAuditRead // not in a teacher's default permissions
	app := fiber.New()
	app.Use(middleware.UserIdentityMiddleware(hmacVerifier{}, servicetokentest.Verifier("member-service")))
	app.Get("/api/v1/things", middleware.RequirePermission(required), func(c *fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })

	gateway := servicetokentest.Signer()
	assertion := func(t *testing.T, signer *servicetoken.IdentitySigner, userID string, permissions ...string) string {
		t.Helper()
		token, err := signer.SignIdentity("member-service", servicetoken.Identity{UserID: userID, TenantID: "t1", Permissions: permissions})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	token := zitadelLikeToken("kc-sarah", rbac.RoleTeacher)

	tests := []struct {
		name       string
		headers    func(t *testing.T) map[string]string
		wantStatus int
	}{
		{
			name: "a grant in the assertion passes the route",
			headers: func(t *testing.T) map[string]string {
				return map[string]string{"Authorization": token, servicetoken.GatewayHeader: assertion(t, gateway, "kc-sarah", required)}
			},
			wantStatus: 200,
		},
		{
			name: "a grant is matched case-insensitively, like role permissions",
			headers: func(t *testing.T) map[string]string {
				return map[string]string{"Authorization": token, servicetoken.GatewayHeader: assertion(t, gateway, "kc-sarah", "AUDIT:READ")}
			},
			wantStatus: 200,
		},
		{
			name: "another grant doesn't pass the route",
			headers: func(t *testing.T) map[string]string {
				return map[string]string{"Authorization": token, servicetoken.GatewayHeader: assertion(t, gateway, "kc-sarah", rbac.PermSettingsWrite)}
			},
			wantStatus: 403,
		},
		{
			name: "no grants",
			headers: func(t *testing.T) map[string]string {
				return map[string]string{"Authorization": token, servicetoken.GatewayHeader: assertion(t, gateway, "kc-sarah")}
			},
			wantStatus: 403,
		},
		{
			name: "no assertion means no grants",
			headers: func(t *testing.T) map[string]string {
				return map[string]string{"Authorization": token}
			},
			wantStatus: 403,
		},
		{
			name: "headers can't claim a grant",
			headers: func(t *testing.T) map[string]string {
				return map[string]string{"Authorization": token, "X-Custom-Permissions": required, "custom_permissions": required, "X-Permissions": required}
			},
			wantStatus: 403,
		},
		{
			name: "a grant for another user is refused",
			headers: func(t *testing.T) map[string]string {
				return map[string]string{"Authorization": token, servicetoken.GatewayHeader: assertion(t, gateway, "kc-root", required)}
			},
			wantStatus: 401,
		},
		{
			name: "a grant signed by another service is refused",
			headers: func(t *testing.T) map[string]string {
				return map[string]string{"Authorization": token, servicetoken.GatewayHeader: assertion(t, servicetokentest.ForeignSigner(), "kc-sarah", required)}
			},
			wantStatus: 401,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/things", nil)
			for k, v := range tt.headers(t) {
				req.Header.Set(k, v)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
		})
	}
}
