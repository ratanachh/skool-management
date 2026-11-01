package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
)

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
