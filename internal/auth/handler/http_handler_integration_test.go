package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/handler"
	"github.com/ratanachh/skool-management/internal/auth/infrastructure"
	"github.com/ratanachh/skool-management/internal/auth/service"
	authMigrations "github.com/ratanachh/skool-management/migrations/auth"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/mailer"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
	"github.com/ratanachh/skool-management/pkg/testutil"
	"github.com/ratanachh/skool-management/pkg/zitadel"
)

func TestMain(m *testing.M) { testutil.Main(m) }

type mockIDP struct {
	mu      sync.Mutex
	created []string
}

func (m *mockIDP) LoginDirectGrant(context.Context, string, string) (*iamclaims.TokenResponse, error) {
	return nil, errors.New("unused")
}
func (m *mockIDP) RefreshToken(context.Context, string) (*iamclaims.TokenResponse, error) {
	return nil, errors.New("unused")
}
func (m *mockIDP) RevokeToken(context.Context, string) error { return nil }
func (m *mockIDP) EnsureUser(_ context.Context, username, _, _, _, _, _ string, _ map[string]any) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.created = append(m.created, username)
	return "ext-" + username, nil
}
func (m *mockIDP) ListUsers(context.Context) ([]map[string]any, error) { return nil, nil }
func (m *mockIDP) GetUserMetadata(context.Context, string) (map[string]string, error) {
	return map[string]string{}, nil
}
func (m *mockIDP) SetCustomPermissions(context.Context, string, []string) error { return nil }
func (m *mockIDP) GetUser(context.Context, string) (map[string]any, error)      { return nil, nil }
func (m *mockIDP) RequestPasswordReset(context.Context, string, string) error {
	return nil
}
func (m *mockIDP) SetPasswordWithCode(context.Context, string, string, string) error {
	return nil
}
func (m *mockIDP) ChangePassword(context.Context, string, string, string) error { return nil }
func (m *mockIDP) HasTOTP(context.Context, string) (bool, error)                { return false, nil }
func (m *mockIDP) RegisterTOTP(context.Context, string) (string, string, error) {
	return "", "", nil
}
func (m *mockIDP) VerifyTOTPRegistration(context.Context, string, string) error { return nil }
func (m *mockIDP) CheckTOTP(context.Context, string, string) error              { return nil }
func (m *mockIDP) RemoveTOTP(context.Context, string) error                     { return nil }

type stubTokenVerifier struct{}

func (stubTokenVerifier) Verify(context.Context, string) (*iamclaims.TokenClaims, error) {
	return nil, errors.New("unused")
}

type stubPolicies struct{}

func (stubPolicies) GetPolicies(context.Context, string) (*tenantclient.Policies, error) {
	return &tenantclient.Policies{ParentSelfRegistration: true}, nil
}

type stubGuardians struct{}

func (stubGuardians) VerifyGuardianClaim(_ context.Context, schoolID, admission, birth, email string) (string, bool, error) {
	if schoolID == "school-a-isolation" && admission == "ADM-2026-01" && birth == "2014-03-09" && email == "guardian@alpha.edu" {
		return "std-a1", true, nil
	}
	return "", false, nil
}
func (stubGuardians) LinkGuardianUser(context.Context, string, string, string, string, string, string) error {
	return nil
}

type recordingMailer struct {
	sent chan mailer.Message
}

func (m *recordingMailer) SendForTenant(_ context.Context, _ string, msg mailer.Message) error {
	m.sent <- msg
	return nil
}

// TestAuthSecurity_ParentRegistrationAndTenantIsolation_WithTestcontainers verifies that parent self-registration rejects a wrong
// admission number, DOB, or email with a uniform response and sends no link, and cross-tenant
// audit log and custom-permission isolation, against real PostgreSQL.
func TestAuthSecurity_ParentRegistrationAndTenantIsolation_WithTestcontainers(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, authMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	userRepo, err := infrastructure.NewPostgresUserRepository(ctx, pool)
	if err != nil {
		t.Fatalf("NewPostgresUserRepository: %v", err)
	}
	auditRepo, err := infrastructure.NewPostgresAuditLogRepository(ctx, pool)
	if err != nil {
		t.Fatalf("NewPostgresAuditLogRepository: %v", err)
	}

	cfg := &config.Config{Auth: config.AuthConfig{SealingKey: "isolation-parent-reg-sealing-key-12345"}}
	idp := &mockIDP{}
	svc := service.NewAuthServiceWithClient(cfg, idp, stubTokenVerifier{}, userRepo, auditRepo, userRepo, outbox.NewStore())
	mail := &recordingMailer{sent: make(chan mailer.Message, 8)}
	svc.UseAccessPolicies(stubPolicies{}, stubGuardians{}, mail)

	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		if v := c.Get("X-Test-Tenant"); v != "" {
			c.Locals(middleware.LocalTenantID, v)
		}
		if v := c.Get("X-Test-Subdomain"); v != "" {
			c.Locals(middleware.LocalTenantSubdomain, v)
		}
		if v := c.Get("X-Test-User"); v != "" {
			c.Locals(middleware.LocalUserID, v)
		}
		if v := c.Get("X-Test-Role"); v != "" {
			c.Locals(middleware.LocalUserRole, v)
		}
		return c.Next()
	})
	handler.NewAuthHandler(svc).RegisterRoutes(app.Group("/api/v1"))

	postReg := func(tenantID, body string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/parent-registration", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-Tenant", tenantID)
		req.Header.Set("X-Test-Subdomain", "alpha")
		resp, err := app.Test(req, -1)
		if err != nil {
			t.Fatalf("parent-registration: %v", err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}

	t.Run("wrong admission, birth date, or email produces identical response and sends no email", func(t *testing.T) {
		// Valid claim sends one email.
		validStatus, validBody := postReg("school-a-isolation", `{"admission_number":"ADM-2026-01","date_of_birth":"2014-03-09","email":"guardian@alpha.edu"}`)
		if validStatus != http.StatusAccepted {
			t.Fatalf("valid parent registration status = %d, want 202 (%s)", validStatus, validBody)
		}
		select {
		case <-mail.sent:
		case <-time.After(2 * time.Second):
			t.Fatal("expected registration email for valid claim")
		}

		badCases := []struct {
			name     string
			tenantID string
			body     string
		}{
			{"wrong email with right admission and DOB", "school-a-isolation", `{"admission_number":"ADM-2026-01","date_of_birth":"2014-03-09","email":"attacker@alpha.edu"}`},
			{"wrong DOB with right admission and email", "school-a-isolation", `{"admission_number":"ADM-2026-01","date_of_birth":"2015-01-01","email":"guardian@alpha.edu"}`},
			{"wrong admission with right DOB and email", "school-a-isolation", `{"admission_number":"ADM-9999-99","date_of_birth":"2014-03-09","email":"guardian@alpha.edu"}`},
			{"other school tenant", "school-b-isolation", `{"admission_number":"ADM-2026-01","date_of_birth":"2014-03-09","email":"guardian@alpha.edu"}`},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				st, body := postReg(tc.tenantID, tc.body)
				if st != validStatus || body != validBody {
					t.Errorf("mismatch with valid response: got (%d, %s), want (%d, %s)", st, body, validStatus, validBody)
				}
				select {
				case msg := <-mail.sent:
					t.Fatalf("unexpected email sent to %s on rejected claim", msg.To)
				case <-time.After(150 * time.Millisecond):
				}
			})
		}

		// Tampered confirmation token is rejected with 400 and creates no user.
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/parent-registration/confirm",
			strings.NewReader(`{"token":"forged.token.value","first_name":"Attacker","last_name":"One","password":"Str0ng!Password"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-Tenant", "school-a-isolation")
		resp, err := app.Test(req, -1)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("forged confirm token status = %d, want 400", resp.StatusCode)
		}
		if len(idp.created) != 0 {
			t.Errorf("forged confirm token created IdP users: %v", idp.created)
		}
	})

	t.Run("cross-tenant audit logs and permission grants are isolated in real Postgres", func(t *testing.T) {
		now := time.Now().UTC()
		uA := &domain.UserAccount{
			ID: "u-auth-a1", ExternalID: "ext-a1", TenantID: "school-a-isolation", Subdomain: "alpha",
			Username: "teacher.a", Email: "ta@alpha.edu", Role: rbac.RoleTeacher, CreatedAt: now, UpdatedAt: now,
		}
		if err := userRepo.Save(ctx, uA); err != nil {
			t.Fatalf("Save(uA): %v", err)
		}
		if err := auditRepo.Record(ctx, &domain.AuditLog{
			ID: "aud-a1", TenantID: "school-a-isolation", UserID: uA.ID, Action: "SECRET_SCHOOL_A_ACTION",
			IPAddress: "10.0.0.1", Timestamp: now,
		}); err != nil {
			t.Fatalf("Record audit: %v", err)
		}

		// School B admin queries /auth/audit-logs -> never sees School A's audit entry.
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/audit-logs?tenant_id=school-a-isolation", nil)
		req.Header.Set("X-Test-Tenant", "school-b-isolation")
		req.Header.Set("X-Test-User", "u-admin-b")
		req.Header.Set("X-Test-Role", "SCHOOL_ADMIN")
		resp, err := app.Test(req, -1)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("audit-logs B status = %d (%s)", resp.StatusCode, raw)
		}
		if strings.Contains(string(raw), "SECRET_SCHOOL_A_ACTION") || strings.Contains(string(raw), "aud-a1") {
			t.Errorf("audit-logs B leaked school A log: %s", raw)
		}

		// School B admin cannot grant permissions to School A user.
		grantReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/users/"+uA.ID+"/permissions", strings.NewReader(`{"permissions":["member:read"]}`))
		grantReq.Header.Set("Content-Type", "application/json")
		grantReq.Header.Set("X-Test-Tenant", "school-b-isolation")
		grantReq.Header.Set("X-Test-User", "u-admin-b")
		grantReq.Header.Set("X-Test-Role", "SCHOOL_ADMIN")
		grantResp, err := app.Test(grantReq, -1)
		if err != nil {
			t.Fatal(err)
		}
		defer grantResp.Body.Close()
		grantRaw, _ := io.ReadAll(grantResp.Body)
		if grantResp.StatusCode != http.StatusNotFound {
			t.Errorf("cross-tenant grant permissions status = %d, want 404 (%s)", grantResp.StatusCode, grantRaw)
		}
		var env struct {
			Success bool `json:"success"`
		}
		_ = json.Unmarshal(grantRaw, &env)
		if env.Success {
			t.Errorf("expected success=false on cross-tenant grant")
		}
	})
}

type integrationFakeVerifier struct{}

func (integrationFakeVerifier) Verify(_ context.Context, tokenString string) (*iamclaims.TokenClaims, error) {
	claims := &iamclaims.TokenClaims{}
	_, err := jwt.ParseWithClaims(strings.TrimPrefix(tokenString, "Bearer "), claims, func(*jwt.Token) (any, error) {
		return []byte("integration-logout-secret-key-123456"), nil
	}, jwt.WithValidMethods([]string{"HS256"}))
	if err != nil {
		return nil, err
	}
	return claims, nil
}

func signIntegrationToken(t *testing.T, userID string) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, iamclaims.TokenClaims{
		UserID:          userID,
		Username:        "parent.alice",
		TenantID:        "school-logout-1",
		TenantSubdomain: "alpha",
		Roles:           []string{string(rbac.RoleParent)},
	})
	signed, err := tok.SignedString([]byte("integration-logout-secret-key-123456"))
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return signed
}

// TestAuthLogout_RevokesAtFakeIdPAndBlocksRefresh_WithTestcontainers checks logout end-to-end through
// AuthHandler + AuthService + real zitadel.Client against a fake Zitadel and real PostgreSQL. The fake
// refuses unauthenticated introspection as Zitadel does, so ownership must come from auth-service's
// own record of the tokens it handed out.
func TestAuthLogout_RevokesAtFakeIdPAndBlocksRefresh_WithTestcontainers(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, authMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	userRepo, err := infrastructure.NewPostgresUserRepository(ctx, pool)
	if err != nil {
		t.Fatalf("NewPostgresUserRepository: %v", err)
	}
	auditRepo, err := infrastructure.NewPostgresAuditLogRepository(ctx, pool)
	if err != nil {
		t.Fatalf("NewPostgresAuditLogRepository: %v", err)
	}

	user := &domain.UserAccount{
		ID:         "u-logout-alice",
		ExternalID: "ext-alice",
		TenantID:   "school-logout-1",
		Subdomain:  "alpha",
		Username:   "parent.alice",
		Email:      "alice@alpha.edu",
		FullName:   "Alice Parent",
		Role:       rbac.RoleParent,
	}
	if err := userRepo.Save(ctx, user); err != nil {
		t.Fatalf("Save user: %v", err)
	}

	var mu sync.Mutex
	activeTokens := map[string]string{"rt-alice-live": "ext-alice"}
	aliceAccessToken := signIntegrationToken(t, "ext-alice")

	fakeIdP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/oauth/v2/token":
			rt := r.FormValue("refresh_token")
			if _, ok := activeTokens[rt]; !ok {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"Errors.User.RefreshToken.Invalid"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  aliceAccessToken,
				"refresh_token": rt,
				"expires_in":    3600,
				"token_type":    "Bearer",
			})
		case "/oauth/v2/introspect":
			// Zitadel only introspects for an API client authenticated by JWT profile or basic auth.
			if _, _, ok := r.BasicAuth(); !ok && r.FormValue("client_assertion") == "" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_client","error_description":"client must be authenticated"}`))
				return
			}
			w.WriteHeader(http.StatusNotImplemented)
		case "/oauth/v2/revoke":
			delete(activeTokens, r.FormValue("token"))
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fakeIdP.Close()

	zClient := zitadel.NewClient(fakeIdP.URL, "org-1", "proj-1", "client-1", "", nil, "")
	svc := service.NewAuthServiceWithClient(&config.Config{}, zClient, integrationFakeVerifier{}, userRepo, auditRepo, userRepo, outbox.NewStore())
	svc.UseRefreshTokenOwners(infrastructure.NewPostgresRefreshTokenOwnerRepository(pool))

	app := fiber.New()
	handler.NewAuthHandler(svc).RegisterRoutes(app.Group("/api/v1"))

	post := func(path string, body string, bearer string) int {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, err := app.Test(req, -1)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	// 1. Refresh works before logout, and records that the token is Alice's.
	if status := post("/api/v1/auth/refresh", `{"refresh_token":"rt-alice-live"}`, ""); status != http.StatusOK {
		t.Fatalf("initial refresh status = %d, want 200", status)
	}
	var stored int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM refresh_token_owners WHERE token_hash = 'rt-alice-live' OR external_id <> 'ext-alice'`).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("stored raw token or wrong owner: count=%d err=%v", stored, err)
	}

	// 2. Mismatched Bearer token is refused with 403 and does not revoke.
	bobToken := signIntegrationToken(t, "ext-bob")
	if status := post("/api/v1/auth/logout", `{"refresh_token":"rt-alice-live"}`, bobToken); status != http.StatusForbidden {
		t.Fatalf("mismatched bearer logout status = %d, want 403", status)
	}
	if status := post("/api/v1/auth/refresh", `{"refresh_token":"rt-alice-live"}`, ""); status != http.StatusOK {
		t.Fatalf("refresh after 403 logout status = %d, want 200 (must not be revoked)", status)
	}

	// 3. Logout with Alice's own bearer revokes the refresh token at /oauth/v2/revoke.
	if status := post("/api/v1/auth/logout", `{"refresh_token":"rt-alice-live"}`, aliceAccessToken); status != http.StatusNoContent {
		t.Fatalf("logout with the owner's bearer status = %d, want 204", status)
	}

	// 4. Subsequent refresh with the revoked token fails with 401.
	if status := post("/api/v1/auth/refresh", `{"refresh_token":"rt-alice-live"}`, ""); status != http.StatusUnauthorized {
		t.Fatalf("refresh after logout status = %d, want 401", status)
	}

	// 5. Logging out again is harmless: the owner is still known and the IdP accepts a dead token.
	if status := post("/api/v1/auth/logout", `{"refresh_token":"rt-alice-live"}`, aliceAccessToken); status != http.StatusNoContent {
		t.Fatalf("repeated logout status = %d, want 204", status)
	}

	// 6. Without a bearer (the web client's path) the refresh token alone is enough to revoke it.
	mu.Lock()
	activeTokens["rt-alice-web"] = "ext-alice"
	mu.Unlock()
	if status := post("/api/v1/auth/logout", `{"refresh_token":"rt-alice-web"}`, ""); status != http.StatusNoContent {
		t.Fatalf("logout without bearer status = %d, want 204", status)
	}
	if status := post("/api/v1/auth/refresh", `{"refresh_token":"rt-alice-web"}`, ""); status != http.StatusUnauthorized {
		t.Fatalf("refresh after logout without bearer status = %d, want 401", status)
	}
}
