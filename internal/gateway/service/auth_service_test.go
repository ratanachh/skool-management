package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
)

type fakeValidator struct {
	claims *iamclaims.TokenClaims
	err    error
}

func (f fakeValidator) ValidateToken(context.Context, string) (*iamclaims.TokenClaims, error) {
	return f.claims, f.err
}

func TestAuthService_Authenticate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	claims := &iamclaims.TokenClaims{UserID: "u1", Username: "ann", Email: "a@x.io", TenantID: "t1", TenantSubdomain: "green", Roles: []string{"TEACHER"}}

	if _, err := service.NewAuthService(fakeValidator{}).Authenticate(ctx, ""); !errors.Is(err, service.ErrMissingCredentials) {
		t.Errorf("empty header: %v", err)
	}
	if _, err := service.NewAuthService(fakeValidator{err: errors.New("expired")}).Authenticate(ctx, "Bearer x"); !errors.Is(err, service.ErrInvalidToken) {
		t.Errorf("bad token: %v", err)
	}

	id, err := service.NewAuthService(fakeValidator{claims: claims}).Authenticate(ctx, "Bearer x")
	if err != nil || id.UserID != "u1" || id.TenantID != "t1" {
		t.Fatalf("identity: %+v err=%v", id, err)
	}
	h := id.ForwardHeaders()
	if h["X-User-ID"] != "u1" || h["X-Tenant-ID"] != "t1" || h["X-Tenant-Subdomain"] != "green" || h["X-User-Email"] != "a@x.io" {
		t.Errorf("headers: %v", h)
	}

	noTenant, err := service.NewAuthService(fakeValidator{claims: &iamclaims.TokenClaims{UserID: "u2", Roles: []string{"SUPER_ADMIN"}}}).Authenticate(ctx, "Bearer x")
	if err != nil {
		t.Fatalf("no tenant: %v", err)
	}
	if _, ok := noTenant.ForwardHeaders()["X-Tenant-ID"]; ok {
		t.Error("tenant headers must be omitted when the token has no tenant")
	}

	for _, roles := range [][]string{nil, {"WIZARD"}} {
		claims := &iamclaims.TokenClaims{UserID: "u3", TenantID: "t1", Roles: roles}
		if _, err := service.NewAuthService(fakeValidator{claims: claims}).Authenticate(ctx, "Bearer x"); !errors.Is(err, service.ErrNoRole) {
			t.Errorf("roles %v: err = %v, want ErrNoRole", roles, err)
		}
	}
}
