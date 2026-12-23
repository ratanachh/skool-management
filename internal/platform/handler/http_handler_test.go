package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/internal/platform/handler"
	"github.com/ratanachh/skool-management/internal/platform/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/secretbox"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

func seededService(t *testing.T) (*service.PlatformService, *mockPlatformRepository) {
	t.Helper()
	repo := newMockPlatformRepository()
	svc := newPlatformServiceForTest(repo)
	if err := svc.SyncInitialPlatformSettings(context.Background()); err != nil {
		t.Fatal(err)
	}
	return svc, repo
}

// fakeResolver answers from a table, so these tests don't depend on real DNS.
type fakeResolver map[string][]string

func (r fakeResolver) LookupNetIP(_ context.Context, _ string, host string) ([]netip.Addr, error) {
	addresses, ok := r[host]
	if !ok {
		return nil, errors.New("no such host")
	}
	addrs := make([]netip.Addr, 0, len(addresses))
	for _, address := range addresses {
		addrs = append(addrs, netip.MustParseAddr(address))
	}
	return addrs, nil
}

var testHosts = fakeResolver{
	"mail.school.edu":    {"8.8.8.8"},
	"other.school.edu":   {"1.1.1.1"},
	"internal.corp":      {"10.0.0.5"},
	"metadata.internal":  {"169.254.169.254"},
	"mixed.school.edu":   {"8.8.8.8", "127.0.0.1"},
	"ipv6-local.example": {"::1"},
}

func schoolOwnSMTP() domain.SMTPConfig {
	return domain.SMTPConfig{
		Provider: "CUSTOM_SMTP", Host: "mail.school.edu", Port: 587, Username: "noreply", Password: schoolSMTPPassword,
		FromEmail: "noreply@school.edu", FromName: "My School", Encryption: "TLS", IsEnabled: true,
	}
}

func schoolSMTPFixture(t *testing.T) (*service.PlatformService, *mockPlatformRepository, *mockOutboxAppender) {
	t.Helper()
	svc, repo, events := overrideFixture(t)
	svc.UseHostResolver(testHosts)
	return svc, repo, events
}

// mockTxRunner runs fn directly against the wrapped mockPlatformRepository with a nil pgx.Tx —
// the mock has no real transaction, and mockOutboxAppender below never dereferences the tx it's
// given, so this is safe for these in-memory unit tests.
type mockTxRunner struct {
	repo domain.PlatformRepository
}

func (r *mockTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.PlatformRepository, tx pgx.Tx) error) error {
	return fn(ctx, r.repo, nil)
}

// mockOutboxAppender records every event a service method appends.
type mockOutboxAppender struct {
	mu       sync.Mutex
	appended []eventbus.Event
}

func (o *mockOutboxAppender) Append(_ context.Context, _ pgx.Tx, evt eventbus.Event) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.appended = append(o.appended, evt)
	return nil
}

const testSecretsKey = "platform-settings-test-key-0123456789"

// newPlatformServiceForTest wires a PlatformService against an in-memory repo with no-frills
// tx/outbox mocks, for tests that only care about repository-visible side effects.
func newPlatformServiceForTest(repo domain.PlatformRepository) *service.PlatformService {
	secrets, err := secretbox.New(testSecretsKey)
	if err != nil {
		panic(err)
	}
	return service.NewPlatformService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{}, secrets)
}

type mockPlatformRepository struct {
	mu         sync.RWMutex
	settings   *domain.PlatformSettings
	activities []*domain.SystemActivityEvent
	tenants    map[string]*domain.TenantSettingsOverrides
}

func (m *mockPlatformRepository) TenantExists(ctx context.Context, tenantID string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.tenants[tenantID]
	return ok, nil
}

func (m *mockPlatformRepository) GetTenantOverrides(ctx context.Context, tenantID string) (*domain.TenantSettingsOverrides, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	stored, ok := m.tenants[tenantID]
	if !ok {
		return &domain.TenantSettingsOverrides{}, nil
	}
	cpy := *stored
	return &cpy, nil
}

func (m *mockPlatformRepository) SaveTenantOverrides(ctx context.Context, tenantID string, overrides *domain.TenantSettingsOverrides) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cpy := *overrides
	m.tenants[tenantID] = &cpy
	return nil
}

func (m *mockPlatformRepository) GetSettings(ctx context.Context) (*domain.PlatformSettings, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.settings == nil {
		return nil, domain.ErrSettingsNotFound
	}
	cpy := *m.settings
	return &cpy, nil
}

func (m *mockPlatformRepository) SaveSettings(ctx context.Context, settings *domain.PlatformSettings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cpy := *settings
	m.settings = &cpy
	return nil
}

func (m *mockPlatformRepository) GetAnalyticsKPIs(ctx context.Context) (*domain.PlatformAnalyticsKPIs, error) {
	return &domain.PlatformAnalyticsKPIs{
		TotalSchools:        12,
		ActiveSchools:       10,
		TrialSchools:        2,
		SuspendedSchools:    0,
		DeactivatedSchools:  0,
		TotalStudents:       4500,
		TotalTeachers:       320,
		TotalParents:        4100,
		TotalAdmins:         24,
		DailyActiveUsers:    2850,
		MonthlyNewSchools:   3,
		MonthlyNewStudents:  450,
		EnrollmentGrowthPct: 11.11,
		CalculatedAt:        time.Now(),
	}, nil
}

func (m *mockPlatformRepository) RecordActivity(ctx context.Context, event *domain.SystemActivityEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.activities = append(m.activities, event)
	return nil
}

func (m *mockPlatformRepository) ListActivities(ctx context.Context, offset, limit int) ([]*domain.SystemActivityEvent, int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	total := int64(len(m.activities))
	if offset >= len(m.activities) {
		return []*domain.SystemActivityEvent{}, total, nil
	}
	end := min(offset+limit, len(m.activities))
	return m.activities[offset:end], total, nil
}

func newMockPlatformRepository() *mockPlatformRepository {
	return &mockPlatformRepository{
		activities: make([]*domain.SystemActivityEvent, 0),
		tenants:    make(map[string]*domain.TenantSettingsOverrides),
	}
}

const smtpTestPassword = "sendgrid-s3cret"

func mustSecrets(t *testing.T) *secretbox.Box {
	t.Helper()
	box, err := secretbox.New(testSecretsKey)
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func smtpDTO(password string) service.UpdatePlatformSettingsDTO {
	return service.UpdatePlatformSettingsDTO{SMTP: &domain.SMTPConfig{
		Provider: "CUSTOM_SMTP", Host: "smtp.x.io", Port: 587, Username: "u", Password: password,
		FromEmail: "a@x.io", FromName: "X", Encryption: "TLS", IsEnabled: true,
	}}
}

const (
	schoolA            = "tenant-a"
	schoolB            = "tenant-b"
	globalSMTPPassword = "global-s3cret"
	schoolSMTPPassword = "school-s3cret"
)

func schoolSMTP(password string) *domain.SMTPConfig {
	return &domain.SMTPConfig{Provider: "CUSTOM_SMTP", Host: "mail.school.edu", Port: 25, Password: password, FromEmail: "a@school.edu", Encryption: "NONE", IsEnabled: true}
}

// overrideFixture is a service with two schools and global SMTP settings that have a password.
func overrideFixture(t *testing.T) (*service.PlatformService, *mockPlatformRepository, *mockOutboxAppender) {
	t.Helper()
	repo := newMockPlatformRepository()
	repo.tenants[schoolA] = &domain.TenantSettingsOverrides{}
	repo.tenants[schoolB] = &domain.TenantSettingsOverrides{}
	box := mustSecrets(t)
	events := &mockOutboxAppender{}
	svc := service.NewPlatformService(repo, &mockTxRunner{repo: repo}, events, box)
	ctx := context.Background()
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateSettings(ctx, smtpDTO(globalSMTPPassword), "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	return svc, repo, events
}

func TestPublicResponses_ShowOnlyWhatTheyShould(t *testing.T) {
	ctx := context.Background()
	svc, _ := seededService(t)
	general := domain.GeneralConfig{PlatformName: "Acme Schools", SupportEmail: "help@acme.io", TermsOfServiceURL: "https://acme.io/terms"}
	maintenance := domain.MaintenanceConfig{IsActive: true, NoticeMessage: "Back soon", AllowedIPs: []string{"203.0.113.7"}}
	if _, err := svc.UpdateSettings(ctx, service.UpdatePlatformSettingsDTO{
		General: &general, Maintenance: &maintenance, SMTP: &domain.SMTPConfig{Password: "smtp-s3cret"},
	}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	handler.NewPlatformHandler(svc).RegisterRoutes(app.Group("/api/v1"))

	get := func(t *testing.T, path string) map[string]any {
		t.Helper()
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status = %d", path, resp.StatusCode)
		}
		var body struct {
			Data map[string]any `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		return body.Data
	}

	info := get(t, "/api/v1/platform/info")
	if info["platform_name"] != "Acme Schools" || info["support_email"] != "help@acme.io" {
		t.Errorf("info = %v", info)
	}
	want := []string{
		"date_format", "default_language", "favicon_url", "logo_url", "platform_name", "platform_tagline",
		"privacy_policy_url", "support_email", "support_phone", "supported_languages", "terms_of_service_url",
	}
	var keys []string
	for key := range info {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, want) {
		t.Errorf("/platform/info fields = %v, want exactly %v", keys, want)
	}

	status := get(t, "/api/v1/platform/maintenance/status")
	if status["is_active"] != true || status["notice_message"] != "Back soon" {
		t.Errorf("status = %v", status)
	}
	if _, leaked := status["allowed_ips"]; leaked {
		t.Error("the public status must not list the addresses that may pass")
	}
}

func TestInternalSettingsRoutes_LimitedToTheirReaders(t *testing.T) {
	svc, _ := seededService(t)
	app := fiber.New()
	internal := app.Group("/api/v1/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("tenant-service", "api-gateway", "auth-service", "notification-service", "finance-service", "asset-service")))
	handler.NewPlatformHandler(svc).RegisterInternalRoutes(internal)

	tests := []struct {
		path    string
		allowed []string
	}{
		{"/platform/gateway-policy", []string{servicetoken.GatewaySubject, "asset-service"}},
		{"/platform/security", []string{"auth-service"}},
		{"/platform/feature-flags", []string{servicetoken.GatewaySubject, "auth-service"}},
		{"/platform/info", []string{"notification-service"}},
	}
	for _, tt := range tests {
		for _, caller := range []string{servicetoken.GatewaySubject, "auth-service", "notification-service", "finance-service", "asset-service"} {
			token, err := servicetokentest.ServiceSigner(caller).Sign("tenant-service", rbac.PlatformTenantID)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/internal"+tt.path, nil)
			req.Header.Set(servicetoken.Header, token)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			want := http.StatusForbidden
			if slices.Contains(tt.allowed, caller) {
				want = http.StatusOK
			}
			if resp.StatusCode != want {
				t.Errorf("%s from %s: status = %d, want %d: %s", tt.path, caller, resp.StatusCode, want, body)
			}
		}
	}
}

func TestInternalSMTPRoute(t *testing.T) {
	ctx := context.Background()
	repo := newMockPlatformRepository()
	svc := newPlatformServiceForTest(repo)
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateSettings(ctx, smtpDTO(smtpTestPassword), "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	internal := app.Group("/api/v1/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("tenant-service", "auth-service", "notification-service", "finance-service")))
	handler.NewPlatformHandler(svc).RegisterInternalRoutes(internal)

	tests := []struct {
		name       string
		caller     string
		audience   string
		wantStatus int
	}{
		{name: "auth-service", caller: "auth-service", audience: "tenant-service", wantStatus: 200},
		{name: "notification-service", caller: "notification-service", audience: "tenant-service", wantStatus: 200},
		{name: "any other service is refused", caller: "finance-service", audience: "tenant-service", wantStatus: 403},
		{name: "a token for another service is refused", caller: "auth-service", audience: "member-service", wantStatus: 401},
		{name: "no token is refused", wantStatus: 401},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/internal/platform/smtp", nil)
			if tt.caller != "" {
				token, err := servicetokentest.ServiceSigner(tt.caller).Sign(tt.audience, rbac.PlatformTenantID)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set(servicetoken.Header, token)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d: %s", resp.StatusCode, tt.wantStatus, body)
			}
			if got := strings.Contains(string(body), smtpTestPassword); got != (tt.wantStatus == 200) {
				t.Errorf("password in the response = %v, want %v", got, tt.wantStatus == 200)
			}
		})
	}
}

func TestInternalSMTPRoute_UsesTheTokensTenant(t *testing.T) {
	svc, _, _ := overrideFixture(t)
	if _, err := svc.UpdateTenantOverrides(context.Background(), schoolA, domain.TenantSettingsOverrides{SMTP: schoolSMTP(schoolSMTPPassword)}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	internal := app.Group("/api/v1/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("tenant-service", "notification-service")))
	handler.NewPlatformHandler(svc).RegisterInternalRoutes(internal)

	tests := []struct {
		name     string
		tenantID string
		query    string
		wantHost string
	}{
		{name: "a school's token", tenantID: schoolA, wantHost: "mail.school.edu"},
		{name: "another school inherits", tenantID: schoolB, wantHost: "smtp.x.io"},
		{name: "the platform's token", tenantID: rbac.PlatformTenantID, wantHost: "smtp.x.io"},
		{name: "a query parameter can't change the school", tenantID: schoolB, query: "?tenant_id=" + schoolA, wantHost: "smtp.x.io"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			token, err := servicetokentest.ServiceSigner("notification-service").Sign("tenant-service", tt.tenantID)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/internal/platform/smtp"+tt.query, nil)
			req.Header.Set(servicetoken.Header, token)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(body), `"host":"`+tt.wantHost+`"`) {
				t.Errorf("want host %s: %s", tt.wantHost, body)
			}
		})
	}
}

func TestSuperAdminPlatformRoutes_DashboardActivitiesSettingsMaintenance(t *testing.T) {
	svc, _, _ := overrideFixture(t)

	mount := func(role string) *fiber.App {
		app := fiber.New()
		app.Use(func(c *fiber.Ctx) error {
			c.Locals(middleware.LocalUserID, "u-1")
			if role != "" {
				c.Locals(middleware.LocalUserRole, role)
			}
			return c.Next()
		})
		handler.NewPlatformHandler(svc).RegisterRoutes(app.Group("/api/v1"))
		return app
	}

	adminApp := mount(string(rbac.RoleSuperAdmin))

	t.Run("non-super-admin rejected with 403", func(t *testing.T) {
		for _, role := range []string{string(rbac.RoleSchoolAdmin), string(rbac.RoleTeacher), ""} {
			app := mount(role)
			for _, tc := range []struct{ method, path, body string }{
				{http.MethodGet, "/api/v1/platform/analytics", ""},
				{http.MethodGet, "/api/v1/platform/activities", ""},
				{http.MethodGet, "/api/v1/platform/settings", ""},
				{http.MethodPut, "/api/v1/platform/settings", `{}`},
				{http.MethodPatch, "/api/v1/platform/maintenance", `{"is_active":true}`},
			} {
				req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
				req.Header.Set("Content-Type", "application/json")
				resp, err := app.Test(req)
				if err != nil {
					t.Fatal(err)
				}
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusForbidden {
					t.Errorf("role %q %s %s = %d, want 403", role, tc.method, tc.path, resp.StatusCode)
				}
			}
		}
	})

	t.Run("super-admin happy and invalid paths", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			method string
			path   string
			body   string
			want   int
		}{
			{"analytics", http.MethodGet, "/api/v1/platform/analytics", "", http.StatusOK},
			{"activities", http.MethodGet, "/api/v1/platform/activities?limit=5&offset=0", "", http.StatusOK},
			{"get settings", http.MethodGet, "/api/v1/platform/settings", "", http.StatusOK},
			{"update settings valid", http.MethodPut, "/api/v1/platform/settings", `{"general":{"platform_name":"Skool Pro"}}`, http.StatusOK},
			{"update settings invalid json", http.MethodPut, "/api/v1/platform/settings", `{`, http.StatusBadRequest},
			{"update settings invalid validation", http.MethodPut, "/api/v1/platform/settings", `{"security":{"min_password_length":2}}`, http.StatusBadRequest},
			{"toggle maintenance valid", http.MethodPatch, "/api/v1/platform/maintenance", `{"is_active":true,"notice_message":"Updating"}`, http.StatusOK},
			{"toggle maintenance invalid json", http.MethodPatch, "/api/v1/platform/maintenance", `{`, http.StatusBadRequest},
		} {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
				req.Header.Set("Content-Type", "application/json")
				resp, err := adminApp.Test(req)
				if err != nil {
					t.Fatal(err)
				}
				_ = resp.Body.Close()
				if resp.StatusCode != tc.want {
					t.Errorf("%s %s = %d, want %d", tc.method, tc.path, resp.StatusCode, tc.want)
				}
			})
		}
	})
}
