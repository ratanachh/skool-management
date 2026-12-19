package service_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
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

	// Session/revocation tracking (see security_policy_test.go).
	revokedTokens []string
	authTime      int64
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

func (m *mockIdentityClient) RevokeToken(_ context.Context, token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.revokedTokens = append(m.revokedTokens, token)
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
		AuthTime:        m.authTime,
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

func TestDirectGrantLoginAndAuditTrail(t *testing.T) {
	cfg := &config.Config{}
	identityClient := newMockIdentityClient()
	userRepo := newMockUserRepository()
	auditRepo := newMockAuditLogRepository()
	authSvc := newAuthServiceForTest(cfg, identityClient, userRepo, auditRepo)
	ctx := context.Background()

	tests := []struct {
		name      string
		req       service.LoginRequestDTO
		wantErr   bool
		checkRole rbac.Role
	}{
		{
			name: "login with seeded teacher account",
			req: service.LoginRequestDTO{
				Username:  "sarah.teacher",
				Password:  "TeacherSecret123!",
				TenantID:  "tenant-greenwood-uuid-001",
				Subdomain: "greenwood",
			},
			wantErr:   false,
			checkRole: rbac.RoleTeacher,
		},
		{
			name: "login with seeded student account",
			req: service.LoginRequestDTO{
				Username:  "alex.student",
				Password:  "StudentSecret123!",
				TenantID:  "tenant-greenwood-uuid-001",
				Subdomain: "greenwood",
			},
			wantErr:   false,
			checkRole: rbac.RoleStudent,
		},
		{
			name: "empty credentials rejection",
			req: service.LoginRequestDTO{
				Username: "",
				Password: "",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := authSvc.LoginWithDirectGrant(ctx, tt.req, "127.0.0.1", "Mozilla/5.0")
			if (err != nil) != tt.wantErr {
				t.Fatalf("LoginWithDirectGrant() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && resp != nil {
				if resp.User.Role != tt.checkRole {
					t.Errorf("Expected user role %s, got %s", tt.checkRole, resp.User.Role)
				}
				if resp.AccessToken == "" {
					t.Errorf("Expected non-empty AccessToken")
				}

				// Verify Audit Log was recorded
				logs, total, err := authSvc.GetAuditLogs(ctx, resp.User.TenantID, 1, 10)
				if err != nil || total == 0 || len(logs) == 0 {
					t.Errorf("Expected audit log to be recorded on login")
				}
			}
		})
	}
}

func TestUserProvisioningWithExternalID(t *testing.T) {
	cfg := &config.Config{}
	identityClient := newMockIdentityClient()
	userRepo := newMockUserRepository()
	auditRepo := newMockAuditLogRepository()
	authSvc := newAuthServiceForTest(cfg, identityClient, userRepo, auditRepo)
	ctx := context.Background()

	dto := service.CreateUserDTO{
		TenantID:    "tenant-greenwood-uuid-001",
		Subdomain:   "greenwood",
		Username:    "emma.teacher",
		Email:       "emma.watson@greenwood.edu",
		FirstName:   "Emma",
		LastName:    "Watson",
		Password:    "SecureTeacherPass2026!",
		Role:        rbac.RoleTeacher,
		Permissions: []string{rbac.PermAuditRead},
	}

	user, err := authSvc.ProvisionUser(ctx, dto, "usr-greenwood-admin-002")
	if err != nil {
		t.Fatalf("ProvisionUser() failed: %v", err)
	}

	if user.ExternalID == "" {
		t.Errorf("Expected user to have ExternalID assigned")
	}

	// Verify lookup by ExternalID
	found, err := authSvc.GetUserByExternalID(ctx, user.ExternalID)
	if err != nil || found == nil {
		t.Fatalf("GetUserByExternalID() failed: %v", err)
	}

	if found.Username != "emma.teacher" {
		t.Errorf("Expected username emma.teacher, got %s", found.Username)
	}

	// Verify lookup by GetUserProfile fallback (ID, ExternalID, Username)
	foundByID, err := authSvc.GetUserProfile(ctx, user.ID)
	if err != nil || foundByID == nil || foundByID.ID != user.ID {
		t.Errorf("GetUserProfile by ID failed: %v", err)
	}
	foundByExt, err := authSvc.GetUserProfile(ctx, user.ExternalID)
	if err != nil || foundByExt == nil || foundByExt.ID != user.ID {
		t.Errorf("GetUserProfile by ExternalID failed: %v", err)
	}
	foundByName, err := authSvc.GetUserProfile(ctx, user.Username)
	if err != nil || foundByName == nil || foundByName.ID != user.ID {
		t.Errorf("GetUserProfile by Username failed: %v", err)
	}

	// Verify Duplicate Username Rejection
	_, dupUserErr := authSvc.ProvisionUser(ctx, dto, "usr-greenwood-admin-002")
	if !errors.Is(dupUserErr, domain.ErrUserAlreadyExists) {
		t.Errorf("Expected ErrUserAlreadyExists for duplicate username, got %v", dupUserErr)
	}

	// Verify Duplicate Email Rejection
	dupEmailDTO := dto
	dupEmailDTO.Username = "unique.new.teacher"
	_, dupEmailErr := authSvc.ProvisionUser(ctx, dupEmailDTO, "usr-greenwood-admin-002")
	if !errors.Is(dupEmailErr, domain.ErrEmailAlreadyExists) {
		t.Errorf("Expected ErrEmailAlreadyExists for duplicate email, got %v", dupEmailErr)
	}
}

func TestSyncInitialUsersFromIdP(t *testing.T) {
	cfg := &config.Config{}
	identityClient := newMockIdentityClient()
	userRepo := &mockUserRepository{users: make(map[string]*domain.UserAccount)}
	auditRepo := newMockAuditLogRepository()
	authSvc := newAuthServiceForTest(cfg, identityClient, userRepo, auditRepo)
	ctx := context.Background()

	// Run initial synchronization
	authSvc.SyncInitialUsers(ctx)

	// Verify every human user ListUsers returned is seeded into the repository — no hardcoded
	// username list to maintain, SyncInitialUsers discovers them dynamically from the IdP.
	expectedUsers := []string{"superadmin", "greenwood.admin", "sarah.teacher", "alex.student", "parent.mary"}
	for _, username := range expectedUsers {
		user, err := userRepo.FindByUsername(ctx, username)
		if err != nil || user == nil {
			t.Errorf("Expected seed user %s to be present after SyncInitialUsers", username)
			continue
		}
		if user.ExternalID == "" {
			t.Errorf("Expected seed user %s to have ExternalID populated", username)
		}
	}
}

// TestSyncInitialUsers_SkipsNonApplicationUsers guards the filtering logic SyncInitialUsers
// needs now that it lists every IdP user rather than looking up a fixed list: a real Zitadel
// instance's ListUsers response includes accounts this application never created and must not
// sync — its own built-in console admin (a "human" account with no tenant_id metadata, since
// EnsureUser never touched it) and machine/service accounts like skool-bootstrap-sa (no "human"
// field at all). Confirmed against the actual field shapes this session (see ListUsers' doc
// comment in pkg/zitadel/client.go).
func TestSyncInitialUsers_SkipsNonApplicationUsers(t *testing.T) {
	cfg := &config.Config{}
	identityClient := &fakeListUsersClient{
		users: []map[string]any{
			{
				"userId": "app-user-1", "username": "real.teacher",
				"human": map[string]any{
					"profile": map[string]any{"displayName": "Real Teacher"},
					"email":   map[string]any{"email": "real.teacher@school.edu"},
				},
			},
			{
				// Zitadel's own built-in console admin: human, but never provisioned by
				// EnsureUser, so it has no tenant_id metadata.
				"userId": "zitadel-console-admin", "username": "zitadel-admin@zitadel.localhost",
				"human": map[string]any{
					"profile": map[string]any{"displayName": "ZITADEL Admin"},
				},
			},
			{
				// A machine/service account: no "human" field at all.
				"userId": "skool-bootstrap-sa-id", "username": "skool-bootstrap-sa",
				"machine": map[string]any{"name": "Skool Bootstrap Service Account"},
			},
		},
		metadataByUserID: map[string]map[string]string{
			"app-user-1":            {"tenant_id": "tenant-greenwood-uuid-001", "tenant_subdomain": "greenwood", "role": "TEACHER"},
			"zitadel-console-admin": {}, // no tenant_id — never provisioned by EnsureUser
			"skool-bootstrap-sa-id": {}, // never reached: filtered out before GetUserMetadata
		},
	}
	userRepo := &mockUserRepository{users: make(map[string]*domain.UserAccount)}
	authSvc := newAuthServiceForTest(cfg, identityClient, userRepo, newMockAuditLogRepository())
	ctx := context.Background()

	authSvc.SyncInitialUsers(ctx)

	if _, err := userRepo.FindByUsername(ctx, "real.teacher"); err != nil {
		t.Errorf("expected real.teacher to be synced, got error: %v", err)
	}
	if u, err := userRepo.FindByUsername(ctx, "zitadel-admin@zitadel.localhost"); err == nil && u != nil {
		t.Errorf("expected Zitadel's built-in console admin NOT to be synced (no tenant_id metadata), but it was")
	}
	if u, err := userRepo.FindByUsername(ctx, "skool-bootstrap-sa"); err == nil && u != nil {
		t.Errorf("expected the machine service account NOT to be synced (no human profile), but it was")
	}
}

// fakeListUsersClient is a minimal IdentityClient stand-in for exercising SyncInitialUsers'
// filtering logic in isolation, independent of mockIdentityClient's fixed single-tenant metadata.
type fakeListUsersClient struct {
	users            []map[string]any
	metadataByUserID map[string]map[string]string
}

func (f *fakeListUsersClient) LoginDirectGrant(ctx context.Context, username, password string) (*iamclaims.TokenResponse, error) {
	return nil, errors.New("not implemented")
}

func (f *fakeListUsersClient) RefreshToken(ctx context.Context, refreshToken string) (*iamclaims.TokenResponse, error) {
	return nil, errors.New("not implemented")
}

func (f *fakeListUsersClient) RevokeToken(context.Context, string) error {
	return errors.New("not implemented")
}

func (f *fakeListUsersClient) EnsureUser(ctx context.Context, username, email, firstName, lastName, password, role string, attributes map[string]any) (string, error) {
	return "", errors.New("not implemented")
}

func (f *fakeListUsersClient) ListUsers(ctx context.Context) ([]map[string]any, error) {
	return f.users, nil
}

func (f *fakeListUsersClient) GetUserMetadata(ctx context.Context, userID string) (map[string]string, error) {
	return f.metadataByUserID[userID], nil
}

func (f *fakeListUsersClient) GetUser(ctx context.Context, userID string) (map[string]any, error) {
	for _, u := range f.users {
		if u["userId"] == userID {
			return u, nil
		}
	}
	return nil, fmt.Errorf("user %s not found in fake IdP", userID)
}

func TestGrantCustomPermissionsAndAudit(t *testing.T) {
	cfg := &config.Config{}
	identityClient := newMockIdentityClient()
	userRepo := newMockUserRepository()
	auditRepo := newMockAuditLogRepository()
	authSvc := newAuthServiceForTest(cfg, identityClient, userRepo, auditRepo)
	ctx := context.Background()

	updatedUser, err := authSvc.GrantCustomPermissions(
		ctx,
		"usr-greenwood-student-004",
		[]string{rbac.PermAttendanceWrite},
		"usr-greenwood-admin-002",
	)
	if err != nil {
		t.Fatalf("GrantCustomPermissions() failed: %v", err)
	}

	if !updatedUser.HasPermission(rbac.PermAttendanceWrite) {
		t.Errorf("Expected student to have granted permission PermAttendanceWrite")
	}

	// Verify Audit Log
	logs, total, err := authSvc.GetAuditLogs(ctx, updatedUser.TenantID, 1, 10)
	if err != nil || total == 0 {
		t.Errorf("Expected audit log to be recorded for permission grant")
	}
	if len(logs) > 0 && logs[0].Action != "PERMISSIONS_UPDATED" {
		t.Errorf("Expected action PERMISSIONS_UPDATED, got %s", logs[0].Action)
	}
}

func TestAccountLockoutOnBruteForce(t *testing.T) {
	cfg := &config.Config{}
	identityClient := newMockIdentityClient()
	userRepo := newMockUserRepository()
	auditRepo := newMockAuditLogRepository()
	authSvc := newAuthServiceForTest(cfg, identityClient, userRepo, auditRepo)
	ctx := context.Background()

	username := "sarah.teacher"
	loginReq := service.LoginRequestDTO{
		Username:  username,
		Password:  "WrongPassword123!",
		TenantID:  "tenant-greenwood-uuid-001",
		Subdomain: "greenwood",
	}

	// 1. Attempt 4 failed logins - account should NOT be locked yet
	for i := 1; i <= 4; i++ {
		_, err := authSvc.LoginWithDirectGrant(ctx, loginReq, "127.0.0.1", "TestClient/1.0")
		if err == nil {
			t.Fatalf("Expected login failure for incorrect password on attempt %d", i)
		}
		user, _ := userRepo.FindByUsername(ctx, username)
		if user.FailedLoginAttempts != i {
			t.Errorf("Expected FailedLoginAttempts %d, got %d", i, user.FailedLoginAttempts)
		}
		if user.IsLocked {
			t.Errorf("Account should not be locked at attempt %d", i)
		}
	}

	// 2. 5th failed attempt triggers account lockout
	_, err := authSvc.LoginWithDirectGrant(ctx, loginReq, "127.0.0.1", "TestClient/1.0")
	if err == nil {
		t.Fatalf("Expected login failure on 5th attempt")
	}

	lockedUser, _ := userRepo.FindByUsername(ctx, username)
	if !lockedUser.IsLocked {
		t.Fatalf("Expected user to be locked after 5 failed attempts")
	}
	if lockedUser.FailedLoginAttempts != 5 {
		t.Errorf("Expected FailedLoginAttempts 5, got %d", lockedUser.FailedLoginAttempts)
	}

	// 3. Verify USER_ACCOUNT_LOCKED audit log was recorded
	logs, _, _ := auditRepo.ListByTenant(ctx, lockedUser.TenantID, 0, 10)
	var foundLockoutLog bool
	for _, l := range logs {
		if l.Action == "USER_ACCOUNT_LOCKED" && l.Username == username {
			foundLockoutLog = true
			break
		}
	}
	if !foundLockoutLog {
		t.Errorf("Expected USER_ACCOUNT_LOCKED audit log to be recorded")
	}

	// 4. Upfront lockout guard: Next login even with correct password must be rejected with ErrAccountLocked
	validReq := service.LoginRequestDTO{
		Username:  username,
		Password:  "TeacherSecret123!",
		TenantID:  "tenant-greenwood-uuid-001",
		Subdomain: "greenwood",
	}
	_, err = authSvc.LoginWithDirectGrant(ctx, validReq, "127.0.0.1", "TestClient/1.0")
	if !errors.Is(err, domain.ErrAccountLocked) {
		t.Errorf("Expected ErrAccountLocked for locked user, got %v", err)
	}
}

func TestAuthUnhappyFlows(t *testing.T) {
	cfg := &config.Config{}
	identityClient := newMockIdentityClient()
	userRepo := newMockUserRepository()
	auditRepo := newMockAuditLogRepository()
	authSvc := newAuthServiceForTest(cfg, identityClient, userRepo, auditRepo)
	ctx := context.Background()

	t.Run("RefreshToken - empty refresh token rejection", func(t *testing.T) {
		_, err := authSvc.RefreshToken(ctx, "")
		if err == nil {
			t.Errorf("Expected error for empty refresh token")
		}
	})

	t.Run("ProvisionUser - missing username", func(t *testing.T) {
		dto := service.CreateUserDTO{
			Email:    "test@school.edu",
			Role:     rbac.RoleTeacher,
			TenantID: "tenant-greenwood-uuid-001",
		}
		_, err := authSvc.ProvisionUser(ctx, dto, "usr-greenwood-admin-002")
		if err == nil {
			t.Errorf("Expected validation error for missing username")
		}
	})

	t.Run("ProvisionUser - missing email", func(t *testing.T) {
		dto := service.CreateUserDTO{
			Username: "test.user",
			Role:     rbac.RoleTeacher,
			TenantID: "tenant-greenwood-uuid-001",
		}
		_, err := authSvc.ProvisionUser(ctx, dto, "usr-greenwood-admin-002")
		if err == nil {
			t.Errorf("Expected validation error for missing email")
		}
	})

	t.Run("ProvisionUser - invalid role format", func(t *testing.T) {
		dto := service.CreateUserDTO{
			Username: "test.user",
			Email:    "test@school.edu",
			Role:     rbac.Role("INVALID_HACKER_ROLE"),
			TenantID: "tenant-greenwood-uuid-001",
		}
		_, err := authSvc.ProvisionUser(ctx, dto, "usr-greenwood-admin-002")
		if err == nil {
			t.Errorf("Expected validation error for invalid role")
		}
	})

	t.Run("GrantCustomPermissions - target user not found", func(t *testing.T) {
		_, err := authSvc.GrantCustomPermissions(ctx, "non-existent-user-uuid", []string{rbac.PermAttendanceWrite}, "usr-greenwood-admin-002")
		if err == nil {
			t.Errorf("Expected error when target user does not exist")
		}
	})

	t.Run("GetUserProfile - empty identifier returns ErrUserNotFound", func(t *testing.T) {
		_, err := authSvc.GetUserProfile(ctx, "")
		if !errors.Is(err, domain.ErrUserNotFound) {
			t.Errorf("Expected ErrUserNotFound for empty identifier, got %v", err)
		}
	})

	t.Run("GetUserProfile - non-existent user returns ErrUserNotFound", func(t *testing.T) {
		_, err := authSvc.GetUserProfile(ctx, "ghost.user.does.not.exist")
		if !errors.Is(err, domain.ErrUserNotFound) {
			t.Errorf("Expected ErrUserNotFound for non-existent user, got %v", err)
		}
	})
}

func TestRefreshToken_ReturnsPopulatedUserProfileAndPermissions(t *testing.T) {
	cfg := &config.Config{}
	identityClient := newMockIdentityClient()
	userRepo := newMockUserRepository()
	auditRepo := newMockAuditLogRepository()
	authSvc := newAuthServiceForTest(cfg, identityClient, userRepo, auditRepo)
	ctx := context.Background()

	// 1. Refresh token for seeded teacher account
	resp, err := authSvc.RefreshToken(ctx, "mock.refresh.sarah.teacher")
	if err != nil {
		t.Fatalf("RefreshToken() returned unexpected error: %v", err)
	}

	if resp.AccessToken == "" {
		t.Errorf("Expected non-empty AccessToken")
	}
	if resp.RefreshToken != "mock.refresh.sarah.teacher" {
		t.Errorf("Expected RefreshToken preserved, got %s", resp.RefreshToken)
	}

	// 2. Verify User profile is fully populated (not empty zero values)
	if resp.User.ID == "" {
		t.Errorf("Expected User.ID to be populated, got empty string")
	}
	if resp.User.Username != "sarah.teacher" {
		t.Errorf("Expected User.Username to be sarah.teacher, got %s", resp.User.Username)
	}
	if resp.User.Role != rbac.RoleTeacher {
		t.Errorf("Expected User.Role to be TEACHER, got %s", resp.User.Role)
	}
	if resp.User.TenantID != "tenant-greenwood-uuid-001" {
		t.Errorf("Expected User.TenantID to be tenant-greenwood-uuid-001, got %s", resp.User.TenantID)
	}

	// 3. Verify Permissions are populated (not nil)
	if len(resp.Permissions) == 0 {
		t.Errorf("Expected non-empty effective permissions list")
	}
	if !resp.User.HasPermission(rbac.PermGradesWrite) {
		var hasPerm bool
		if slices.Contains(resp.Permissions, rbac.PermGradesWrite) {
			hasPerm = true
		}
		if !hasPerm {
			t.Errorf("Expected permissions to include %s", rbac.PermGradesWrite)
		}
	}
}

// realisticIdentityClient mimics real IdP behavior: LoginDirectGrant succeeds whether the
// caller supplies the account's username or its email, but the returned JWT claims always carry
// the account's actual IdP username — never whatever identifier the caller happened to type.
// This is what makes a buggy FindByUsername-only lookup collide with the UNIQUE(username)
// constraint on the second login: the account is misidentified as new under its real username.
type realisticIdentityClient struct {
	*mockIdentityClient
	username   string
	email      string
	externalID string
}

func (m *realisticIdentityClient) LoginDirectGrant(ctx context.Context, identifier, password string) (*iamclaims.TokenResponse, error) {
	if identifier != m.username && identifier != m.email {
		return nil, iamclaims.ErrInvalidCredentials
	}
	if password == "" || strings.Contains(password, "Wrong") {
		return nil, iamclaims.ErrInvalidCredentials
	}
	claims := iamclaims.TokenClaims{
		UserID:          m.externalID,
		Username:        m.username,
		Email:           m.email,
		Name:            m.username,
		TenantID:        "tenant-greenwood-uuid-001",
		TenantSubdomain: "greenwood",
		Roles:           []string{"TEACHER"},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	tokenString, _ := token.SignedString([]byte("test-mock-secret-key-123456789012"))
	return &iamclaims.TokenResponse{
		AccessToken: tokenString, RefreshToken: "mock-refresh", ExpiresIn: 3600,
	}, nil
}

// TestLoginWithEmailIdentifierDoesNotDuplicateOrFailOnRepeat is a regression test: before the fix,
// LoginWithDirectGrant only ever looked the local user up by username, so logging in with an email
// address could not find the existing "sarah.teacher" row and tried to re-save a synced user under
// the account's real username, colliding with the UNIQUE(username) constraint on a second attempt.
func TestLoginWithEmailIdentifierDoesNotDuplicateOrFailOnRepeat(t *testing.T) {
	cfg := &config.Config{}
	identityClient := &realisticIdentityClient{mockIdentityClient: newMockIdentityClient(), username: "sarah.teacher", email: "sarah.jenkins@greenwood.edu", externalID: "kc-teacher-uuid-003"}
	userRepo := newMockUserRepository()
	auditRepo := newMockAuditLogRepository()
	authSvc := newAuthServiceForTest(cfg, identityClient, userRepo, auditRepo)
	ctx := context.Background()

	loginReq := service.LoginRequestDTO{Username: "sarah.jenkins@greenwood.edu", Password: "TeacherSecret123!"}

	for attempt := 1; attempt <= 2; attempt++ {
		resp, err := authSvc.LoginWithDirectGrant(ctx, loginReq, "127.0.0.1", "TestClient/1.0")
		if err != nil {
			t.Fatalf("login attempt %d with email identifier failed: %v", attempt, err)
		}
		if resp.User.Username != "sarah.teacher" {
			t.Errorf("attempt %d: expected the existing sarah.teacher account, got %q", attempt, resp.User.Username)
		}
	}

	_, total, err := authSvc.GetAuditLogs(ctx, "tenant-greenwood-uuid-001", 1, 100)
	if err != nil {
		t.Fatalf("GetAuditLogs failed: %v", err)
	}
	userRepo.mu.RLock()
	userCount := len(userRepo.users)
	userRepo.mu.RUnlock()
	if userCount != 4 {
		t.Errorf("expected the 4 seeded users with no duplicate created, got %d", userCount)
	}
	_ = total
}

// TestLoginWithUsernameStillWorks guards against the fix breaking the plain username path.
func TestLoginWithUsernameStillWorks(t *testing.T) {
	cfg := &config.Config{}
	identityClient := newMockIdentityClient()
	userRepo := newMockUserRepository()
	auditRepo := newMockAuditLogRepository()
	authSvc := newAuthServiceForTest(cfg, identityClient, userRepo, auditRepo)
	ctx := context.Background()

	resp, err := authSvc.LoginWithDirectGrant(ctx, service.LoginRequestDTO{Username: "sarah.teacher", Password: "TeacherSecret123!"}, "127.0.0.1", "TestClient/1.0")
	if err != nil || resp.User.Username != "sarah.teacher" {
		t.Fatalf("username login failed: %v, resp=%+v", err, resp)
	}
}

// TestAuthService_EventsAppendedForEveryWiredAction asserts that ProvisionUser and
// GrantCustomPermissions each append exactly the expected outbox event, mirroring
// internal/member/events_test.go's pattern for this package's two wired mutating actions.
func TestAuthService_EventsAppendedForEveryWiredAction(t *testing.T) {
	cfg := &config.Config{}

	t.Run("ProvisionUser emits auth.user.provisioned.v1", func(t *testing.T) {
		identityClient := newMockIdentityClient()
		userRepo := newMockUserRepository()
		auditRepo := newMockAuditLogRepository()
		outboxMock := &mockOutboxAppender{}
		authSvc := service.NewAuthServiceWithClient(cfg, identityClient, testTokenVerifier{}, userRepo, auditRepo, &mockTxRunner{repo: userRepo}, outboxMock)
		ctx := context.Background()

		user, err := authSvc.ProvisionUser(ctx, service.CreateUserDTO{
			TenantID: "tenant-greenwood-uuid-001", Username: "nora.finch", Email: "nora.finch@greenwood.edu",
			FirstName: "Nora", LastName: "Finch", Password: "SecurePass2026!", Role: rbac.RoleTeacher,
		}, "usr-greenwood-admin-002")
		if err != nil {
			t.Fatalf("ProvisionUser() failed: %v", err)
		}

		events := outboxMock.events()
		if len(events) != 1 || events[0].Type != domain.EventUserProvisioned {
			t.Fatalf("got %+v, want exactly 1 %s event", events, domain.EventUserProvisioned)
		}
		var payload domain.UserProvisionedPayload
		if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
			t.Fatalf("failed to unmarshal payload: %v", err)
		}
		if payload.UserID != user.ID || payload.Username != "nora.finch" || payload.Email != "nora.finch@greenwood.edu" {
			t.Errorf("unexpected payload: %+v", payload)
		}
	})

	t.Run("GrantCustomPermissions emits auth.user.permissions_granted.v1", func(t *testing.T) {
		identityClient := newMockIdentityClient()
		userRepo := newMockUserRepository()
		auditRepo := newMockAuditLogRepository()
		outboxMock := &mockOutboxAppender{}
		authSvc := service.NewAuthServiceWithClient(cfg, identityClient, testTokenVerifier{}, userRepo, auditRepo, &mockTxRunner{repo: userRepo}, outboxMock)
		ctx := context.Background()

		if _, err := authSvc.GrantCustomPermissions(ctx, "usr-greenwood-student-004", []string{rbac.PermAttendanceWrite}, "usr-greenwood-admin-002"); err != nil {
			t.Fatalf("GrantCustomPermissions() failed: %v", err)
		}

		events := outboxMock.events()
		if len(events) != 1 || events[0].Type != domain.EventUserPermissionsGranted {
			t.Fatalf("got %+v, want exactly 1 %s event", events, domain.EventUserPermissionsGranted)
		}
		var payload domain.UserPermissionsGrantedPayload
		if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
			t.Fatalf("failed to unmarshal payload: %v", err)
		}
		if payload.UserID != "usr-greenwood-student-004" || len(payload.GrantedPermissions) != 1 || payload.GrantedPermissions[0] != rbac.PermAttendanceWrite {
			t.Errorf("unexpected payload: %+v", payload)
		}
		// The gateway drops its cached permissions by the Zitadel ID.
		user, err := userRepo.FindByID(ctx, "usr-greenwood-student-004")
		if err != nil {
			t.Fatal(err)
		}
		if payload.ExternalID == "" || payload.ExternalID != user.ExternalID {
			t.Errorf("external_id = %q, want the user's Zitadel ID %q", payload.ExternalID, user.ExternalID)
		}
	})
}

func (f *fakeListUsersClient) HasTOTP(ctx context.Context, userID string) (bool, error) {
	return false, nil
}

func (f *fakeListUsersClient) RegisterTOTP(ctx context.Context, userID string) (string, string, error) {
	return "", "", nil
}

func (f *fakeListUsersClient) VerifyTOTPRegistration(ctx context.Context, userID string, code string) error {
	return nil
}

func (f *fakeListUsersClient) CheckTOTP(ctx context.Context, userID string, code string) error {
	return nil
}

func (f *fakeListUsersClient) SetCustomPermissions(ctx context.Context, userID string, permissions []string) error {
	return nil
}

func (f *fakeListUsersClient) RemoveTOTP(ctx context.Context, userID string) error {
	return nil
}

type failingAuditRepo struct {
	domain.AuditLogRepository
}

func (failingAuditRepo) Record(context.Context, *domain.AuditLog) error {
	return errors.New("audit table unavailable")
}

// A lost audit entry must not fail the action, but it can't vanish silently either.
func TestFailedAuditWriteIsLoggedAndDoesNotFailTheAction(t *testing.T) {
	core, logs := observer.New(zap.ErrorLevel)
	logger.Log = zap.New(core)
	t.Cleanup(func() { logger.Log = nil })

	repo := newMockUserRepository()
	svc := newAuthServiceForTest(&config.Config{}, newMockIdentityClient(), repo, failingAuditRepo{})

	if _, err := svc.GrantCustomPermissions(context.Background(), grantTarget, []string{rbac.PermAuditRead}, "usr-admin"); err != nil {
		t.Fatalf("the grant itself should succeed: %v", err)
	}
	entries := logs.FilterMessage("Failed to record audit log").All()
	if len(entries) != 1 {
		t.Fatalf("logged %d audit failures, want 1", len(entries))
	}
	if fields := entries[0].ContextMap(); fields["action"] != "PERMISSIONS_UPDATED" || fields["error"] == nil {
		t.Errorf("log fields = %v", fields)
	}
}

type permissionWrite struct {
	userID      string
	permissions []string
}

// permissionRecorder records every write to the IdP and can be made to fail them.
type permissionRecorder struct {
	writes []permissionWrite
	err    error
}

func (r *permissionRecorder) SetCustomPermissions(_ context.Context, userID string, permissions []string) error {
	r.writes = append(r.writes, permissionWrite{userID: userID, permissions: permissions})
	return r.err
}

type recordingIdP struct {
	*mockIdentityClient
	permissionRecorder
}

func (r *recordingIdP) SetCustomPermissions(ctx context.Context, userID string, permissions []string) error {
	return r.permissionRecorder.SetCustomPermissions(ctx, userID, permissions)
}

// failingUpdateRepo fails the database half of a grant.
type failingUpdateRepo struct {
	domain.UserRepository
}

func (failingUpdateRepo) Update(context.Context, *domain.UserAccount) error {
	return errors.New("database down")
}

const grantTarget = "usr-greenwood-student-004"

const grantTargetExternalID = "kc-student-uuid-004"

func TestGrantCustomPermissions_WritesToTheIdP(t *testing.T) {
	tests := []struct {
		name        string
		permissions []string
		wantErr     error
		wantWrites  int
	}{
		{name: "grant", permissions: []string{rbac.PermAttendanceWrite}, wantWrites: 1},
		{name: "revoke everything", permissions: []string{}, wantWrites: 1},
		{name: "unknown permission never reaches the IdP", permissions: []string{rbac.PermAuditRead, "wizard:fly"}, wantErr: domain.ErrInvalidInput},
		{name: "a permission no route checks never reaches the IdP", permissions: []string{rbac.PermGradesWrite}, wantErr: domain.ErrInvalidInput},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			idp := &recordingIdP{mockIdentityClient: newMockIdentityClient()}
			svc := newAuthServiceForTest(&config.Config{}, idp, newMockUserRepository(), newMockAuditLogRepository())

			_, err := svc.GrantCustomPermissions(context.Background(), grantTarget, tt.permissions, "usr-admin")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if len(idp.writes) != tt.wantWrites {
				t.Fatalf("IdP writes = %d, want %d", len(idp.writes), tt.wantWrites)
			}
			if tt.wantWrites == 1 && (idp.writes[0].userID != grantTargetExternalID || !slices.Equal(idp.writes[0].permissions, tt.permissions)) {
				t.Errorf("IdP write = %+v", idp.writes[0])
			}
		})
	}
}

// A failed revocation must not look successful while the old permissions are still enforced.
func TestGrantCustomPermissions_IdPFailureChangesNothing(t *testing.T) {
	ctx := context.Background()
	idp := &recordingIdP{mockIdentityClient: newMockIdentityClient()}
	repo := newMockUserRepository()
	svc := newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())
	if _, err := svc.GrantCustomPermissions(ctx, grantTarget, []string{rbac.PermAttendanceWrite}, "usr-admin"); err != nil {
		t.Fatalf("setup grant: %v", err)
	}

	idp.err = errors.New("zitadel down")
	if _, err := svc.GrantCustomPermissions(ctx, grantTarget, nil, "usr-admin"); err == nil {
		t.Fatal("expected the IdP failure to be returned")
	}

	user, err := repo.FindByID(ctx, grantTarget)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(user.CustomPermissions, []string{rbac.PermAttendanceWrite}) {
		t.Errorf("database permissions = %v, want them unchanged", user.CustomPermissions)
	}
}

func TestGrantCustomPermissions_DatabaseFailureRestoresTheIdP(t *testing.T) {
	ctx := context.Background()
	idp := &recordingIdP{mockIdentityClient: newMockIdentityClient()}
	repo := newMockUserRepository()
	user, err := repo.FindByID(ctx, grantTarget)
	if err != nil {
		t.Fatal(err)
	}
	previous := []string{rbac.PermGradesWrite}
	user.CustomPermissions = previous
	svc := newAuthServiceForTest(&config.Config{}, idp, failingUpdateRepo{repo}, newMockAuditLogRepository())

	if _, err := svc.GrantCustomPermissions(ctx, grantTarget, []string{rbac.PermAttendanceWrite}, "usr-admin"); err == nil {
		t.Fatal("expected the database failure to be returned")
	}
	if len(idp.writes) != 2 || !slices.Equal(idp.writes[1].permissions, previous) {
		t.Errorf("IdP writes = %+v, want the new list and then the previous one", idp.writes)
	}
}

func TestGrantCustomPermissions_RefusesAUserWithoutAnIdPAccount(t *testing.T) {
	ctx := context.Background()
	idp := &recordingIdP{mockIdentityClient: newMockIdentityClient()}
	repo := newMockUserRepository()
	if err := repo.Save(ctx, &domain.UserAccount{ID: "usr-local", TenantID: "t1", Username: "local", Email: "local@x.edu", Role: rbac.RoleTeacher}); err != nil {
		t.Fatal(err)
	}
	svc := newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())

	if _, err := svc.GrantCustomPermissions(ctx, "usr-local", []string{rbac.PermAuditRead}, "usr-admin"); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("err = %v, want ErrInvalidInput", err)
	}
	if len(idp.writes) != 0 {
		t.Errorf("IdP writes = %+v, want none", idp.writes)
	}
}

func TestProvisionUser_CustomPermissions(t *testing.T) {
	tests := []struct {
		name        string
		permissions []string
		idpErr      error
		wantErr     bool
		wantWrites  int
		wantSaved   bool
	}{
		{name: "permissions are stored with the IdP", permissions: []string{rbac.PermAuditRead}, wantWrites: 1, wantSaved: true},
		{name: "no permissions means no write", wantSaved: true},
		{name: "unknown permission is rejected", permissions: []string{"wizard:fly"}, wantErr: true},
		{name: "a permission no route checks is rejected", permissions: []string{rbac.PermGradesWrite}, wantErr: true},
		{name: "IdP failure saves no row", permissions: []string{rbac.PermAuditRead}, idpErr: errors.New("zitadel down"), wantErr: true, wantWrites: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			idp := &recordingIdP{mockIdentityClient: newMockIdentityClient()}
			idp.err = tt.idpErr
			repo := newMockUserRepository()
			svc := newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())

			_, err := svc.ProvisionUser(ctx, service.CreateUserDTO{
				TenantID: "t1", Username: "new.user", Email: "new.user@x.edu", FirstName: "New", LastName: "User",
				Role: rbac.RoleTeacher, Permissions: tt.permissions,
			}, "usr-admin")
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if len(idp.writes) != tt.wantWrites {
				t.Errorf("IdP writes = %d, want %d", len(idp.writes), tt.wantWrites)
			}
			user, _ := repo.FindByUsername(ctx, "new.user")
			if saved := user != nil; saved != tt.wantSaved {
				t.Errorf("row saved = %v, want %v", saved, tt.wantSaved)
			}
		})
	}
}

type recordingListUsersIdP struct {
	*fakeListUsersClient
	permissionRecorder
}

func (r *recordingListUsersIdP) SetCustomPermissions(ctx context.Context, userID string, permissions []string) error {
	return r.permissionRecorder.SetCustomPermissions(ctx, userID, permissions)
}

func TestSyncInitialUsers_ReconcilesCustomPermissions(t *testing.T) {
	const externalID = "zid-1"
	tests := []struct {
		name        string
		localExists bool
		local       []string
		idpValue    string
		wantWrite   bool
		wantWritten []string
		wantLocal   []string
	}{
		{name: "the database's grants are restored after an IdP reset", localExists: true, local: []string{rbac.PermGradesWrite}, wantWrite: true, wantWritten: []string{rbac.PermGradesWrite}, wantLocal: []string{rbac.PermGradesWrite}},
		{name: "permissions the database doesn't record are removed", localExists: true, idpValue: `["grades:write"]`, wantWrite: true},
		{name: "matching lists aren't rewritten, whatever their order", localExists: true, local: []string{rbac.PermGradesWrite, rbac.PermAuditRead}, idpValue: `["audit:read","grades:write"]`, wantLocal: []string{rbac.PermGradesWrite, rbac.PermAuditRead}},
		{name: "a revoked list and no list at all match", localExists: true, idpValue: `[]`},
		{name: "a recreated row keeps the IdP's grants", idpValue: `["grades:write"]`, wantLocal: []string{rbac.PermGradesWrite}},
		{name: "a malformed value is repaired", localExists: true, local: []string{rbac.PermGradesRead}, idpValue: `not json`, wantWrite: true, wantWritten: []string{rbac.PermGradesRead}, wantLocal: []string{rbac.PermGradesRead}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			metadata := map[string]string{"tenant_id": "t1", "role": "TEACHER"}
			if tt.idpValue != "" {
				metadata["custom_permissions"] = tt.idpValue
			}
			idp := &recordingListUsersIdP{fakeListUsersClient: &fakeListUsersClient{
				users: []map[string]any{{
					"userId": externalID, "username": "nina",
					"human": map[string]any{"email": map[string]any{"email": "nina@x.edu"}},
				}},
				metadataByUserID: map[string]map[string]string{externalID: metadata},
			}}
			repo := &mockUserRepository{users: make(map[string]*domain.UserAccount)}
			if tt.localExists {
				if err := repo.Save(ctx, &domain.UserAccount{ID: "usr-1", ExternalID: externalID, TenantID: "t1", Username: "nina", Email: "nina@x.edu", Role: rbac.RoleTeacher, CustomPermissions: tt.local}); err != nil {
					t.Fatal(err)
				}
			}
			svc := newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())

			svc.SyncInitialUsers(ctx)

			if tt.wantWrite {
				if len(idp.writes) != 1 || idp.writes[0].userID != externalID || !slices.Equal(idp.writes[0].permissions, tt.wantWritten) {
					t.Errorf("IdP writes = %+v, want one write of %v", idp.writes, tt.wantWritten)
				}
			} else if len(idp.writes) != 0 {
				t.Errorf("IdP writes = %+v, want none", idp.writes)
			}
			user, err := repo.FindByUsername(ctx, "nina")
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(user.CustomPermissions, tt.wantLocal) {
				t.Errorf("local permissions = %v, want %v", user.CustomPermissions, tt.wantLocal)
			}
		})
	}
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

func userCount(r *mockUserRepository) int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.users)
}

func TestLoginWithDirectGrant_SyncsUserOnFirstLogin(t *testing.T) {
	tests := []struct {
		name      string
		metadata  map[string]string
		getErr    error
		wantErr   bool
		wantRole  rbac.Role
		wantSaved bool
	}{
		{name: "new application user is synced", metadata: oakridgeTeacherMeta, wantRole: rbac.RoleTeacher, wantSaved: true},
		{name: "invalid role metadata is rejected", metadata: map[string]string{"tenant_id": "tenant-oakridge-uuid-002", "role": "WIZARD"}, wantErr: true},
		{name: "missing role metadata is rejected", metadata: map[string]string{"tenant_id": "tenant-oakridge-uuid-002"}, wantErr: true},
		{name: "user without tenant metadata is rejected", metadata: map[string]string{}, wantErr: true},
		{name: "IdP lookup failure is returned", metadata: oakridgeTeacherMeta, getErr: errors.New("zitadel down"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			idp := newZitadelLikeIdP()
			idp.addUser("zid-901", "nina.new", "nina@oakridge.edu", "Nina New", tt.metadata)
			idp.getErr = tt.getErr
			repo := newMockUserRepository()
			before := userCount(repo)
			svc := newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())
			ctx := context.Background()
			req := service.LoginRequestDTO{Username: "nina.new", Password: "Secret123!"}

			resp, err := svc.LoginWithDirectGrant(ctx, req, "127.0.0.1", "test")
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				if got := userCount(repo); got != before {
					t.Errorf("users = %d, want %d (no row on failure)", got, before)
				}
				return
			}
			u := resp.User
			if u.Username != "nina.new" || u.ExternalID != "zid-901" || u.Email != "nina@oakridge.edu" || u.FullName != "Nina New" {
				t.Errorf("synced user = %+v", u)
			}
			if u.Role != tt.wantRole || u.TenantID != "tenant-oakridge-uuid-002" {
				t.Errorf("role/tenant = %s/%s, want %s/tenant-oakridge-uuid-002", u.Role, u.TenantID, tt.wantRole)
			}
			if len(resp.Permissions) == 0 {
				t.Error("expected effective permissions")
			}

			// A second login finds the row; no second IdP lookup, no duplicate.
			if _, err := svc.LoginWithDirectGrant(ctx, req, "127.0.0.1", "test"); err != nil {
				t.Fatalf("second login: %v", err)
			}
			if got := userCount(repo); got != before+1 {
				t.Errorf("users = %d, want %d", got, before+1)
			}
			if idp.calls() != 1 {
				t.Errorf("GetUser calls = %d, want 1", idp.calls())
			}
		})
	}
}

func TestRefreshToken_SyncsUserMissingLocally(t *testing.T) {
	idp := newZitadelLikeIdP()
	idp.addUser("zid-902", "omar.new", "omar@oakridge.edu", "Omar New", oakridgeTeacherMeta)
	repo := newMockUserRepository()
	svc := newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())

	resp, err := svc.RefreshToken(context.Background(), "refresh-zid-902")
	if err != nil {
		t.Fatalf("RefreshToken: %v", err)
	}
	if resp.User.Username != "omar.new" || resp.User.TenantID != "tenant-oakridge-uuid-002" || resp.User.ID == "" {
		t.Errorf("user = %+v", resp.User)
	}

	if _, err := svc.RefreshToken(context.Background(), "refresh-zid-unknown"); err == nil {
		t.Error("expected an error for a user the IdP doesn't have")
	}
}

func TestGetCurrentUser_SyncsOnFirstRequest(t *testing.T) {
	tests := []struct {
		name       string
		identifier string
		wantUser   string
		wantCalls  int
		wantErr    error
	}{
		{name: "existing local user needs no IdP call", identifier: "kc-teacher-uuid-003", wantUser: "sarah.teacher"},
		{name: "new IdP user is synced", identifier: "zid-903", wantUser: "pia.new", wantCalls: 1},
		{name: "IdP account without tenant is not found", identifier: "zid-console-admin", wantCalls: 1, wantErr: domain.ErrUserNotFound},
		{name: "unknown id is not found", identifier: "zid-ghost", wantCalls: 1, wantErr: domain.ErrUserNotFound},
		{name: "empty id is not found", identifier: "", wantErr: domain.ErrUserNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			idp := newZitadelLikeIdP()
			idp.addUser("zid-903", "pia.new", "pia@oakridge.edu", "Pia New", oakridgeTeacherMeta)
			idp.addUser("zid-console-admin", "zitadel-admin", "admin@zitadel.localhost", "ZITADEL Admin", map[string]string{})
			repo := newMockUserRepository()
			svc := newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())

			user, err := svc.GetCurrentUser(context.Background(), tt.identifier)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
			} else if err != nil || user.Username != tt.wantUser {
				t.Fatalf("user = %+v, err = %v, want %s", user, err, tt.wantUser)
			}
			if idp.calls() != tt.wantCalls {
				t.Errorf("GetUser calls = %d, want %d", idp.calls(), tt.wantCalls)
			}
		})
	}
}

func TestSyncUserFromIdP_RelinksExistingUsername(t *testing.T) {
	// sarah.teacher's Zitadel account was recreated (e.g. after a Zitadel reset) with a new ID.
	idp := newZitadelLikeIdP()
	idp.addUser("zid-new-sarah", "sarah.teacher", "sarah.jenkins@greenwood.edu", "Sarah Jenkins",
		map[string]string{"tenant_id": "tenant-greenwood-uuid-001", "role": "TEACHER"})
	repo := newMockUserRepository()
	before := userCount(repo)
	svc := newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())

	user, err := svc.SyncUserFromIdP(context.Background(), "zid-new-sarah")
	if err != nil {
		t.Fatalf("SyncUserFromIdP: %v", err)
	}
	if user.ID != "usr-greenwood-teacher-003" || user.ExternalID != "zid-new-sarah" {
		t.Errorf("user = %+v, want the existing row relinked", user)
	}
	if got := userCount(repo); got != before {
		t.Errorf("users = %d, want %d", got, before)
	}
}

// racingUserRepository simulates a concurrent first request winning the insert: its first Save
// stores the winner's row and then fails like a unique-constraint violation.
type racingUserRepository struct {
	*mockUserRepository
	once sync.Once
}

func (r *racingUserRepository) Save(ctx context.Context, user *domain.UserAccount) error {
	raced := false
	r.once.Do(func() {
		winner := *user
		winner.ID = "usr-winner"
		_ = r.mockUserRepository.Save(ctx, &winner)
		raced = true
	})
	if raced {
		return errors.New("duplicate key value violates unique constraint \"users_external_id_key\"")
	}
	return r.mockUserRepository.Save(ctx, user)
}

func TestSyncUserFromIdP_ConcurrentInsertUsesWinner(t *testing.T) {
	idp := newZitadelLikeIdP()
	idp.addUser("zid-904", "quin.new", "quin@oakridge.edu", "Quin New", oakridgeTeacherMeta)
	repo := &racingUserRepository{mockUserRepository: newMockUserRepository()}
	svc := newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())

	user, err := svc.SyncUserFromIdP(context.Background(), "zid-904")
	if err != nil {
		t.Fatalf("SyncUserFromIdP: %v", err)
	}
	if user.ID != "usr-winner" {
		t.Errorf("user.ID = %s, want the concurrent winner's row", user.ID)
	}
}

func TestSyncUserFromIdP_ConcurrentCallsCreateOneRow(t *testing.T) {
	idp := newZitadelLikeIdP()
	idp.addUser("zid-905", "rae.new", "rae@oakridge.edu", "Rae New", oakridgeTeacherMeta)
	repo := newMockUserRepository()
	before := userCount(repo)
	svc := newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Go(func() {
			if _, err := svc.GetCurrentUser(context.Background(), "zid-905"); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("GetCurrentUser: %v", err)
	}
	if got := userCount(repo); got != before+1 {
		t.Errorf("users = %d, want %d", got, before+1)
	}
}

// failingIdP fails every login with err, however the caller reaches it.
type failingIdP struct {
	*mockIdentityClient
	err error
}

func (f *failingIdP) LoginDirectGrant(context.Context, string, string) (*iamclaims.TokenResponse, error) {
	return nil, f.err
}

// A user one failure away from lockout, so a miscounted failure shows up as a locked account.
func oneFailureFromLockout(t *testing.T, repo domain.UserRepository, username string) {
	t.Helper()
	ctx := context.Background()
	user, err := repo.FindByUsername(ctx, username)
	if err != nil {
		t.Fatal(err)
	}
	user.FailedLoginAttempts = 4
	if err := repo.Update(ctx, user); err != nil {
		t.Fatal(err)
	}
}

func TestLogin_OnlyRejectedCredentialsCountTowardsLockout(t *testing.T) {
	const username = "sarah.teacher"
	tests := []struct {
		name         string
		idpErr       error
		wantErr      error
		wantAttempts int
		wantLocked   bool
	}{
		{name: "wrong password locks at the threshold", idpErr: fmt.Errorf("zitadel authentication failed: %w", iamclaims.ErrInvalidCredentials),
			wantErr: domain.ErrInvalidCredentials, wantAttempts: 5, wantLocked: true},
		{name: "stale client ID does not count", idpErr: errors.New("unexpected authorize response (status 400): Errors.App.NotFound"),
			wantErr: domain.ErrIdentityProvider, wantAttempts: 4},
		{name: "unreachable IdP does not count", idpErr: errors.New("connection refused"),
			wantErr: domain.ErrIdentityProvider, wantAttempts: 4},
		{name: "cancelled request does not count", idpErr: context.Canceled,
			wantErr: domain.ErrIdentityProvider, wantAttempts: 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			repo := newMockUserRepository()
			oneFailureFromLockout(t, repo, username)
			svc := newAuthServiceForTest(&config.Config{}, &failingIdP{newMockIdentityClient(), tt.idpErr}, repo, newMockAuditLogRepository())

			_, err := svc.LoginWithDirectGrant(ctx, service.LoginRequestDTO{Username: username, Password: "Whatever123!"}, "127.0.0.1", "test")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			user, err := repo.FindByUsername(ctx, username)
			if err != nil {
				t.Fatal(err)
			}
			if user.FailedLoginAttempts != tt.wantAttempts || user.IsLocked != tt.wantLocked {
				t.Errorf("attempts = %d, locked = %v, want %d, %v", user.FailedLoginAttempts, user.IsLocked, tt.wantAttempts, tt.wantLocked)
			}
		})
	}

	t.Run("an IdP outage does not stop a later login, which clears the count", func(t *testing.T) {
		ctx := context.Background()
		repo := newMockUserRepository()
		audit := newMockAuditLogRepository()
		oneFailureFromLockout(t, repo, username)
		down := newAuthServiceForTest(&config.Config{}, &failingIdP{newMockIdentityClient(), errors.New("connection refused")}, repo, audit)
		req := service.LoginRequestDTO{Username: username, Password: "TeacherSecret123!"}
		for range 10 {
			if _, err := down.LoginWithDirectGrant(ctx, req, "127.0.0.1", "test"); !errors.Is(err, domain.ErrIdentityProvider) {
				t.Fatalf("err = %v, want ErrIdentityProvider", err)
			}
		}
		recovered := newAuthServiceForTest(&config.Config{}, newMockIdentityClient(), repo, audit)
		if _, err := recovered.LoginWithDirectGrant(ctx, req, "127.0.0.1", "test"); err != nil {
			t.Fatalf("login after recovery: %v", err)
		}
		if user, _ := repo.FindByUsername(ctx, username); user.FailedLoginAttempts != 0 || user.IsLocked {
			t.Errorf("attempts = %d, locked = %v, want cleared", user.FailedLoginAttempts, user.IsLocked)
		}
	})
}

type rejectingVerifier struct{}

func (rejectingVerifier) Verify(context.Context, string) (*iamclaims.TokenClaims, error) {
	return nil, errors.New("signature is invalid")
}

// A token the IdP hands back is only trusted once it verifies, even though the password was right.
func TestLogin_RefusesATokenThatDoesNotVerify(t *testing.T) {
	ctx := context.Background()
	repo := newMockUserRepository()
	svc := service.NewAuthServiceWithClient(&config.Config{}, newMockIdentityClient(), rejectingVerifier{}, repo, newMockAuditLogRepository(), &mockTxRunner{repo: repo}, &mockOutboxAppender{})

	resp, err := svc.LoginWithDirectGrant(ctx, service.LoginRequestDTO{Username: "sarah.teacher", Password: "Secret123!"}, "127.0.0.1", "test")
	if !errors.Is(err, domain.ErrIdentityProvider) {
		t.Fatalf("err = %v, want ErrIdentityProvider", err)
	}
	if resp != nil {
		t.Errorf("tokens were returned: %+v", resp)
	}
	if user, err := repo.FindByUsername(ctx, "sarah.teacher"); err == nil && user != nil && user.FailedLoginAttempts != 0 {
		t.Errorf("failed attempts = %d: an IdP problem must not count towards lockout", user.FailedLoginAttempts)
	}
}

func TestRefresh_RefusesATokenThatDoesNotVerify(t *testing.T) {
	repo := newMockUserRepository()
	svc := service.NewAuthServiceWithClient(&config.Config{}, newMockIdentityClient(), rejectingVerifier{}, repo, newMockAuditLogRepository(), &mockTxRunner{repo: repo}, &mockOutboxAppender{})

	resp, err := svc.RefreshToken(context.Background(), "mock.refresh.sarah.teacher")
	if err == nil {
		t.Fatalf("expected an error, got %+v", resp)
	}
}

// fakeSchools answers a school's status: in service unless named in out, or err for every school.
type fakeSchools struct {
	out   map[string]string
	err   error
	asked []string
}

func (f *fakeSchools) GetStatus(_ context.Context, tenantID string) (*tenantclient.Status, error) {
	f.asked = append(f.asked, tenantID)
	if f.err != nil {
		return nil, f.err
	}
	if status, ok := f.out[tenantID]; ok {
		return &tenantclient.Status{ID: tenantID, Status: status}, nil
	}
	return &tenantclient.Status{ID: tenantID, Status: "ACTIVE", InService: true}, nil
}

func TestLogin_SchoolOutOfServiceIsRefused(t *testing.T) {
	tests := []struct {
		name     string
		schools  *fakeSchools
		username string
		role     rbac.Role
		password string
		wantErr  error
	}{
		{name: "teacher of a suspended school", schools: &fakeSchools{out: map[string]string{policyTenant: "SUSPENDED"}}, username: "teacher.a", role: rbac.RoleTeacher, wantErr: domain.ErrSchoolSuspended},
		{name: "admin of a deactivated school", schools: &fakeSchools{out: map[string]string{policyTenant: "DEACTIVATED"}}, username: "admin.a", role: rbac.RoleSchoolAdmin, wantErr: domain.ErrSchoolSuspended},
		{name: "a wrong password says nothing about the school", schools: &fakeSchools{out: map[string]string{policyTenant: "SUSPENDED"}}, username: "teacher.a", role: rbac.RoleTeacher, password: "Wrong!pass1", wantErr: domain.ErrInvalidCredentials},
		{name: "a school whose status can't be read lets nobody in", schools: &fakeSchools{err: errors.New("tenant-service down")}, username: "student.a", role: rbac.RoleStudent, wantErr: domain.ErrPolicyUnavailable},
		{name: "a school in service signs its users in", schools: &fakeSchools{}, username: "teacher.a", role: rbac.RoleTeacher},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newPolicyFixture(t, tenantclient.Policies{})
			f.svc.UseSchoolStatus(tt.schools)
			f.addUser(t, tt.username, tt.role)
			password := tt.password
			if password == "" {
				password = "Str0ng!Password"
			}
			resp, err := f.svc.LoginWithDirectGrant(context.Background(), service.LoginRequestDTO{Username: tt.username, Password: password}, "", "")
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) || resp != nil {
					t.Fatalf("login = %+v, %v, want %v and no tokens", resp, err, tt.wantErr)
				}
				return
			}
			if err != nil || resp.AccessToken == "" {
				t.Fatalf("login = %+v, %v, want tokens", resp, err)
			}
		})
	}
}

func TestLogin_PlatformAccountsAreNeverCheckedForASchool(t *testing.T) {
	f := newPolicyFixture(t, tenantclient.Policies{})
	schools := &fakeSchools{err: errors.New("every school is out")}
	f.svc.UseSchoolStatus(schools)
	user := f.addUser(t, "platform.admin", rbac.RoleSuperAdmin)
	user.TenantID = rbac.PlatformTenantID
	if err := f.users.Update(context.Background(), user); err != nil {
		t.Fatal(err)
	}
	if resp := f.login(t, "platform.admin"); resp.AccessToken == "" {
		t.Fatalf("super admin got no tokens: %+v", resp)
	}
	if len(schools.asked) != 0 {
		t.Errorf("asked for the status of %v for a platform account", schools.asked)
	}
}

func TestRefreshToken_SchoolOutOfServiceIsRefused(t *testing.T) {
	authSvc := newAuthServiceForTest(&config.Config{}, newMockIdentityClient(), newMockUserRepository(), newMockAuditLogRepository())
	authSvc.UseSchoolStatus(&fakeSchools{out: map[string]string{policyTenant: "SUSPENDED"}})
	resp, err := authSvc.RefreshToken(context.Background(), "mock.refresh.sarah.teacher")
	if !errors.Is(err, domain.ErrSchoolSuspended) || resp != nil {
		t.Fatalf("refresh = %+v, %v, want ErrSchoolSuspended and no tokens", resp, err)
	}
}

type logoutMockIdP struct {
	*mockIdentityClient
	mu        sync.Mutex
	revoked   []string
	revokeErr error
}

func (l *logoutMockIdP) RevokeToken(_ context.Context, refreshToken string) error {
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
func (l *logoutMockIdP) IntrospectToken(context.Context, string) (string, bool, error) {
	return "", false, errors.New(`zitadel introspect request failed (status 400): {"error":"invalid_client","error_description":"client must be authenticated"}`)
}

// memoryTokenOwners is an in-memory domain.RefreshTokenOwnerRepository.
type memoryTokenOwners struct {
	mu        sync.Mutex
	byHash    map[string]string
	findErr   error
	recordErr error
}

func newMemoryTokenOwners(ownerByToken map[string]string) *memoryTokenOwners {
	o := &memoryTokenOwners{byHash: map[string]string{}}
	for token, owner := range ownerByToken {
		o.byHash[sha256Hex(token)] = owner
	}
	return o
}

func sha256Hex(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (o *memoryTokenOwners) Record(_ context.Context, tokenHash string, externalID string, _ time.Time, _ time.Time) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.recordErr != nil {
		return o.recordErr
	}
	if _, known := o.byHash[tokenHash]; !known {
		o.byHash[tokenHash] = externalID
	}
	return nil
}

func (o *memoryTokenOwners) FindOwner(_ context.Context, tokenHash string) (string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.findErr != nil {
		return "", o.findErr
	}
	owner, ok := o.byHash[tokenHash]
	if !ok {
		return "", domain.ErrRefreshTokenOwnerUnknown
	}
	return owner, nil
}

func signTestAccessToken(t *testing.T, userID string) string {
	t.Helper()
	claims := iamclaims.TokenClaims{UserID: userID}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := tok.SignedString([]byte("test-mock-secret-key-123456789012"))
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return signed
}

func TestAuthService_Logout(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		refreshToken string
		bearerToken  string
		authUserID   string
		ownerByToken map[string]string
		noOwnerStore bool
		findErr      error
		revokeErr    error
		wantErr      error
		wantRevoked  int
	}{
		{
			name:         "empty refresh token returns ErrInvalidInput",
			refreshToken: "   ",
			wantErr:      domain.ErrInvalidInput,
		},
		{
			name:         "without a bearer the refresh token alone revokes it",
			refreshToken: "rt-user-a",
			wantRevoked:  1,
		},
		{
			name:         "without a bearer it revokes even with no owner store",
			refreshToken: "rt-user-a",
			noOwnerStore: true,
			wantRevoked:  1,
		},
		{
			name:         "the owner's bearer revokes without asking the IdP who owns the token",
			refreshToken: "rt-user-a",
			bearerToken:  "Bearer " + signTestAccessToken(t, "user-a"),
			ownerByToken: map[string]string{"rt-user-a": "user-a"},
			wantRevoked:  1,
		},
		{
			name:         "the owner's verified user id revokes",
			refreshToken: "rt-user-a",
			authUserID:   "user-a",
			ownerByToken: map[string]string{"rt-user-a": "user-a"},
			wantRevoked:  1,
		},
		{
			name:         "another user's bearer is refused and nothing is revoked",
			refreshToken: "rt-user-a",
			bearerToken:  "Bearer " + signTestAccessToken(t, "user-b"),
			ownerByToken: map[string]string{"rt-user-a": "user-a"},
			wantErr:      domain.ErrPermissionDenied,
		},
		{
			name:         "another user's verified user id is refused and nothing is revoked",
			refreshToken: "rt-user-a",
			authUserID:   "user-b",
			ownerByToken: map[string]string{"rt-user-a": "user-a"},
			wantErr:      domain.ErrPermissionDenied,
		},
		{
			name:         "a bearer with a token of unknown owner is refused and nothing is revoked",
			refreshToken: "rt-unknown",
			bearerToken:  "Bearer " + signTestAccessToken(t, "user-a"),
			ownerByToken: map[string]string{"rt-user-a": "user-a"},
			wantErr:      domain.ErrRefreshTokenOwnerUnknown,
		},
		{
			name:         "a bearer with no owner store is refused and nothing is revoked",
			refreshToken: "rt-user-a",
			bearerToken:  "Bearer " + signTestAccessToken(t, "user-a"),
			noOwnerStore: true,
			wantErr:      domain.ErrRefreshTokenOwnerUnknown,
		},
		{
			name:         "an unreadable owner store fails without revoking",
			refreshToken: "rt-user-a",
			bearerToken:  "Bearer " + signTestAccessToken(t, "user-a"),
			ownerByToken: map[string]string{"rt-user-a": "user-a"},
			findErr:      errors.New("db down"),
			wantErr:      errAny,
		},
		{
			name:         "invalid bearer token falls back to refresh token credential",
			refreshToken: "rt-user-a",
			bearerToken:  "Bearer not-a-valid-jwt",
			wantRevoked:  1,
		},
		{
			name:         "revoke failure returns ErrIdentityProvider",
			refreshToken: "rt-user-a",
			revokeErr:    errors.New("idp down"),
			wantErr:      domain.ErrIdentityProvider,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			idp := &logoutMockIdP{mockIdentityClient: newMockIdentityClient(), revokeErr: tt.revokeErr}
			svc := newAuthServiceForTest(&config.Config{}, idp, newMockUserRepository(), newMockAuditLogRepository())
			if !tt.noOwnerStore {
				owners := newMemoryTokenOwners(tt.ownerByToken)
				owners.findErr = tt.findErr
				svc.UseRefreshTokenOwners(owners)
			}
			err := svc.Logout(context.Background(), tt.refreshToken, tt.bearerToken, tt.authUserID)
			switch {
			case tt.wantErr == errAny:
				if err == nil || errors.Is(err, domain.ErrPermissionDenied) {
					t.Fatalf("Logout() err = %v, want a failure that is not a permission refusal", err)
				}
			case !errors.Is(err, tt.wantErr):
				t.Fatalf("Logout() err = %v, want %v", err, tt.wantErr)
			}
			if len(idp.revoked) != tt.wantRevoked {
				t.Fatalf("revoked count = %d, want %d", len(idp.revoked), tt.wantRevoked)
			}
		})
	}
}

// errAny marks a case that must fail, whatever the error.
var errAny = errors.New("any error")

// A token handed out at sign-in or on refresh is the signed-in user's: they can sign it out with
// their own bearer, a refresh with it afterwards is refused, and another user can't sign it out.
func TestLogout_WithBearer_RevokesTokensIssuedAtLoginAndRefresh(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	idp := &revokingIdP{mockIdentityClient: newMockIdentityClient(), dead: map[string]bool{}}
	repo := newMockUserRepository()
	svc := newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())
	owners := newMemoryTokenOwners(nil)
	svc.UseRefreshTokenOwners(owners)

	login, err := svc.LoginWithDirectGrant(ctx, service.LoginRequestDTO{Username: "sarah.teacher", Password: "Secret123!"}, "127.0.0.1", "test")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	for hash := range owners.byHash {
		if hash == login.RefreshToken {
			t.Fatal("the refresh token itself was stored, want only its hash")
		}
	}

	refreshed, err := svc.RefreshToken(ctx, login.RefreshToken)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if refreshed.RefreshToken == login.RefreshToken {
		t.Fatal("test IdP must rotate the refresh token")
	}

	other := "Bearer " + signTestAccessToken(t, "kc-someone-else")
	for _, token := range []string{login.RefreshToken, refreshed.RefreshToken} {
		if err := svc.Logout(ctx, token, other, ""); !errors.Is(err, domain.ErrPermissionDenied) {
			t.Fatalf("logout of %s by another user = %v, want ErrPermissionDenied", token, err)
		}
	}
	if len(idp.revoked) != 0 {
		t.Fatalf("revoked %v after refused logouts, want none", idp.revoked)
	}

	if err := svc.Logout(ctx, refreshed.RefreshToken, "Bearer "+refreshed.AccessToken, ""); err != nil {
		t.Fatalf("logout with the owner's bearer: %v", err)
	}
	if _, err := svc.RefreshToken(ctx, refreshed.RefreshToken); !errors.Is(err, domain.ErrInvalidRefreshToken) {
		t.Fatalf("refresh after logout = %v, want ErrInvalidRefreshToken", err)
	}
}

func TestLoginAndRefresh_SucceedWhenTheTokenOwnerCannotBeRecorded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	idp := &revokingIdP{mockIdentityClient: newMockIdentityClient(), dead: map[string]bool{}}
	svc := newAuthServiceForTest(&config.Config{}, idp, newMockUserRepository(), newMockAuditLogRepository())
	owners := newMemoryTokenOwners(nil)
	owners.recordErr = errors.New("database is down")
	svc.UseRefreshTokenOwners(owners)

	login, err := svc.LoginWithDirectGrant(ctx, service.LoginRequestDTO{Username: "sarah.teacher", Password: "Secret123!"}, "127.0.0.1", "test")
	if err != nil {
		t.Fatalf("login with an unwritable owner store = %v, want success", err)
	}
	refreshed, err := svc.RefreshToken(ctx, login.RefreshToken)
	if err != nil {
		t.Fatalf("refresh with an unwritable owner store = %v, want success", err)
	}

	if err := svc.Logout(ctx, refreshed.RefreshToken, "Bearer "+refreshed.AccessToken, ""); !errors.Is(err, domain.ErrRefreshTokenOwnerUnknown) {
		t.Fatalf("logout with a bearer of an unrecorded token = %v, want ErrRefreshTokenOwnerUnknown", err)
	}
	if len(idp.revoked) != 0 {
		t.Fatalf("revoked %v, want none while the owner is unknown", idp.revoked)
	}
	if err := svc.Logout(ctx, refreshed.RefreshToken, "", ""); err != nil {
		t.Fatalf("logout without a bearer = %v, want the token revoked", err)
	}
	if len(idp.revoked) != 1 || idp.revoked[0] != refreshed.RefreshToken {
		t.Fatalf("revoked %v, want only the refreshed token", idp.revoked)
	}
}

// revokingIdP rotates refresh tokens, refuses revoked ones and refuses introspection like Zitadel.
type revokingIdP struct {
	*mockIdentityClient
	mu      sync.Mutex
	dead    map[string]bool
	revoked []string
	issued  int
}

func (r *revokingIdP) RefreshToken(ctx context.Context, refreshToken string) (*iamclaims.TokenResponse, error) {
	r.mu.Lock()
	if r.dead[refreshToken] {
		r.mu.Unlock()
		return nil, iamclaims.ErrInvalidRefreshToken
	}
	r.dead[refreshToken] = true // rotation: the old token is spent
	r.issued++
	next := fmt.Sprintf("%s-rotated-%d", refreshToken, r.issued)
	r.mu.Unlock()
	resp, err := r.mockIdentityClient.RefreshToken(ctx, refreshToken)
	if err != nil {
		return nil, err
	}
	resp.RefreshToken = next
	return resp, nil
}

func (r *revokingIdP) RevokeToken(_ context.Context, refreshToken string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dead[refreshToken] = true
	r.revoked = append(r.revoked, refreshToken)
	return nil
}

func (r *revokingIdP) IntrospectToken(context.Context, string) (string, bool, error) {
	return "", false, errors.New(`zitadel introspect request failed (status 400): {"error":"invalid_client"}`)
}
