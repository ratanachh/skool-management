package auth_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/handler"
	"github.com/ratanachh/skool-management/internal/auth/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
)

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

func TestLoginHandler_StatusCodes(t *testing.T) {
	outage := errors.New("zitadel POST /v2/sessions failed (status 500)")
	tests := []struct {
		name       string
		idpErr     error
		locked     bool
		body       string
		wantStatus int
		wantError  string
	}{
		{name: "success", body: `{"username":"sarah.teacher","password":"TeacherSecret123!"}`, wantStatus: fiber.StatusOK},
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
			app := fiber.New()
			handler.NewAuthHandler(newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())).RegisterRoutes(app.Group("/api/v1"))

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
