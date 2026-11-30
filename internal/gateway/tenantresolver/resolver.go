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
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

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
	if !canBeHostName(subdomain) {
		return Tenant{}, false, ErrTenantNotFound
	}
	if cached, ok := r.cache.lookup(subdomain); ok {
		if cached.NotFound {
			return Tenant{}, true, ErrTenantNotFound
		}
		return cached, true, nil
	}

	// Everything below keeps the name past this request, and a name read from a request may share
	// its memory, so it gets its own copy.
	subdomain = strings.Clone(subdomain)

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
		item, _ := res.Val.(Tenant)
		if (res.Err == nil || errors.Is(res.Err, ErrTenantNotFound)) && item.Subdomain != subdomain {
			// A shared answer about another name is no answer. Load once for the name asked.
			item, res.Err = r.load(context.Background(), subdomain)
		}
		if res.Err != nil {
			return Tenant{}, false, res.Err
		}
		return item, false, nil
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

// maxHostName is the longest a DNS name can be.
const maxHostName = 253

// canBeHostName reports whether name could be a stored subdomain or custom domain. It refuses only
// what no host name contains: custom domains aren't checked when they are stored, so anything else
// is looked up. The cache's entry limit, not this check, bounds how many names are kept.
func canBeHostName(name string) bool {
	if name == "" || len(name) > maxHostName || !utf8.ValidString(name) {
		return false
	}
	return !strings.ContainsFunc(name, func(char rune) bool {
		return unicode.IsControl(char) || unicode.IsSpace(char) || strings.ContainsRune("/\\?#@%\"<>{}|^`,", char)
	})
}

// load asks tenant-service for a school and keeps the answer, also when there is no such school. The
// returned Tenant names the subdomain loaded in both cases.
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
		missing := Tenant{Subdomain: subdomain, NotFound: true}
		r.cache.store(missing, r.negativeTTL)
		return missing, ErrTenantNotFound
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
		return Tenant{Subdomain: subdomain, NotFound: true}, ErrTenantNotFound
	}

	item := Tenant{
		TenantID: body.Data.ID, Subdomain: subdomain, Name: body.Data.Name, Status: body.Data.Status,
		LogoURL: body.Data.Branding.LogoURL, PrimaryColor: body.Data.Branding.PrimaryColor,
		ParentSelfRegistration: body.Data.ParentSelfRegistration,
	}
	r.cache.store(item, r.ttl)
	return item, nil
}
