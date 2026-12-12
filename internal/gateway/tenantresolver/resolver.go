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

	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
	"go.uber.org/zap"
	"golang.org/x/sync/singleflight"
)

// DefaultTTL and DefaultStatusTTL bound how long a school stays cached. A status change drops the
// school's entries at once (see Forget and the gateway's status listener); the TTLs only cover the
// time the gateway can't hear those changes, so they are short.
const (
	DefaultTTL         = time.Minute
	DefaultNegativeTTL = 30 * time.Second
	DefaultStatusTTL   = 30 * time.Second
	fetchTimeout       = 3 * time.Second
)

// DefaultStaleStatusWindow is how long after its last successful read a school's status may still
// be used while tenant-service can't be reached. Without it every signed-in request fails once the
// 30 s status cache expires during a tenant-service restart or a database failover. Five minutes
// covers a restart or failover with room to spare, and is well inside an access token's lifetime;
// it is also the longest a suspension could go unapplied if its NATS event were lost while
// tenant-service went down. A status change heard over NATS drops the last known status, so a
// suspension the gateway heard of is never undone by this window.
const DefaultStaleStatusWindow = 5 * time.Minute

var ErrTenantNotFound = errors.New("tenant subdomain not found")

// Statuses in which a school may not be used. Mirrored from tenant-service's domain.
const (
	statusSuspended   = "SUSPENDED"
	statusDeactivated = "DEACTIVATED"
)

// StatusSource reads a school's status by its ID. Satisfied by *tenantclient.Client.
type StatusSource interface {
	GetStatus(ctx context.Context, tenantID string) (*tenantclient.Status, error)
}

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

// InService reports whether the school may be used: it is neither suspended nor deactivated.
func (t Tenant) InService() bool {
	return t.Status != statusSuspended && t.Status != statusDeactivated
}

type Resolver struct {
	cache *tenantCache
	// statuses keeps each school's status by tenant ID, in a Tenant whose Subdomain field is the ID.
	statuses *tenantCache
	// lastStatuses keeps each school's last successfully read status for the stale window, to answer
	// with while tenant-service can't be reached.
	lastStatuses *tenantCache
	staleWindow  time.Duration
	status       StatusSource
	statusTTL    time.Duration
	baseURL      string
	client       *http.Client
	ttl          time.Duration
	negativeTTL  time.Duration
	group        singleflight.Group
}

// New builds a resolver that loads tenants from tenant-service at baseURL
// (e.g. "http://127.0.0.1:8082") through its public discovery endpoint.
func New(baseURL string, ttl time.Duration) *Resolver {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	return &Resolver{
		cache:        newTenantCache(defaultMaxCacheEntries, time.Now),
		statuses:     newTenantCache(defaultMaxCacheEntries, time.Now),
		lastStatuses: newTenantCache(defaultMaxCacheEntries, time.Now),
		staleWindow:  DefaultStaleStatusWindow,
		statusTTL:    DefaultStatusTTL,
		baseURL:      baseURL,
		client:       &http.Client{Timeout: fetchTimeout},
		ttl:          ttl,
		negativeTTL:  DefaultNegativeTTL,
	}
}

// UseStatusSource lets the resolver check a school's status by its ID (TenantInService).
func (r *Resolver) UseStatusSource(source StatusSource) {
	r.status = source
}

// Resolve returns the tenant for a subdomain. fromCache reports whether the entry was served
// from memory rather than freshly loaded from the database.
func (r *Resolver) Resolve(ctx context.Context, subdomain string) (item Tenant, fromCache bool, err error) {
	if !canBeHostName(subdomain) {
		return Tenant{}, false, ErrTenantNotFound
	}
	if cached, ok := r.cache.lookup(subdomain); ok {
		if cached.NotFound || !cached.InService() {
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
		if !item.InService() {
			return Tenant{}, false, ErrTenantNotFound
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
// what no host name contains; tenant-service checks the rest. The cache's entry limit, not this
// check, bounds how many names are kept.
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

// TenantInService reports whether the school with this ID may be used: it exists and is neither
// suspended nor deactivated. Answers are cached for the status TTL. While tenant-service can't be
// reached, the last status read in the stale window answers, whether it allows or refuses. An error
// means the status could not be read, never that the school is in service.
func (r *Resolver) TenantInService(ctx context.Context, tenantID string) (bool, error) {
	if r.status == nil {
		return false, errors.New("no tenant status source configured")
	}
	if cached, ok := r.statuses.lookup(tenantID); ok {
		return !cached.NotFound && cached.InService(), nil
	}
	tenantID = strings.Clone(tenantID)
	result := r.group.DoChan("status/"+tenantID, func() (any, error) {
		return r.loadStatus(context.Background(), tenantID)
	})
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case res := <-result:
		item, _ := res.Val.(Tenant)
		if res.Err != nil {
			return false, res.Err
		}
		if item.TenantID != tenantID {
			return false, errors.New("tenant status answered for another school")
		}
		return !item.NotFound && item.InService(), nil
	}
}

// loadStatus asks tenant-service for a school's status and keeps the answer.
func (r *Resolver) loadStatus(ctx context.Context, tenantID string) (Tenant, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	status, err := r.status.GetStatus(ctx, tenantID)
	if errors.Is(err, tenantclient.ErrTenantNotFound) {
		// An answer, not an outage: the school is gone, so what was known about it no longer holds.
		r.lastStatuses.forget(tenantID, "")
		return Tenant{}, fmt.Errorf("failed to read tenant status: %w", err)
	}
	if err != nil {
		return r.lastKnownStatus(tenantID, err)
	}
	item := Tenant{TenantID: tenantID, Subdomain: tenantID, Status: status.Status}
	if !status.InService {
		item.Status = statusSuspended
	}
	r.statuses.store(item, r.statusTTL)
	r.lastStatuses.store(item, r.staleWindow)
	return item, nil
}

// lastKnownStatus answers for a school whose status couldn't be read with the last status read in
// the stale window, and keeps it as the current answer for one status TTL (never past the window),
// so requests don't each wait on the unreachable service. With none, readErr is the answer.
func (r *Resolver) lastKnownStatus(tenantID string, readErr error) (Tenant, error) {
	last, left, ok := r.lastStatuses.lookupUntil(tenantID)
	if !ok {
		return Tenant{}, fmt.Errorf("failed to read tenant status: %w", readErr)
	}
	logger.Warn("Can't read a school's status from tenant-service: using its last known status",
		zap.String("tenant_id", tenantID), zap.String("status", last.Status),
		zap.Duration("usable_for", left), zap.Error(readErr))
	r.statuses.store(last, min(r.statusTTL, left))
	return last, nil
}

// Forget drops what is cached about a school: its subdomain entry, any entry naming its tenant ID,
// and its status. The next request loads it again.
func (r *Resolver) Forget(tenantID string, subdomain string) {
	r.cache.forget(subdomain, tenantID)
	r.statuses.forget(tenantID, "")
	r.lastStatuses.forget(tenantID, "")
}

// ForgetAll drops every cached school.
func (r *Resolver) ForgetAll() {
	r.cache.clear()
	r.statuses.clear()
	r.lastStatuses.clear()
}
