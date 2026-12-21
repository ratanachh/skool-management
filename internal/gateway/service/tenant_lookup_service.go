package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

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
		Status: tenant.Status, PrimaryColor: tenant.PrimaryColor, LogoURL: publicLogoURL(tenant.TenantID, tenant.LogoURL),
		ParentSelfRegistration: parentSignup,
		IsCachedInRAM:          fromCache,
	}, nil
}

// publicLogoURL returns the logo a sign-in page may show before anyone has signed in: a file under
// the school's own public assets, or an https URL. Anything else (an older placeholder such as
// /branding/<school>-logo.png, a private asset, another school's file) is left out, so the page
// shows its own default instead of asking for a file that answers 401 or does not exist.
func publicLogoURL(tenantID string, raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "https://") {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Host == "" || parsed.User != nil {
			return ""
		}
		return raw
	}
	if tenantID == "" {
		return ""
	}
	file, ok := strings.CutPrefix(raw, "/api/v1/assets/public/"+tenantID+"/")
	// A browser resolves dot-segments before it asks, so a path that could leave the school's
	// folder (a dot-segment, an escape, a backslash, an empty segment) or carry a query is refused.
	if !ok || strings.ContainsAny(file, "%\\?#") {
		return ""
	}
	for _, segment := range strings.Split(file, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return ""
		}
	}
	return raw
}
