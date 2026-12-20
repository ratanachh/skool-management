package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/internal/gateway/tenantresolver"
)

type fakeResolver struct {
	item      tenantresolver.Tenant
	fromCache bool
	err       error
}

func (f fakeResolver) Resolve(context.Context, string) (tenantresolver.Tenant, bool, error) {
	return f.item, f.fromCache, f.err
}

func TestTenantLookupService_Lookup(t *testing.T) {
	t.Parallel()
	item := tenantresolver.Tenant{TenantID: "t1", Subdomain: "green", Name: "Greenwood", Status: "ACTIVE", PrimaryColor: "#0a0", LogoURL: "/l.png"}
	tests := []struct {
		name      string
		subdomain string
		resolver  fakeResolver
		wantErr   error
	}{
		{"ok", "green", fakeResolver{item: item, fromCache: true}, nil},
		{"blank subdomain", "", fakeResolver{}, service.ErrSubdomainRequired},
		{"not found", "ghost", fakeResolver{err: tenantresolver.ErrTenantNotFound}, service.ErrTenantNotFound},
		{"upstream down", "green", fakeResolver{err: errors.New("dial tcp")}, service.ErrTenantServiceUnavailable},
	}
	for _, tt := range tests {
		dto, err := service.NewTenantLookupService(tt.resolver).Lookup(context.Background(), tt.subdomain)
		if !errors.Is(err, tt.wantErr) {
			t.Errorf("%s: err = %v, want %v", tt.name, err, tt.wantErr)
			continue
		}
		if err == nil && (dto.TenantID != "t1" || dto.SchoolName != "Greenwood" || !dto.IsCachedInRAM || dto.PrimaryColor != "#0a0") {
			t.Errorf("%s: dto = %+v", tt.name, dto)
		}
	}
}
