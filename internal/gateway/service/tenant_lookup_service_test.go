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

// The sign-in page shows the logo before anyone signs in: only the school's own public file or an
// https URL is offered, never a path that answers 401, a private file or another school's folder.
func TestTenantLookupService_OffersOnlyTheSchoolsOwnPublicLogo(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		logo string
		want string
	}{
		{"own public asset", "/api/v1/assets/public/t1/branding/logo.png", "/api/v1/assets/public/t1/branding/logo.png"},
		{"dots inside a file name", "/api/v1/assets/public/t1/branding/a..b.png", "/api/v1/assets/public/t1/branding/a..b.png"},
		{"https url", "https://cdn.example.com/logo.png", "https://cdn.example.com/logo.png"},
		{"no logo", "", ""},
		{"placeholder from school creation", "/branding/green-logo.png", ""},
		{"placeholder under the api", "/api/v1/branding/green-logo.png", ""},
		{"private asset", "/api/v1/assets/private/t1/branding/logo.png", ""},
		{"another school's public asset", "/api/v1/assets/public/t2/branding/logo.png", ""},
		{"tenant id as a prefix of another", "/api/v1/assets/public/t10/logo.png", ""},
		{"shared root file", "/api/v1/assets/public/school-logo.png", ""},
		{"own folder only", "/api/v1/assets/public/t1/", ""},
		{"dot segments out of the folder", "/api/v1/assets/public/t1/../t2/logo.png", ""},
		{"encoded dot segments", "/api/v1/assets/public/t1/%2e%2e/t2/logo.png", ""},
		{"backslash", "/api/v1/assets/public/t1/..\\t2/logo.png", ""},
		{"dot segment", "/api/v1/assets/public/t1/./logo.png", ""},
		{"empty segment", "/api/v1/assets/public/t1//logo.png", ""},
		{"query", "/api/v1/assets/public/t1/logo.png?x=1", ""},
		{"plain http", "http://cdn.example.com/logo.png", ""},
		{"https with credentials", "https://user:pw@cdn.example.com/logo.png", ""},
		{"https without host", "https:///logo.png", ""},
		{"script url", "javascript:alert(1)", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			item := tenantresolver.Tenant{TenantID: "t1", Subdomain: "green", Name: "Greenwood", Status: "ACTIVE", LogoURL: tt.logo}
			dto, err := service.NewTenantLookupService(fakeResolver{item: item}).Lookup(context.Background(), "green")
			if err != nil {
				t.Fatal(err)
			}
			if dto.LogoURL != tt.want {
				t.Errorf("logo = %q, want %q", dto.LogoURL, tt.want)
			}
		})
	}
}
