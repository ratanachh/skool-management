// Package tenantresolver resolves school subdomains to tenants for the API gateway. The tenant
// database is the source of truth: entries are served from a local L1 cache and reloaded from
// tenant-service once their TTL expires.
package tenantresolver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	DefaultTTL         = 5 * time.Minute
	DefaultNegativeTTL = 30 * time.Second
	fetchTimeout       = 3 * time.Second
)

var ErrTenantNotFound = errors.New("tenant subdomain not found")

// Tenant is what the gateway keeps about a school.
type Tenant struct {
	TenantID     string
	Subdomain    string
	Name         string
	Status       string
	LogoURL      string
	PrimaryColor string
	// ParentSelfRegistration lets the login page offer the sign-up link.
	ParentSelfRegistration bool
	// NotFound marks a negative entry: the subdomain was looked up in the database and does not
	// exist, cached briefly so unknown subdomains cannot hammer the tenant service.
	NotFound bool
}

type Resolver struct {
	cache       *tenantCache
	baseURL     string
	client      *http.Client
	ttl         time.Duration
	negativeTTL time.Duration
	group       singleflight.Group
}

// New builds a resolver that loads tenants from tenant-service at baseURL
// (e.g. "http://127.0.0.1:8082") through its public discovery endpoint.
func New(baseURL string, ttl time.Duration) *Resolver {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	return &Resolver{
		cache:       newTenantCache(defaultMaxCacheEntries, time.Now),
		baseURL:     baseURL,
		client:      &http.Client{Timeout: fetchTimeout},
		ttl:         ttl,
		negativeTTL: DefaultNegativeTTL,
	}
}

// Resolve returns the tenant for a subdomain. fromCache reports whether the entry was served
// from memory rather than freshly loaded from the database.
func (r *Resolver) Resolve(ctx context.Context, subdomain string) (item Tenant, fromCache bool, err error) {
	if cached, ok := r.cache.lookup(subdomain); ok {
		if cached.NotFound {
			return Tenant{}, true, ErrTenantNotFound
		}
		return cached, true, nil
	}

	// Collapse concurrent misses for the same subdomain into one database round trip. The shared
	// load outlives any one caller, so a caller that gives up can't fail the others waiting on it.
	// It takes no caller's context at all, not even detached: a request's context may be recycled
	// by the HTTP server once that caller has returned. load's own fetchTimeout bounds it.
	result := r.group.DoChan(subdomain, func() (any, error) {
		return r.load(context.Background(), subdomain)
	})
	select {
	case <-ctx.Done():
		return Tenant{}, false, ctx.Err()
	case res := <-result:
		if res.Err != nil {
			return Tenant{}, false, res.Err
		}
		return res.Val.(Tenant), false, nil
	}
}

// ResolveTenantID satisfies middleware.TenantIDResolver.
func (r *Resolver) ResolveTenantID(ctx context.Context, subdomain string) (string, bool) {
	item, _, err := r.Resolve(ctx, subdomain)
	if err != nil {
		return "", false
	}
	return item.TenantID, true
}

func (r *Resolver) load(ctx context.Context, subdomain string) (Tenant, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()

	endpoint := fmt.Sprintf("%s/api/v1/tenants/public/%s", r.baseURL, url.PathEscape(subdomain))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Tenant{}, fmt.Errorf("failed to build tenant lookup request: %w", err)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return Tenant{}, fmt.Errorf("tenant service unreachable: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		r.cache.store(Tenant{Subdomain: subdomain, NotFound: true}, r.negativeTTL)
		return Tenant{}, ErrTenantNotFound
	default:
		return Tenant{}, fmt.Errorf("tenant service returned status %d", resp.StatusCode)
	}

	var body struct {
		Data struct {
			ID        string `json:"id"`
			Name      string `json:"name"`
			Subdomain string `json:"subdomain"`
			Status    string `json:"status"`
			Branding  struct {
				LogoURL      string `json:"logo_url"`
				PrimaryColor string `json:"primary_color"`
			} `json:"branding"`
			ParentSelfRegistration bool `json:"parent_self_registration"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return Tenant{}, fmt.Errorf("failed to decode tenant lookup response: %w", err)
	}
	if body.Data.ID == "" {
		return Tenant{}, ErrTenantNotFound
	}

	item := Tenant{
		TenantID: body.Data.ID, Subdomain: subdomain, Name: body.Data.Name, Status: body.Data.Status,
		LogoURL: body.Data.Branding.LogoURL, PrimaryColor: body.Data.Branding.PrimaryColor,
		ParentSelfRegistration: body.Data.ParentSelfRegistration,
	}
	r.cache.store(item, r.ttl)
	return item, nil
}
