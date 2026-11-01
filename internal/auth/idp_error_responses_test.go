package auth_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/auth/handler"
	"github.com/ratanachh/skool-management/internal/auth/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
)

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
