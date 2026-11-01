package auth_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/handler"
	"github.com/ratanachh/skool-management/internal/auth/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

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
