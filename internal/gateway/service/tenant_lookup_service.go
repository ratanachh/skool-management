package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/ratanachh/skool-management/internal/gateway/tenantresolver"
	"github.com/ratanachh/skool-management/pkg/platformclient"
)

var (
	ErrSubdomainRequired        = errors.New("subdomain parameter is required")
	ErrTenantNotFound           = errors.New("school subdomain not found")
	ErrTenantServiceUnavailable = errors.New("tenant service is unavailable")
)

// TenantResolver loads a tenant by subdomain (satisfied by *tenantresolver.Resolver).
type TenantResolver interface {
	Resolve(ctx context.Context, subdomain string) (item tenantresolver.Tenant, fromCache bool, err error)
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
	features FeatureChecker
}

// FeatureChecker reports whether a school has a feature. Satisfied by *PlatformPolicyService.
type FeatureChecker interface {
	FeatureEnabled(tenantID string, flag string) bool
}

// UseFeatures has the lookup reflect the school's feature flags.
func (s *TenantLookupService) UseFeatures(features FeatureChecker) {
	s.features = features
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
	parentSignup := tenant.ParentSelfRegistration
	if parentSignup && s.features != nil {
		parentSignup = s.features.FeatureEnabled(tenant.TenantID, platformclient.FeatureParentPortal)
	}
	return &TenantLookupDTO{
		TenantID: tenant.TenantID, Subdomain: tenant.Subdomain, SchoolName: tenant.Name,
		Status: tenant.Status, PrimaryColor: tenant.PrimaryColor, LogoURL: tenant.LogoURL,
		ParentSelfRegistration: parentSignup,
		IsCachedInRAM:          fromCache,
	}, nil
}
