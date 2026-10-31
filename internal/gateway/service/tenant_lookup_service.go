package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/ratanachh/skool-management/pkg/cache"
	"github.com/ratanachh/skool-management/pkg/tenantresolver"
)

var (
	ErrSubdomainRequired        = errors.New("subdomain parameter is required")
	ErrTenantNotFound           = errors.New("school subdomain not found")
	ErrTenantServiceUnavailable = errors.New("tenant service is unavailable")
)

// TenantResolver loads a tenant by subdomain (satisfied by *tenantresolver.Resolver).
type TenantResolver interface {
	Resolve(ctx context.Context, subdomain string) (item cache.TenantCacheItem, fromCache bool, err error)
}

// TenantLookupDTO is the public school-discovery payload (branding for the login screen).
type TenantLookupDTO struct {
	TenantID               string `json:"tenant_id"`
	Subdomain              string `json:"subdomain"`
	SchoolName             string `json:"school_name"`
	Status                 string `json:"status"`
	PrimaryColor           string `json:"primary_color"`
	LogoURL                string `json:"logo_url"`
	ParentSelfRegistration bool   `json:"parent_self_registration"`
	IsCachedInRAM          bool   `json:"is_cached_in_ram"`
}

// TenantLookupService resolves school subdomains from the tenant database (cached with a TTL).
type TenantLookupService struct {
	resolver TenantResolver
}

func NewTenantLookupService(resolver TenantResolver) *TenantLookupService {
	return &TenantLookupService{resolver: resolver}
}

func (s *TenantLookupService) Lookup(ctx context.Context, subdomain string) (*TenantLookupDTO, error) {
	if subdomain == "" {
		return nil, ErrSubdomainRequired
	}
	tenant, fromCache, err := s.resolver.Resolve(ctx, subdomain)
	if err != nil {
		if errors.Is(err, tenantresolver.ErrTenantNotFound) {
			return nil, ErrTenantNotFound
		}
		return nil, fmt.Errorf("%w: %v", ErrTenantServiceUnavailable, err)
	}
	return &TenantLookupDTO{
		TenantID: tenant.TenantID, Subdomain: tenant.Subdomain, SchoolName: tenant.Name,
		Status: tenant.Status, PrimaryColor: tenant.PrimaryColor, LogoURL: tenant.LogoURL,
		ParentSelfRegistration: tenant.ParentSelfRegistration,
		IsCachedInRAM:          fromCache,
	}, nil
}
