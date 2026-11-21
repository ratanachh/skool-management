package auth_test

import (
	"context"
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
	"github.com/ratanachh/skool-management/pkg/rbac"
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

func TestRBACPermissionMatrix(t *testing.T) {
	superAdmin := &domain.UserAccount{Role: rbac.RoleSuperAdmin}
	teacher := &domain.UserAccount{
		Role: rbac.RoleTeacher,
		CustomPermissions: []string{
			rbac.PermSettingsWrite, // Custom override
		},
	}
	student := &domain.UserAccount{Role: rbac.RoleStudent}

	tests := []struct {
		name       string
		user       *domain.UserAccount
		permission string
		expected   bool
	}{
		{"superadmin has tenant write", superAdmin, rbac.PermTenantWrite, true},
		{"superadmin has all permissions", superAdmin, "non_existent:action", true},
		{"teacher has grades write", teacher, rbac.PermGradesWrite, true},
		{"teacher has attendance write", teacher, rbac.PermAttendanceWrite, true},
		{"teacher has custom settings write", teacher, rbac.PermSettingsWrite, true},
		{"teacher cannot delete tenants", teacher, rbac.PermTenantDelete, false},
		{"student has academic read", student, rbac.PermAcademicRead, true},
		{"student cannot write grades", student, rbac.PermGradesWrite, false},
		{"student cannot write attendance", student, rbac.PermAttendanceWrite, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hasPerm := tt.user.HasPermission(tt.permission)
			if hasPerm != tt.expected {
				t.Errorf("User with role %s HasPermission(%s) = %v, expected %v",
					tt.user.Role, tt.permission, hasPerm, tt.expected)
			}
		})
	}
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
