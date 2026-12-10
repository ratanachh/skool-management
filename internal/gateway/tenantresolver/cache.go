package tenantresolver

import (
	"sync"
	"time"
)

const (
	// defaultMaxCacheEntries bounds memory: subdomains come from the client-controlled Host header,
	// so without a limit anyone could grow this map by asking for made-up schools.
	defaultMaxCacheEntries = 10_000
	sweepInterval          = time.Minute
)

// tenantCache is an in-memory cache of tenants by subdomain, including short-lived negative entries.
// Expired entries are swept while storing, so it needs no background goroutine to stop.
type tenantCache struct {
	mu         sync.RWMutex
	items      map[string]cacheEntry
	maxEntries int
	lastSweep  time.Time
	now        func() time.Time
}

type cacheEntry struct {
	tenant    Tenant
	expiresAt time.Time
}

func newTenantCache(maxEntries int, now func() time.Time) *tenantCache {
	return &tenantCache{items: make(map[string]cacheEntry), maxEntries: maxEntries, now: now, lastSweep: now()}
}

// lookup returns the unexpired entry for a subdomain, negative entries included. An entry that
// names another school is a miss.
func (c *tenantCache) lookup(subdomain string) (Tenant, bool) {
	tenant, _, ok := c.lookupUntil(subdomain)
	return tenant, ok
}

// lookupUntil is lookup that also returns how long the entry has left.
func (c *tenantCache) lookupUntil(subdomain string) (Tenant, time.Duration, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	entry, exists := c.items[subdomain]
	now := c.now()
	if !exists || entry.tenant.Subdomain != subdomain || now.After(entry.expiresAt) {
		return Tenant{}, 0, false
	}
	return entry.tenant, entry.expiresAt.Sub(now), true
}

// store saves an entry that expires after ttl. When the cache is full a negative entry is dropped
// rather than stored, and a real tenant takes the place of a negative entry if there is one, so
// lookups of made-up subdomains can't push real schools out.
func (c *tenantCache) store(tenant Tenant, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	_, replacing := c.items[tenant.Subdomain]
	full := !replacing && len(c.items) >= c.maxEntries
	if full || now.Sub(c.lastSweep) >= sweepInterval {
		c.sweepLocked(now)
		full = !replacing && len(c.items) >= c.maxEntries
	}
	if full {
		if tenant.NotFound {
			return
		}
		c.evictLocked()
	}
	c.items[tenant.Subdomain] = cacheEntry{tenant: tenant, expiresAt: now.Add(ttl)}
}

func (c *tenantCache) sweepLocked(now time.Time) {
	c.lastSweep = now
	for subdomain, entry := range c.items {
		if now.After(entry.expiresAt) {
			delete(c.items, subdomain)
		}
	}
}

// evictLocked frees one slot, preferring a negative entry.
func (c *tenantCache) evictLocked() {
	victim := ""
	for subdomain, entry := range c.items {
		victim = subdomain
		if entry.tenant.NotFound {
			break
		}
	}
	delete(c.items, victim)
}

// forget drops the entry for name, and every entry for the school with tenantID when it is not "".
func (c *tenantCache) forget(name string, tenantID string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	delete(c.items, name)
	if tenantID == "" {
		return
	}
	for key, entry := range c.items {
		if entry.tenant.TenantID == tenantID {
			delete(c.items, key)
		}
	}
}

// clear drops every entry.
func (c *tenantCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.items = make(map[string]cacheEntry)
}
