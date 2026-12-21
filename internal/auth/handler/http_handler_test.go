package handler_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/handler"
	"github.com/ratanachh/skool-management/internal/auth/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/mailer"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
)

// mockTxRunner runs fn directly against the wrapped domain.UserRepository with a nil pgx.Tx —
// the mock has no real transaction, and mockOutboxAppender below never dereferences the tx it's
// given, so this is safe for these in-memory unit tests.
type mockTxRunner struct {
	repo domain.UserRepository
}

func (r *mockTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.UserRepository, tx pgx.Tx) error) error {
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

func (o *mockOutboxAppender) events() []eventbus.Event {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]eventbus.Event, len(o.appended))
	copy(out, o.appended)
	return out
}

// newAuthServiceForTest wires an AuthService against the given repos with no-frills tx/outbox
// mocks, for tests that only care about repository-visible side effects.
func newAuthServiceForTest(cfg *config.Config, identityClient service.IdentityClient, userRepo domain.UserRepository, auditRepo domain.AuditLogRepository) *service.AuthService {
	return service.NewAuthServiceWithClient(cfg, identityClient, testTokenVerifier{}, userRepo, auditRepo, &mockTxRunner{repo: userRepo}, &mockOutboxAppender{})
}

// testTokenVerifier checks what mockIdentityClient signs, as the real verifier checks Zitadel's keys.
type testTokenVerifier struct{}

func (testTokenVerifier) Verify(_ context.Context, tokenString string) (*iamclaims.TokenClaims, error) {
	claims := &iamclaims.TokenClaims{}
	_, err := jwt.ParseWithClaims(strings.TrimPrefix(tokenString, "Bearer "), claims, func(*jwt.Token) (any, error) {
		return []byte("test-mock-secret-key-123456789012"), nil
	}, jwt.WithValidMethods([]string{"HS256"}))
	if err != nil {
		return nil, err
	}
	return claims, nil
}

// mockTOTPCode is the only authenticator code mockIdentityClient accepts.
const mockTOTPCode = "123456"

// mockIdentityClient mocks the IAM provider client for isolated unit testing
type mockIdentityClient struct {
	ensureUserErr error
	totpEnrolled  map[string]bool
	mu            sync.RWMutex
	users         map[string]string // username -> externalID

	// Password flows (see password_test.go).
	resetRequests     []resetRequest
	passwordSets      []passwordSet
	requestResetErr   error
	setPasswordErr    error
	changePasswordErr error
}

func newMockIdentityClient() *mockIdentityClient {
	return &mockIdentityClient{
		totpEnrolled: map[string]bool{},
		users: map[string]string{
			"sarah.teacher":   "kc-teacher-uuid-003",
			"alex.student":    "kc-student-uuid-004",
			"greenwood.admin": "kc-admin-uuid-002",
			"superadmin":      "kc-superadmin-uuid-001",
			"parent.mary":     "kc-parent-uuid-005",
		},
	}
}

func (m *mockIdentityClient) LoginDirectGrant(ctx context.Context, username, password string) (*iamclaims.TokenResponse, error) {
	if username == "" || password == "" || strings.Contains(password, "Wrong") {
		return nil, iamclaims.ErrInvalidCredentials
	}

	role := "STUDENT"
	if strings.Contains(username, "teacher") {
		role = "TEACHER"
	} else if strings.Contains(username, "admin") {
		role = "SCHOOL_ADMIN"
	}

	claims := iamclaims.TokenClaims{
		UserID:          "kc-" + username,
		Username:        username,
		Email:           username + "@school.edu",
		Name:            username,
		TenantID:        "tenant-greenwood-uuid-001",
		TenantSubdomain: "greenwood",
		Roles:           []string{role},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	tokenString, _ := token.SignedString([]byte("test-mock-secret-key-123456789012"))

	return &iamclaims.TokenResponse{
		AccessToken:  tokenString,
		RefreshToken: fmt.Sprintf("mock.refresh.%s", username),
		ExpiresIn:    3600,
		TokenType:    "Bearer",
	}, nil
}

func (m *mockIdentityClient) HasTOTP(ctx context.Context, userID string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.totpEnrolled[userID], nil
}

func (m *mockIdentityClient) RegisterTOTP(ctx context.Context, userID string) (string, string, error) {
	return "otpauth://totp/Skool:" + userID + "?secret=MOCKSECRET", "MOCKSECRET", nil
}

func (m *mockIdentityClient) VerifyTOTPRegistration(ctx context.Context, userID string, code string) error {
	if code != mockTOTPCode {
		return iamclaims.ErrInvalidOTP
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.totpEnrolled[userID] = true
	return nil
}

func (m *mockIdentityClient) CheckTOTP(ctx context.Context, userID string, code string) error {
	if code != mockTOTPCode {
		return iamclaims.ErrInvalidOTP
	}
	return nil
}

func (m *mockIdentityClient) SetCustomPermissions(ctx context.Context, userID string, permissions []string) error {
	return nil
}

func (m *mockIdentityClient) RemoveTOTP(ctx context.Context, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.totpEnrolled, userID)
	return nil
}

func (m *mockIdentityClient) RevokeToken(context.Context, string) error {
	return nil
}

func (m *mockIdentityClient) RefreshToken(ctx context.Context, refreshToken string) (*iamclaims.TokenResponse, error) {
	if refreshToken == "" {
		return nil, errors.New("invalid refresh token")
	}

	username := "sarah.teacher"
	if strings.Contains(refreshToken, "student") {
		username = "alex.student"
	}

	claims := iamclaims.TokenClaims{
		UserID:          "kc-" + username,
		Username:        username,
		Email:           username + "@greenwood.edu",
		Name:            username,
		TenantID:        "tenant-greenwood-uuid-001",
		TenantSubdomain: "greenwood",
		Roles:           []string{"TEACHER"},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	tokenString, _ := token.SignedString([]byte("test-mock-secret-key-123456789012"))

	return &iamclaims.TokenResponse{
		AccessToken:  tokenString,
		RefreshToken: refreshToken,
		ExpiresIn:    3600,
		TokenType:    "Bearer",
	}, nil
}

func (m *mockIdentityClient) EnsureUser(ctx context.Context, username, email, firstName, lastName, password string, role string, attributes map[string]any) (string, error) {
	if m.ensureUserErr != nil {
		return "", m.ensureUserErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if id, exists := m.users[username]; exists {
		return id, nil
	}
	newID := "kc-mock-" + username
	m.users[username] = newID
	return newID, nil
}

// ListUsers returns every mock user as a "human" profile — field names ("userId", "username",
// "human") match the real pkg/zitadel.Client.ListUsers response shape, not an arbitrary mock
// choice; SyncInitialUsers reads these exact keys.
func (m *mockIdentityClient) ListUsers(ctx context.Context) ([]map[string]any, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]map[string]any, 0, len(m.users))
	for username, id := range m.users {
		result = append(result, map[string]any{
			"userId":   id,
			"username": username,
			"human": map[string]any{
				"profile": map[string]any{"displayName": username},
				"email":   map[string]any{"email": username + "@school.edu"},
			},
		})
	}
	return result, nil
}

// GetUserMetadata is a fixed fake for every userID — SyncInitialUsers only needs this to
// succeed and return something role/tenant-shaped; which exact values land in the DB aren't
// asserted by existing tests. A non-empty tenant_id is required: SyncInitialUsers uses its
// absence to filter out non-application accounts (see TestSyncInitialUsers_SkipsNonApplicationUsers).
func (m *mockIdentityClient) GetUserMetadata(ctx context.Context, userID string) (map[string]string, error) {
	return map[string]string{
		"tenant_id":        "tenant-greenwood-uuid-001",
		"tenant_subdomain": "greenwood",
		"role":             "TEACHER",
	}, nil
}

// GetUser resolves a user by its seeded ID or by the "kc-<username>" ID that LoginDirectGrant and
// RefreshToken put in their tokens, shaped like a ListUsers entry.
func (m *mockIdentityClient) GetUser(ctx context.Context, userID string) (map[string]any, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for username, id := range m.users {
		if userID == id || userID == "kc-"+username {
			return map[string]any{
				"userId":   userID,
				"username": username,
				"human": map[string]any{
					"profile": map[string]any{"displayName": username},
					"email":   map[string]any{"email": username + "@school.edu"},
				},
			}, nil
		}
	}
	return nil, fmt.Errorf("user %s not found in mock IdP", userID)
}

// mockUserRepository is a test-scoped mock implementation of domain.UserRepository
type mockUserRepository struct {
	mu    sync.RWMutex
	users map[string]*domain.UserAccount
}

func newMockUserRepository() *mockUserRepository {
	r := &mockUserRepository{users: make(map[string]*domain.UserAccount)}
	now := time.Now()
	r.users["superadmin"] = &domain.UserAccount{
		ID:         "usr-system-admin-001",
		ExternalID: "kc-superadmin-uuid-001",
		TenantID:   "system-global",
		Subdomain:  "admin",
		Username:   "superadmin",
		Email:      "superadmin@skoolsaas.com",
		FullName:   "Global Administrator",
		Role:       rbac.RoleSuperAdmin,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	r.users["greenwood.admin"] = &domain.UserAccount{
		ID:         "usr-greenwood-admin-002",
		ExternalID: "kc-admin-uuid-002",
		TenantID:   "tenant-greenwood-uuid-001",
		Subdomain:  "greenwood",
		Username:   "greenwood.admin",
		Email:      "principal@greenwood.edu",
		FullName:   "Robert Greenwood",
		Role:       rbac.RoleSchoolAdmin,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	r.users["sarah.teacher"] = &domain.UserAccount{
		ID:         "usr-greenwood-teacher-003",
		ExternalID: "kc-teacher-uuid-003",
		TenantID:   "tenant-greenwood-uuid-001",
		Subdomain:  "greenwood",
		Username:   "sarah.teacher",
		Email:      "sarah.jenkins@greenwood.edu",
		FullName:   "Sarah Jenkins",
		Role:       rbac.RoleTeacher,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	r.users["alex.student"] = &domain.UserAccount{
		ID:         "usr-greenwood-student-004",
		ExternalID: "kc-student-uuid-004",
		TenantID:   "tenant-greenwood-uuid-001",
		Subdomain:  "greenwood",
		Username:   "alex.student",
		Email:      "alex.morgan@student.greenwood.edu",
		FullName:   "Alex Morgan",
		Role:       rbac.RoleStudent,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	return r
}

func (m *mockUserRepository) FindByID(ctx context.Context, id string) (*domain.UserAccount, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, u := range m.users {
		if u.ID == id {
			return u, nil
		}
	}
	return nil, domain.ErrUserNotFound
}

func (m *mockUserRepository) FindByExternalID(ctx context.Context, externalID string) (*domain.UserAccount, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, u := range m.users {
		if u.ExternalID == externalID {
			return u, nil
		}
	}
	return nil, domain.ErrUserNotFound
}

func (m *mockUserRepository) FindByUsername(ctx context.Context, username string) (*domain.UserAccount, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	username = strings.ToLower(username)
	if u, exists := m.users[username]; exists {
		return u, nil
	}
	return nil, domain.ErrUserNotFound
}

func (m *mockUserRepository) FindByEmail(ctx context.Context, email string) (*domain.UserAccount, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	email = strings.ToLower(strings.TrimSpace(email))
	for _, u := range m.users {
		if strings.ToLower(u.Email) == email {
			return u, nil
		}
	}
	return nil, domain.ErrUserNotFound
}

func (m *mockUserRepository) FindByEmailInTenant(ctx context.Context, tenantID string, subdomain string, email string) (*domain.UserAccount, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if tenantID == "" && subdomain == "" {
		return nil, domain.ErrUserNotFound
	}
	email = strings.ToLower(strings.TrimSpace(email))
	for _, u := range m.users {
		if strings.ToLower(u.Email) != email {
			continue
		}
		if (tenantID != "" && u.TenantID == tenantID) || (tenantID == "" && strings.EqualFold(u.Subdomain, subdomain)) {
			return u, nil
		}
	}
	return nil, domain.ErrUserNotFound
}

func (m *mockUserRepository) Save(ctx context.Context, user *domain.UserAccount) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := strings.ToLower(user.Username)
	// Mirrors the UNIQUE(username) constraint on the real `users` table: an INSERT for a
	// different ID under an already-used username must fail, not silently overwrite.
	if existing, exists := m.users[key]; exists && existing.ID != user.ID {
		return fmt.Errorf("unique constraint violation on users.username: %s", user.Username)
	}
	m.users[key] = user
	return nil
}

func (m *mockUserRepository) Update(ctx context.Context, user *domain.UserAccount) error {
	return m.Save(ctx, user)
}

func (m *mockUserRepository) ListByTenant(ctx context.Context, tenantID string, offset, limit int) ([]*domain.UserAccount, int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.UserAccount
	for _, u := range m.users {
		if tenantID == "" || u.TenantID == tenantID {
			list = append(list, u)
		}
	}
	return list, int64(len(list)), nil
}

// mockAuditLogRepository is a test-scoped mock implementation of domain.AuditLogRepository
type mockAuditLogRepository struct {
	mu   sync.RWMutex
	logs []*domain.AuditLog
}

func newMockAuditLogRepository() *mockAuditLogRepository {
	return &mockAuditLogRepository{logs: make([]*domain.AuditLog, 0)}
}

func (m *mockAuditLogRepository) Record(ctx context.Context, log *domain.AuditLog) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logs = append(m.logs, log)
	return nil
}

func (m *mockAuditLogRepository) ListByTenant(ctx context.Context, tenantID string, offset, limit int) ([]*domain.AuditLog, int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.AuditLog
	for _, l := range m.logs {
		if tenantID == "" || l.TenantID == tenantID {
			list = append(list, l)
		}
	}
	return list, int64(len(list)), nil
}

const greenwoodTenant = "tenant-greenwood-uuid-001"

type resetRequest struct {
	userID      string
	urlTemplate string
}

type passwordSet struct {
	userID          string
	code            string
	currentPassword string
	newPassword     string
}

func (m *mockIdentityClient) RequestPasswordReset(ctx context.Context, userID string, urlTemplate string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.requestResetErr != nil {
		return m.requestResetErr
	}
	m.resetRequests = append(m.resetRequests, resetRequest{userID: userID, urlTemplate: urlTemplate})
	return nil
}

func (m *mockIdentityClient) SetPasswordWithCode(ctx context.Context, userID string, code string, newPassword string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.setPasswordErr != nil {
		return m.setPasswordErr
	}
	m.passwordSets = append(m.passwordSets, passwordSet{userID: userID, code: code, newPassword: newPassword})
	return nil
}

func (m *mockIdentityClient) ChangePassword(ctx context.Context, userID string, currentPassword string, newPassword string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.changePasswordErr != nil {
		return m.changePasswordErr
	}
	m.passwordSets = append(m.passwordSets, passwordSet{userID: userID, currentPassword: currentPassword, newPassword: newPassword})
	return nil
}

func (m *mockIdentityClient) resets() []resetRequest {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]resetRequest(nil), m.resetRequests...)
}

type passwordFixture struct {
	svc    *service.AuthService
	idp    *mockIdentityClient
	users  *mockUserRepository
	audits *mockAuditLogRepository
	outbox *mockOutboxAppender
}

func newPasswordFixture(t *testing.T, cfg *config.Config) *passwordFixture {
	t.Helper()
	if cfg == nil {
		cfg = &config.Config{}
	}
	f := &passwordFixture{
		idp:    newMockIdentityClient(),
		users:  newMockUserRepository(),
		audits: newMockAuditLogRepository(),
		outbox: &mockOutboxAppender{},
	}
	f.svc = service.NewAuthServiceWithClient(cfg, f.idp, testTokenVerifier{}, f.users, f.audits, &mockTxRunner{repo: f.users}, f.outbox)
	return f
}

const policyTenant = "tenant-greenwood-uuid-001"

// fakePolicies stands in for tenant-service.
type fakePolicies struct {
	policies tenantclient.Policies
	err      error
}

func (f *fakePolicies) GetPolicies(ctx context.Context, tenantID string) (*tenantclient.Policies, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &f.policies, nil
}

// fakeGuardians stands in for member-service, knowing one child.
type fakeGuardians struct {
	mu     sync.Mutex
	linked []string
	err    error
}

func (f *fakeGuardians) VerifyGuardianClaim(ctx context.Context, schoolID string, admission string, birth string, email string) (string, bool, error) {
	if f.err != nil {
		return "", false, f.err
	}
	if schoolID == policyTenant && admission == "ADM-1" && birth == "2012-05-01" && email == "parent@example.com" {
		return "student-1", true, nil
	}
	return "", false, nil
}

func (f *fakeGuardians) LinkGuardianUser(ctx context.Context, schoolID string, studentID string, email string, userID string, first string, last string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.linked = append(f.linked, schoolID+"/"+studentID+"/"+userID)
	return nil
}

// fakeMailer records the registration emails sent.
type fakeMailer struct {
	sent    chan mailer.Message
	tenants chan string
}

func (f *fakeMailer) SendForTenant(ctx context.Context, tenantID string, msg mailer.Message) error {
	f.tenants <- tenantID
	f.sent <- msg
	return nil
}

type policyFixture struct {
	*passwordFixture
	policies  *fakePolicies
	guardians *fakeGuardians
	mail      *fakeMailer
}

func newPolicyFixture(t *testing.T, policies tenantclient.Policies) *policyFixture {
	t.Helper()
	f := &policyFixture{
		passwordFixture: newPasswordFixture(t, &config.Config{
			Auth: config.AuthConfig{SealingKey: "policy-test-auth-sealing-key"},
		}),
		policies:  &fakePolicies{policies: policies},
		guardians: &fakeGuardians{},
		mail:      &fakeMailer{sent: make(chan mailer.Message, 4), tenants: make(chan string, 4)},
	}
	f.svc.UseAccessPolicies(f.policies, f.guardians, f.mail)
	return f
}

// addStaff seeds a local user the mock IdP's login resolves to ("kc-<username>").
func (f *policyFixture) addUser(t *testing.T, username string, role rbac.Role) *domain.UserAccount {
	t.Helper()
	user := &domain.UserAccount{ID: "usr-" + username, ExternalID: "kc-" + username, TenantID: policyTenant, Username: username, Email: username + "@school.edu", Role: role}
	if err := f.users.Save(context.Background(), user); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	return user
}

// zitadelLikeIdP issues tokens shaped like real Zitadel access tokens: a sub and project roles,
// but no username, email or tenant claims. That is why a first-login user has to be synced from
// the IdP rather than built from the token. The password-flow methods come from the embedded mock.
type zitadelLikeIdP struct {
	*mockIdentityClient
	mu       sync.Mutex
	users    map[string]map[string]any    // userId -> GetUser result
	metadata map[string]map[string]string // userId -> metadata
	getErr   error
	getCalls int
}

func newZitadelLikeIdP() *zitadelLikeIdP {
	return &zitadelLikeIdP{
		mockIdentityClient: newMockIdentityClient(),
		users:              map[string]map[string]any{},
		metadata:           map[string]map[string]string{},
	}
}

func (z *zitadelLikeIdP) addUser(id string, username string, email string, displayName string, metadata map[string]string) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.users[id] = map[string]any{
		"userId":   id,
		"username": username,
		"human": map[string]any{
			"profile": map[string]any{"displayName": displayName},
			"email":   map[string]any{"email": email},
		},
	}
	z.metadata[id] = metadata
}

func (z *zitadelLikeIdP) tokenFor(userID string) *iamclaims.TokenResponse {
	claims := jwt.MapClaims{"sub": userID, "urn:zitadel:iam:org:project:roles": map[string]any{"TEACHER": map[string]any{"org": "x"}}}
	signed, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("test-mock-secret-key-123456789012"))
	return &iamclaims.TokenResponse{AccessToken: signed, RefreshToken: "refresh-" + userID, ExpiresIn: 3600, TokenType: "Bearer"}
}

// LoginDirectGrant accepts any non-empty password for a known username, whatever the IdP holds.
func (z *zitadelLikeIdP) LoginDirectGrant(ctx context.Context, username string, password string) (*iamclaims.TokenResponse, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	for id, u := range z.users {
		if u["username"] == username && password != "" {
			return z.tokenFor(id), nil
		}
	}
	return nil, iamclaims.ErrInvalidCredentials
}

func (z *zitadelLikeIdP) RevokeToken(context.Context, string) error {
	return nil
}

// RefreshToken expects tokens of the form "refresh-<userId>".
func (z *zitadelLikeIdP) RefreshToken(ctx context.Context, refreshToken string) (*iamclaims.TokenResponse, error) {
	var id string
	if _, err := fmt.Sscanf(refreshToken, "refresh-%s", &id); err != nil {
		return nil, errors.New("invalid refresh token")
	}
	return z.tokenFor(id), nil
}

func (z *zitadelLikeIdP) GetUser(ctx context.Context, userID string) (map[string]any, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.getCalls++
	if z.getErr != nil {
		return nil, z.getErr
	}
	u, ok := z.users[userID]
	if !ok {
		return nil, fmt.Errorf("user %s: 404", userID)
	}
	return u, nil
}

func (z *zitadelLikeIdP) GetUserMetadata(ctx context.Context, userID string) (map[string]string, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.metadata[userID], nil
}

func (z *zitadelLikeIdP) calls() int {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.getCalls
}

var oakridgeTeacherMeta = map[string]string{"tenant_id": "tenant-oakridge-uuid-002", "tenant_subdomain": "oakridge", "role": "TEACHER"}

// loginHintFromReset resets alex.student's password and returns the login hint the event carried.
func loginHintFromReset(t *testing.T, f *passwordFixture) string {
	t.Helper()
	err := f.svc.ResetPassword(context.Background(), greenwoodTenant, "", service.ResetPasswordDTO{
		UserID: "kc-student-uuid-004", Code: "ABC123", NewPassword: "N3w-Passw0rd!",
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	events := f.outbox.events()
	var payload domain.UserPasswordChangedPayload
	if err := json.Unmarshal(events[len(events)-1].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.LoginHint == "" {
		t.Fatal("password-changed event has no login hint")
	}
	return payload.LoginHint
}

// failingIdP fails every login with err, however the caller reaches it.
type failingIdP struct {
	*mockIdentityClient
	err error
}

func (f *failingIdP) LoginDirectGrant(context.Context, string, string) (*iamclaims.TokenResponse, error) {
	return nil, f.err
}

type rejectingVerifier struct{}

func (rejectingVerifier) Verify(context.Context, string) (*iamclaims.TokenClaims, error) {
	return nil, errors.New("signature is invalid")
}

// newPasswordApp mounts the auth routes behind a stand-in for UserIdentityMiddleware that copies
// X-* test headers into Locals, as the real middleware does with the gateway's forwarded headers.
func newPasswordApp(t *testing.T) (*fiber.App, *passwordFixture) {
	t.Helper()
	f := newPasswordFixture(t, nil)
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		for header, local := range map[string]string{
			"X-Tenant-ID": "tenant_id", "X-Tenant-Subdomain": "tenant_subdomain",
			"X-User-ID": "user_id", "X-User-Role": "user_role",
		} {
			if v := c.Get(header); v != "" {
				c.Locals(local, v)
			}
		}
		if v := c.Get("X-Test-Custom-Permissions"); v != "" {
			c.Locals("custom_permissions", strings.Split(v, ","))
		}
		return c.Next()
	})
	handler.NewAuthHandler(f.svc).RegisterRoutes(app.Group("/api/v1"))
	return app, f
}

func doJSON(t *testing.T, app *fiber.App, path string, body string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var decoded map[string]any
	_ = json.Unmarshal(raw, &decoded)
	return resp.StatusCode, decoded
}

func TestForgotPasswordHandler_SameResponseForKnownAndUnknownEmails(t *testing.T) {
	app, f := newPasswordApp(t)
	tenant := map[string]string{"X-Tenant-ID": greenwoodTenant}

	knownStatus, known := doJSON(t, app, "/api/v1/auth/forgot-password", `{"email":"principal@greenwood.edu"}`, tenant)
	unknownStatus, unknown := doJSON(t, app, "/api/v1/auth/forgot-password", `{"email":"ghost@greenwood.edu"}`, tenant)

	if knownStatus != fiber.StatusAccepted || unknownStatus != fiber.StatusAccepted {
		t.Fatalf("statuses = %d/%d, want 202/202", knownStatus, unknownStatus)
	}
	if fmt.Sprint(known) != fmt.Sprint(unknown) {
		t.Errorf("responses differ, which reveals whether the email exists:\n%v\n%v", known, unknown)
	}
	if len(f.idp.resets()) != 1 {
		t.Errorf("reset emails = %d, want 1 (known email only)", len(f.idp.resets()))
	}
}

func TestPasswordHandlers_StatusCodes(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		body       string
		headers    map[string]string
		setup      func(f *passwordFixture)
		wantStatus int
	}{
		{name: "forgot: malformed json", path: "/api/v1/auth/forgot-password", body: `{`, wantStatus: fiber.StatusBadRequest},
		{name: "forgot: missing email", path: "/api/v1/auth/forgot-password", body: `{}`, wantStatus: fiber.StatusBadRequest},

		{name: "reset: success", path: "/api/v1/auth/reset-password", body: `{"user_id":"kc-student-uuid-004","code":"ABC","new_password":"N3w-Passw0rd!"}`, headers: map[string]string{"X-Tenant-ID": greenwoodTenant}, wantStatus: fiber.StatusOK},
		{name: "reset: missing fields", path: "/api/v1/auth/reset-password", body: `{"user_id":"kc-student-uuid-004"}`, wantStatus: fiber.StatusBadRequest},
		{name: "reset: bad code", path: "/api/v1/auth/reset-password", body: `{"user_id":"kc-student-uuid-004","code":"BAD","new_password":"N3w-Passw0rd!"}`,
			setup: func(f *passwordFixture) {
				f.idp.setPasswordErr = fmt.Errorf("w: %w", iamclaims.ErrInvalidVerificationCode)
			}, wantStatus: fiber.StatusBadRequest},
		{name: "reset: weak password", path: "/api/v1/auth/reset-password", body: `{"user_id":"kc-student-uuid-004","code":"ABC","new_password":"weak"}`,
			setup: func(f *passwordFixture) {
				f.idp.setPasswordErr = fmt.Errorf("w: %w", iamclaims.ErrPasswordPolicyViolation)
			}, wantStatus: fiber.StatusBadRequest},
		{name: "reset: IdP outage is a 500", path: "/api/v1/auth/reset-password", body: `{"user_id":"kc-student-uuid-004","code":"ABC","new_password":"N3w-Passw0rd!"}`,
			setup: func(f *passwordFixture) { f.idp.setPasswordErr = fmt.Errorf("zitadel unreachable") }, wantStatus: fiber.StatusInternalServerError},

		{name: "change: unauthenticated", path: "/api/v1/auth/me/password", body: `{"current_password":"a","new_password":"b"}`, wantStatus: fiber.StatusUnauthorized},
		{name: "change: success", path: "/api/v1/auth/me/password", body: `{"current_password":"old","new_password":"N3w-Passw0rd!"}`, headers: map[string]string{"X-User-ID": "usr-greenwood-teacher-003"}, wantStatus: fiber.StatusOK},
		{name: "change: wrong current password", path: "/api/v1/auth/me/password", body: `{"current_password":"bad","new_password":"N3w-Passw0rd!"}`, headers: map[string]string{"X-User-ID": "usr-greenwood-teacher-003"},
			setup: func(f *passwordFixture) {
				f.idp.changePasswordErr = fmt.Errorf("w: %w", iamclaims.ErrInvalidCurrentPassword)
			}, wantStatus: fiber.StatusBadRequest},

		{name: "admin: no permission", path: "/api/v1/auth/users/usr-greenwood-teacher-003/password-reset", headers: map[string]string{"X-User-ID": "usr-greenwood-student-004", "X-User-Role": "STUDENT", "X-Tenant-ID": greenwoodTenant}, wantStatus: fiber.StatusForbidden},
		{name: "admin: same school", path: "/api/v1/auth/users/usr-greenwood-teacher-003/password-reset", headers: map[string]string{"X-User-ID": "usr-greenwood-admin-002", "X-User-Role": "SCHOOL_ADMIN", "X-Tenant-ID": greenwoodTenant}, wantStatus: fiber.StatusAccepted},
		{name: "admin: other school", path: "/api/v1/auth/users/usr-greenwood-teacher-003/password-reset", headers: map[string]string{"X-User-ID": "oak-admin", "X-User-Role": "SCHOOL_ADMIN", "X-Tenant-ID": "tenant-oakridge-uuid-002"}, wantStatus: fiber.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, f := newPasswordApp(t)
			if tt.setup != nil {
				tt.setup(f)
			}
			status, body := doJSON(t, app, tt.path, tt.body, tt.headers)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %v)", status, tt.wantStatus, body)
			}
			if status == fiber.StatusInternalServerError && strings.Contains(fmt.Sprint(body), "zitadel") {
				t.Errorf("500 response leaks IdP details: %v", body)
			}
		})
	}
}

func getJSON(t *testing.T, app *fiber.App, path string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var decoded map[string]any
	_ = json.Unmarshal(raw, &decoded)
	return resp.StatusCode, decoded
}

func TestProvisionUser_ScopedToOperator(t *testing.T) {
	const schoolA = "tenant-school-a"
	admin := map[string]string{"X-User-ID": "usr-admin", "X-User-Role": "SCHOOL_ADMIN", "X-Tenant-ID": schoolA, "X-Tenant-Subdomain": "school-a"}

	tests := []struct {
		name       string
		headers    map[string]string
		body       string
		wantStatus int
		wantTenant string
	}{
		{name: "school admin can't create a super admin", headers: admin, body: `{"username":"evil","email":"evil@x.edu","role":"SUPER_ADMIN"}`, wantStatus: 403},
		{name: "another tenant in the body is ignored", headers: admin, body: `{"username":"t1","email":"t1@x.edu","first_name":"T","last_name":"One","role":"TEACHER","tenant_id":"tenant-school-b","subdomain":"school-b"}`, wantStatus: 201, wantTenant: schoolA},
		{name: "admin without a tenant is rejected", headers: map[string]string{"X-User-ID": "usr-admin", "X-User-Role": "SCHOOL_ADMIN"}, body: `{"username":"t2","email":"t2@x.edu","role":"TEACHER"}`, wantStatus: 403},
		{name: "teacher can't provision", headers: map[string]string{"X-User-ID": "usr-t", "X-User-Role": "TEACHER", "X-Tenant-ID": schoolA}, body: `{"username":"t3","email":"t3@x.edu","role":"TEACHER"}`, wantStatus: 403},
		{name: "teacher with a member:write grant can create a teacher", headers: map[string]string{"X-User-ID": "usr-t", "X-User-Role": "TEACHER", "X-Tenant-ID": schoolA, "X-Test-Custom-Permissions": "member:write"}, body: `{"username":"t5","email":"t5@x.edu","first_name":"T","last_name":"Five","role":"TEACHER"}`, wantStatus: 201, wantTenant: schoolA},
		{name: "teacher with a member:write grant can't create a school admin", headers: map[string]string{"X-User-ID": "usr-t", "X-User-Role": "TEACHER", "X-Tenant-ID": schoolA, "X-Test-Custom-Permissions": "member:write"}, body: `{"username":"evil2","email":"evil2@x.edu","first_name":"E","last_name":"Vil","password":"Str0ng!Passw0rd","role":"SCHOOL_ADMIN"}`, wantStatus: 403},
		{name: "school admin can create a school admin", headers: admin, body: `{"username":"a2","email":"a2@x.edu","first_name":"A","last_name":"Two","role":"SCHOOL_ADMIN"}`, wantStatus: 201, wantTenant: schoolA},
		{name: "super admin chooses the tenant", headers: map[string]string{"X-User-ID": "usr-root", "X-User-Role": "SUPER_ADMIN"}, body: `{"username":"t4","email":"t4@x.edu","first_name":"T","last_name":"Four","password":"Str0ng!Passw0rd","role":"SCHOOL_ADMIN","tenant_id":"tenant-school-b"}`, wantStatus: 201, wantTenant: "tenant-school-b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, _ := newPasswordApp(t)
			status, body := doJSON(t, app, "/api/v1/auth/users", tt.body, tt.headers)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body: %v)", status, tt.wantStatus, body)
			}
			if tt.wantTenant != "" {
				data, _ := body["data"].(map[string]any)
				if data["tenant_id"] != tt.wantTenant {
					t.Errorf("tenant = %v, want %s", data["tenant_id"], tt.wantTenant)
				}
			}
		})
	}
}

func TestGrantPermissions_ScopedToOperator(t *testing.T) {
	const schoolA = "tenant-greenwood-uuid-001"
	admin := map[string]string{"X-User-ID": "usr-admin", "X-User-Role": "SCHOOL_ADMIN", "X-Tenant-ID": schoolA}
	other := map[string]string{"X-User-ID": "usr-admin", "X-User-Role": "SCHOOL_ADMIN", "X-Tenant-ID": "tenant-other"}
	teacher := map[string]string{"X-User-ID": "usr-t", "X-User-Role": "TEACHER", "X-Tenant-ID": schoolA, "X-Test-Custom-Permissions": "settings:write"}

	tests := []struct {
		name       string
		headers    map[string]string
		body       string
		wantStatus int
	}{
		{name: "permission a school admin holds", headers: admin, body: `{"permissions":["attendance:write"]}`, wantStatus: 200},
		{name: "platform permission is refused", headers: admin, body: `{"permissions":["tenant:delete"]}`, wantStatus: 403},
		{name: "user of another school is not found", headers: other, body: `{"permissions":["attendance:write"]}`, wantStatus: 404},
		{name: "teacher with a settings:write grant can pass on what they hold", headers: teacher, body: `{"permissions":["attendance:write","settings:write"]}`, wantStatus: 200},
		{name: "teacher with a settings:write grant can't grant what they lack", headers: teacher, body: `{"permissions":["member:write"]}`, wantStatus: 403},
		{name: "teacher with a settings:write grant can't grant a platform permission", headers: teacher, body: `{"permissions":["tenant:delete"]}`, wantStatus: 403},
		{name: "teacher without the grant can't reach the route", headers: map[string]string{"X-User-ID": "usr-t", "X-User-Role": "TEACHER", "X-Tenant-ID": schoolA}, body: `{"permissions":["attendance:write"]}`, wantStatus: 403},
		{name: "not even a super admin can grant a permission no route checks", headers: map[string]string{"X-User-ID": "usr-root", "X-User-Role": "SUPER_ADMIN"}, body: `{"permissions":["tenant:delete"]}`, wantStatus: 400},
		{name: "super admin can't grant an unknown permission", headers: map[string]string{"X-User-ID": "usr-root", "X-User-Role": "SUPER_ADMIN"}, body: `{"permissions":["wizard:fly"]}`, wantStatus: 400},
		{name: "a school admin can't grant academic:write, which only their role opens", headers: admin, body: `{"permissions":["academic:write"]}`, wantStatus: 400},
		{name: "a super admin can't grant academic:write either", headers: map[string]string{"X-User-ID": "usr-root", "X-User-Role": "SUPER_ADMIN"}, body: `{"permissions":["academic:write"]}`, wantStatus: 400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, f := newPasswordApp(t)
			if err := f.users.Save(context.Background(), &domain.UserAccount{ID: "usr-target", ExternalID: "ext-target", TenantID: schoolA, Username: "target", Email: "target@school.edu", Role: rbac.RoleTeacher}); err != nil {
				t.Fatalf("Save failed: %v", err)
			}
			status, body := doJSON(t, app, "/api/v1/auth/users/usr-target/permissions", tt.body, tt.headers)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body: %v)", status, tt.wantStatus, body)
			}
		})
	}
}

func TestResetUserMFA_AdminsOnly(t *testing.T) {
	const schoolA = "tenant-greenwood-uuid-001"
	tests := []struct {
		name    string
		headers map[string]string
		// wantForbidden is whether the route refuses before reaching the handler.
		wantForbidden bool
	}{
		{name: "school admin", headers: map[string]string{"X-User-ID": "usr-admin", "X-User-Role": "SCHOOL_ADMIN", "X-Tenant-ID": schoolA}},
		{name: "super admin", headers: map[string]string{"X-User-ID": "usr-root", "X-User-Role": "SUPER_ADMIN"}},
		{name: "teacher with a member:write grant", headers: map[string]string{"X-User-ID": "usr-t", "X-User-Role": "TEACHER", "X-Tenant-ID": schoolA, "X-Test-Custom-Permissions": "member:write"}, wantForbidden: true},
		{name: "teacher", headers: map[string]string{"X-User-ID": "usr-t", "X-User-Role": "TEACHER", "X-Tenant-ID": schoolA}, wantForbidden: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, f := newPasswordApp(t)
			if err := f.users.Save(context.Background(), &domain.UserAccount{ID: "usr-target", ExternalID: "ext-target", TenantID: schoolA, Username: "target", Email: "target@school.edu", Role: rbac.RoleTeacher}); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodDelete, "/api/v1/auth/users/usr-target/mfa", nil)
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			resp, err := app.Test(req, 5000)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if got := resp.StatusCode == http.StatusForbidden; got != tt.wantForbidden {
				t.Errorf("status = %d, want forbidden %v", resp.StatusCode, tt.wantForbidden)
			}
		})
	}
}

const idpDetail = `zitadel-api:8080 invalid_client "no active client"`

type refreshFailingIdP struct {
	*mockIdentityClient
	err error
}

func (r refreshFailingIdP) RefreshToken(context.Context, string) (*iamclaims.TokenResponse, error) {
	return nil, r.err
}

func assertNoIdPDetail(t *testing.T, body map[string]any) {
	t.Helper()
	message := fmt.Sprint(body["error"])
	for _, leak := range []string{"zitadel", "invalid_client", "token", "8080"} {
		if strings.Contains(strings.ToLower(message), leak) {
			t.Errorf("message %q leaks %q", message, leak)
		}
	}
}

func TestRefreshHandler_StatusCodes(t *testing.T) {
	t.Run("IdP outcomes", func(t *testing.T) {
		tests := []struct {
			name       string
			err        error
			wantStatus int
		}{
			{name: "a rejected token means sign in again", err: fmt.Errorf("%w: %s", iamclaims.ErrInvalidRefreshToken, idpDetail), wantStatus: fiber.StatusUnauthorized},
			{name: "an outage isn't the user's session expiring", err: errors.New(idpDetail), wantStatus: fiber.StatusInternalServerError},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				repo := newMockUserRepository()
				svc := service.NewAuthServiceWithClient(&config.Config{}, refreshFailingIdP{newMockIdentityClient(), tt.err}, testTokenVerifier{}, repo, newMockAuditLogRepository(), &mockTxRunner{repo: repo}, &mockOutboxAppender{})
				app := fiber.New()
				handler.NewAuthHandler(svc).RegisterRoutes(app.Group("/api/v1"))

				status, body := doJSON(t, app, "/api/v1/auth/refresh", `{"refresh_token":"old"}`, nil)
				if status != tt.wantStatus {
					t.Errorf("status = %d, want %d (body: %v)", status, tt.wantStatus, body)
				}
				assertNoIdPDetail(t, body)
			})
		}
	})
	t.Run("a token that doesn't verify is our problem, not an expired session", func(t *testing.T) {
		repo := newMockUserRepository()
		svc := service.NewAuthServiceWithClient(&config.Config{}, newMockIdentityClient(), rejectingVerifier{}, repo, newMockAuditLogRepository(), &mockTxRunner{repo: repo}, &mockOutboxAppender{})
		app := fiber.New()
		handler.NewAuthHandler(svc).RegisterRoutes(app.Group("/api/v1"))
		if status, body := doJSON(t, app, "/api/v1/auth/refresh", `{"refresh_token":"mock.refresh.sarah.teacher"}`, nil); status != fiber.StatusInternalServerError {
			t.Errorf("status = %d: %v", status, body)
		}
	})
	t.Run("a good token still works", func(t *testing.T) {
		repo := newMockUserRepository()
		svc := service.NewAuthServiceWithClient(&config.Config{}, newMockIdentityClient(), testTokenVerifier{}, repo, newMockAuditLogRepository(), &mockTxRunner{repo: repo}, &mockOutboxAppender{})
		app := fiber.New()
		handler.NewAuthHandler(svc).RegisterRoutes(app.Group("/api/v1"))
		if status, body := doJSON(t, app, "/api/v1/auth/refresh", `{"refresh_token":"mock.refresh.sarah.teacher"}`, nil); status != fiber.StatusOK {
			t.Errorf("status = %d: %v", status, body)
		}
	})
	t.Run("a good token of a suspended school is refused as sign-in refuses it", func(t *testing.T) {
		repo := newMockUserRepository()
		svc := service.NewAuthServiceWithClient(&config.Config{}, newMockIdentityClient(), testTokenVerifier{}, repo, newMockAuditLogRepository(), &mockTxRunner{repo: repo}, &mockOutboxAppender{})
		svc.UseSchoolStatus(suspendedSchools{})
		app := fiber.New()
		handler.NewAuthHandler(svc).RegisterRoutes(app.Group("/api/v1"))
		status, body := doJSON(t, app, "/api/v1/auth/refresh", `{"refresh_token":"mock.refresh.sarah.teacher"}`, nil)
		if status != fiber.StatusForbidden {
			t.Errorf("status = %d (%v), want 403", status, body)
		}
		if got, _ := body["error"].(string); got != domain.ErrSchoolSuspended.Error() {
			t.Errorf("error = %q, want %q", got, domain.ErrSchoolSuspended.Error())
		}
	})
}

func TestProvisionHandler_IdPRefusals(t *testing.T) {
	root := map[string]string{"X-User-ID": "usr-root", "X-User-Role": "SUPER_ADMIN"}
	const payload = `{"username":"new.user","email":"new@x.edu","first_name":"N","last_name":"U","password":"pw","role":"TEACHER","tenant_id":"t1"}`
	tests := []struct {
		name       string
		err        error
		wantStatus int
	}{
		{name: "weak password", err: fmt.Errorf("%w: %s", iamclaims.ErrPasswordPolicyViolation, idpDetail), wantStatus: fiber.StatusBadRequest},
		{name: "invalid details", err: fmt.Errorf("%w: %s", iamclaims.ErrInvalidUserDetails, idpDetail), wantStatus: fiber.StatusBadRequest},
		{name: "already exists", err: fmt.Errorf("%w: %s", iamclaims.ErrUserAlreadyExists, idpDetail), wantStatus: fiber.StatusConflict},
		{name: "an outage isn't the caller's fault", err: errors.New(idpDetail), wantStatus: fiber.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, f := newPasswordApp(t)
			f.idp.ensureUserErr = tt.err
			status, body := doJSON(t, app, "/api/v1/auth/users", payload, root)
			if status != tt.wantStatus {
				t.Errorf("status = %d, want %d (body: %v)", status, tt.wantStatus, body)
			}
			assertNoIdPDetail(t, body)
			if user, _ := f.users.FindByUsername(context.Background(), "new.user"); user != nil {
				t.Errorf("a refused user was saved: %+v", user)
			}
		})
	}
}

func TestAccessPolicyRoutes(t *testing.T) {
	f := newPolicyFixture(t, tenantclient.Policies{RequireStaff2FA: true})
	f.addUser(t, "teacher.a", rbac.RoleTeacher)
	f.idp.totpEnrolled["kc-teacher.a"] = true
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		if v := c.Get("X-Tenant-ID"); v != "" {
			c.Locals("tenant_id", v)
		}
		if v := c.Get("X-User-ID"); v != "" {
			c.Locals("user_id", v)
		}
		if v := c.Get("X-User-Role"); v != "" {
			c.Locals("user_role", v)
		}
		return c.Next()
	})
	handler.NewAuthHandler(f.svc).RegisterRoutes(app.Group("/api/v1"))

	status, body := doJSON(t, app, "/api/v1/auth/login", `{"username":"teacher.a","password":"Str0ng!Password"}`, nil)
	data, _ := body["data"].(map[string]any)
	challenge, _ := data["mfa_challenge"].(string)
	if status != 200 || challenge == "" || data["mfa_required"] != true || data["access_token"] != "" {
		t.Fatalf("login: status %d, data %v", status, data)
	}

	tests := []struct {
		name string
		path string
		body string
		want int
	}{
		{name: "wrong code", path: "/api/v1/auth/login/mfa", body: `{"challenge":"` + challenge + `","code":"000000"}`, want: 401},
		{name: "invalid challenge", path: "/api/v1/auth/login/mfa", body: `{"challenge":"x","code":"123456"}`, want: 401},
		{name: "enrolling when enrolled", path: "/api/v1/auth/login/mfa/enroll", body: `{"challenge":"` + challenge + `"}`, want: 409},
		{name: "right code", path: "/api/v1/auth/login/mfa", body: `{"challenge":"` + challenge + `","code":"123456"}`, want: 200},
		{name: "registration off", path: "/api/v1/auth/parent-registration", body: `{"admission_number":"A","date_of_birth":"2012-05-01","email":"a@b.c"}`, want: 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if status, body := doJSON(t, app, tt.path, tt.body, map[string]string{"X-Tenant-ID": policyTenant}); status != tt.want {
				t.Errorf("status = %d, want %d (%v)", status, tt.want, body)
			}
		})
	}
}

func TestParentRegistrationRoute_AcceptsOnlyJSON(t *testing.T) {
	f := newPolicyFixture(t, tenantclient.Policies{ParentSelfRegistration: true})
	app := fiber.New()
	app.Use(middleware.RequireJSON(nil)) // as in every service
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("tenant_id", policyTenant)
		return c.Next()
	})
	handler.NewAuthHandler(f.svc).RegisterRoutes(app.Group("/api/v1"))

	post := func(contentType string, body string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/parent-registration", strings.NewReader(body))
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	encode := func(contentType string, email string) string {
		fields := url.Values{"admission_number": {"ADM-1"}, "date_of_birth": {"2012-05-01"}, "email": {email}}
		switch contentType {
		case "application/x-www-form-urlencoded":
			return fields.Encode()
		case "multipart/form-data; boundary=b":
			body := ""
			for key := range fields {
				body += "--b\r\nContent-Disposition: form-data; name=\"" + key + "\"\r\n\r\n" + fields.Get(key) + "\r\n"
			}
			return body + "--b--\r\n"
		case "application/xml":
			return "<r><Email>" + email + "</Email></r>"
		}
		return `{"admission_number":"ADM-1","date_of_birth":"2012-05-01","email":"` + email + `"}`
	}

	const known, unknown = "parent@example.com", "nobody@example.com"
	for _, contentType := range []string{"", "application/x-www-form-urlencoded", "multipart/form-data; boundary=b", "application/xml", "text/plain",
		"text/json", "application/problem+json", "application/jsonx", "application/x-www-form-urlencoded; x=application/json", ";", "json"} {
		for _, email := range []string{known, unknown} {
			status, body := post(contentType, encode(contentType, email))
			if status != http.StatusUnsupportedMediaType || !strings.Contains(body, "Unsupported request format") {
				t.Errorf("%q for %s: %d %s", contentType, email, status, body)
			}
		}
		_, forKnown := post(contentType, encode(contentType, known))
		_, forUnknown := post(contentType, encode(contentType, unknown))
		if forKnown != forUnknown {
			t.Errorf("%q: the answers differ: %s / %s", contentType, forKnown, forUnknown)
		}
	}
	select {
	case msg := <-f.mail.sent:
		t.Errorf("a refused request sent an email to %s", msg.To)
	case <-time.After(100 * time.Millisecond):
	}

	for _, body := range []string{"", "{", `"text"`, "[]", `{"email":1}`, encode("application/json", known) + "x"} {
		if status, answer := post("application/json", body); status != http.StatusBadRequest || !strings.Contains(answer, "Invalid request payload") {
			t.Errorf("body %q: %d %s", body, status, answer)
		}
	}

	// The refusal comes first, also at a school where registration is off.
	f.policies.policies.ParentSelfRegistration = false
	if status, _ := post("application/x-www-form-urlencoded", ""); status != http.StatusBadRequest {
		t.Errorf("registration off: form refused with %d, want 400", status)
	}
	f.policies.policies.ParentSelfRegistration = true

	for _, contentType := range []string{"application/json", "application/json; charset=utf-8", "Application/JSON", "application/json;charset=UTF-8",
		"application/json; charset", "application/json;"} {
		status, body := post(contentType, encode(contentType, known))
		otherStatus, otherBody := post(contentType, encode(contentType, unknown))
		if status != http.StatusAccepted || otherStatus != status || otherBody != body {
			t.Errorf("%q: %d %s / %d %s", contentType, status, body, otherStatus, otherBody)
		}
		select {
		case <-f.mail.sent:
		case <-time.After(5 * time.Second):
			t.Fatalf("%q: no email left", contentType)
		}
		<-f.mail.tenants
	}
}

// A body that needs no token is decoded into strings, numbers and booleans only: a slice or a map would
// cost far more than the bytes that fill it.
func TestPublicRoutes_BodiesHoldNoSliceOrMap(t *testing.T) {
	for _, body := range []any{service.LoginRequestDTO{}, service.MFALoginDTO{}, service.MFAEnrollDTO{}, service.RefreshTokenDTO{}, service.ForgotPasswordDTO{}, service.ResetPasswordDTO{},
		service.RequestParentRegistrationDTO{}, service.ConfirmParentRegistrationDTO{}, service.LoginHintDTO{}} {
		kind := reflect.TypeOf(body)
		for i := range kind.NumField() {
			switch field := kind.Field(i); field.Type.Kind() {
			case reflect.String, reflect.Bool, reflect.Int, reflect.Int64:
			default:
				t.Errorf("%s.%s is a %s", kind.Name(), field.Name, field.Type)
			}
		}
	}
}

func TestGetCurrentUserHandler_SyncsNewUser(t *testing.T) {
	idp := newZitadelLikeIdP()
	idp.addUser("zid-906", "sam.new", "sam@oakridge.edu", "Sam New", oakridgeTeacherMeta)
	repo := newMockUserRepository()
	svc := newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		if v := c.Get("X-User-ID"); v != "" {
			c.Locals("user_id", v)
		}
		return c.Next()
	})
	handler.NewAuthHandler(svc).RegisterRoutes(app.Group("/api/v1"))

	tests := []struct {
		name       string
		userID     string
		wantStatus int
		wantName   string
	}{
		{name: "new IdP user", userID: "zid-906", wantStatus: 200, wantName: "Sam New"},
		{name: "same user again", userID: "zid-906", wantStatus: 200, wantName: "Sam New"},
		{name: "unknown user", userID: "zid-ghost", wantStatus: 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := getJSON(t, app, "/api/v1/auth/me", map[string]string{"X-User-ID": tt.userID})
			if status != tt.wantStatus {
				t.Fatalf("status = %d (%v), want %d", status, body, tt.wantStatus)
			}
			if tt.wantName != "" {
				data, _ := body["data"].(map[string]any)
				if data["full_name"] != tt.wantName {
					t.Errorf("data = %v", data)
				}
			}
		})
	}
	if idp.calls() != 2 { // one sync for zid-906, one failed lookup for zid-ghost
		t.Errorf("GetUser calls = %d, want 2", idp.calls())
	}
}

// TestGetCurrentUserHandler_IgnoresRawUserIDHeader: the handler takes the caller's ID only from
// c.Locals (set by the identity middleware), never straight from an X-User-ID header or an
// unverified bearer token.
func TestGetCurrentUserHandler_IgnoresRawUserIDHeader(t *testing.T) {
	idp := newZitadelLikeIdP()
	svc := newAuthServiceForTest(&config.Config{}, idp, newMockUserRepository(), newMockAuditLogRepository())
	app := fiber.New() // no middleware: nothing sets c.Locals("user_id")
	handler.NewAuthHandler(svc).RegisterRoutes(app.Group("/api/v1"))

	tests := []struct {
		name       string
		headers    map[string]string
		wantStatus int
	}{
		{name: "existing user's ID in header", headers: map[string]string{"X-User-ID": "kc-teacher-uuid-003"}, wantStatus: 401},
		{name: "unverified bearer token", headers: map[string]string{"Authorization": "Bearer " + newZitadelLikeIdP().tokenFor("kc-teacher-uuid-003").AccessToken}, wantStatus: 401},
		{name: "no identity at all", headers: nil, wantStatus: 401},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if status, body := getJSON(t, app, "/api/v1/auth/me", tt.headers); status != tt.wantStatus {
				t.Errorf("status = %d (%v), want %d", status, body, tt.wantStatus)
			}
		})
	}
	if idp.calls() != 0 {
		t.Errorf("GetUser calls = %d, want 0", idp.calls())
	}
}

func TestLoginHintHandler(t *testing.T) {
	app, f := newPasswordApp(t)
	hint := loginHintFromReset(t, f)
	tenant := map[string]string{"X-Tenant-ID": greenwoodTenant}

	status, body := getJSON(t, app, "/api/v1/auth/login-hint?token="+hint, tenant)
	if status != 200 {
		t.Fatalf("status = %d (%v)", status, body)
	}
	data, _ := body["data"].(map[string]any)
	if data["email"] != "alex.morgan@student.greenwood.edu" {
		t.Errorf("data = %v", data)
	}
	if len(data) != 1 {
		t.Errorf("response exposes more than the email: %v", data)
	}

	for _, target := range []string{"/api/v1/auth/login-hint?token=bogus", "/api/v1/auth/login-hint"} {
		if status, _ := getJSON(t, app, target, tenant); status != 404 {
			t.Errorf("%s: status = %d, want 404", target, status)
		}
	}
	if status, _ := getJSON(t, app, "/api/v1/auth/login-hint?token="+hint, map[string]string{"X-Tenant-ID": "tenant-oakridge-uuid-002"}); status != 404 {
		t.Errorf("other school's site resolved the hint: %d", status)
	}
}

// suspendedSchools answers every school as suspended.
type suspendedSchools struct{}

func (suspendedSchools) GetStatus(_ context.Context, tenantID string) (*tenantclient.Status, error) {
	return &tenantclient.Status{ID: tenantID, Status: "SUSPENDED"}, nil
}

func TestLoginHandler_StatusCodes(t *testing.T) {
	outage := errors.New("zitadel POST /v2/sessions failed (status 500)")
	tests := []struct {
		name       string
		idpErr     error
		locked     bool
		suspended  bool
		body       string
		wantStatus int
		wantError  string
	}{
		{name: "success", body: `{"username":"sarah.teacher","password":"TeacherSecret123!"}`, wantStatus: fiber.StatusOK},
		{name: "suspended school", suspended: true, body: `{"username":"sarah.teacher","password":"TeacherSecret123!"}`, wantStatus: fiber.StatusForbidden, wantError: domain.ErrSchoolSuspended.Error()},
		{name: "missing password", body: `{"username":"sarah.teacher"}`, wantStatus: fiber.StatusBadRequest, wantError: "Username and password are required"},
		{name: "wrong password", body: `{"username":"sarah.teacher","password":"WrongPassword1!"}`, wantStatus: fiber.StatusUnauthorized, wantError: domain.ErrInvalidCredentials.Error()},
		{name: "unknown user gets the same answer as a wrong password", body: `{"username":"ghost","password":"WrongPassword1!"}`, wantStatus: fiber.StatusUnauthorized, wantError: domain.ErrInvalidCredentials.Error()},
		{name: "locked account", locked: true, body: `{"username":"sarah.teacher","password":"TeacherSecret123!"}`, wantStatus: fiber.StatusUnauthorized, wantError: domain.ErrAccountLocked.Error()},
		{name: "IdP outage hides the details", idpErr: outage, body: `{"username":"sarah.teacher","password":"TeacherSecret123!"}`, wantStatus: fiber.StatusInternalServerError, wantError: "Sign-in is temporarily unavailable. Please try again shortly."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMockUserRepository()
			if tt.locked {
				user, err := repo.FindByUsername(context.Background(), "sarah.teacher")
				if err != nil {
					t.Fatal(err)
				}
				user.IsLocked = true
				if err := repo.Update(context.Background(), user); err != nil {
					t.Fatal(err)
				}
			}
			var idp service.IdentityClient = newMockIdentityClient()
			if tt.idpErr != nil {
				idp = &failingIdP{newMockIdentityClient(), tt.idpErr}
			}
			svc := newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())
			if tt.suspended {
				svc.UseSchoolStatus(suspendedSchools{})
			}
			app := fiber.New()
			handler.NewAuthHandler(svc).RegisterRoutes(app.Group("/api/v1"))

			status, body := doJSON(t, app, "/api/v1/auth/login", tt.body, nil)
			if status != tt.wantStatus {
				t.Fatalf("status = %d (%v), want %d", status, body, tt.wantStatus)
			}
			if got, _ := body["error"].(string); got != tt.wantError {
				t.Errorf("error = %q, want %q", got, tt.wantError)
			}
			if strings.Contains(strings.ToLower(fmt.Sprint(body)), "zitadel") {
				t.Errorf("response leaks IdP details: %v", body)
			}
		})
	}
}

type logoutHandlerMockIdP struct {
	*mockIdentityClient
	mu        sync.Mutex
	revoked   []string
	revokeErr error
}

func (l *logoutHandlerMockIdP) RevokeToken(_ context.Context, refreshToken string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.revokeErr != nil {
		return l.revokeErr
	}
	l.revoked = append(l.revoked, refreshToken)
	return nil
}

// IntrospectToken answers as Zitadel does for this public client: introspection needs an
// authenticated API client, so it is refused.
func (l *logoutHandlerMockIdP) IntrospectToken(context.Context, string) (string, bool, error) {
	return "", false, errors.New(`zitadel introspect request failed (status 400): {"error":"invalid_client","error_description":"client must be authenticated"}`)
}

// handlerTokenOwners is an in-memory domain.RefreshTokenOwnerRepository keyed by token hash.
type handlerTokenOwners struct {
	mu     sync.Mutex
	byHash map[string]string
}

func ownersOf(ownerByToken map[string]string) *handlerTokenOwners {
	o := &handlerTokenOwners{byHash: map[string]string{}}
	for token, owner := range ownerByToken {
		sum := sha256.Sum256([]byte(token))
		o.byHash[hex.EncodeToString(sum[:])] = owner
	}
	return o
}

func (o *handlerTokenOwners) Record(_ context.Context, tokenHash string, externalID string, _ time.Time, _ time.Time) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, known := o.byHash[tokenHash]; !known {
		o.byHash[tokenHash] = externalID
	}
	return nil
}

func (o *handlerTokenOwners) FindOwner(_ context.Context, tokenHash string) (string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	owner, ok := o.byHash[tokenHash]
	if !ok {
		return "", domain.ErrRefreshTokenOwnerUnknown
	}
	return owner, nil
}

func signLogoutBearer(t *testing.T, userID string) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, iamclaims.TokenClaims{UserID: userID})
	signed, err := tok.SignedString([]byte("test-mock-secret-key-123456789012"))
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return "Bearer " + signed
}

func TestAuthHandler_Logout(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		body        string
		bearer      string
		revokeErr   error
		wantStatus  int
		wantRevoked int
	}{
		{
			name:       "missing refresh_token returns 400",
			body:       `{}`,
			wantStatus: fiber.StatusBadRequest,
		},
		{
			name:        "valid refresh_token without bearer returns 204",
			body:        `{"refresh_token":"rt-alice"}`,
			wantStatus:  fiber.StatusNoContent,
			wantRevoked: 1,
		},
		{
			name:        "matching bearer returns 204",
			body:        `{"refresh_token":"rt-alice"}`,
			bearer:      signLogoutBearer(t, "user-alice"),
			wantStatus:  fiber.StatusNoContent,
			wantRevoked: 1,
		},
		{
			name:        "mismatched bearer returns 403 and does not revoke",
			body:        `{"refresh_token":"rt-alice"}`,
			bearer:      signLogoutBearer(t, "user-bob"),
			wantStatus:  fiber.StatusForbidden,
			wantRevoked: 0,
		},
		{
			name:        "bearer with a token of unknown owner returns 403 and does not revoke",
			body:        `{"refresh_token":"rt-carol"}`,
			bearer:      signLogoutBearer(t, "user-alice"),
			wantStatus:  fiber.StatusForbidden,
			wantRevoked: 0,
		},
		{
			name:       "IdP unreachable returns 503",
			body:       `{"refresh_token":"rt-alice"}`,
			revokeErr:  errors.New("connection refused"),
			wantStatus: fiber.StatusServiceUnavailable,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			idp := &logoutHandlerMockIdP{mockIdentityClient: newMockIdentityClient(), revokeErr: tt.revokeErr}
			svc := newAuthServiceForTest(&config.Config{}, idp, newMockUserRepository(), newMockAuditLogRepository())
			svc.UseRefreshTokenOwners(ownersOf(map[string]string{"rt-alice": "user-alice"}))
			app := fiber.New()
			handler.NewAuthHandler(svc).RegisterRoutes(app.Group("/api/v1"))

			var headers map[string]string
			if tt.bearer != "" {
				headers = map[string]string{"Authorization": tt.bearer}
			}
			status, _ := doJSON(t, app, "/api/v1/auth/logout", tt.body, headers)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d", status, tt.wantStatus)
			}
			if len(idp.revoked) != tt.wantRevoked {
				t.Fatalf("revoked = %d, want %d", len(idp.revoked), tt.wantRevoked)
			}
		})
	}
}
