package cache

import (
	"sync"
	"time"
)

type TenantCacheItem struct {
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
	NotFound  bool
	ExpiresAt time.Time
}

// L1TenantCache is an ultra-fast in-memory cache (< 100ns lookup)
// designed to serve 1,000,000+ requests/sec per API Gateway node with zero DB queries.
type L1TenantCache struct {
	mu    sync.RWMutex
	items map[string]*TenantCacheItem
}

func NewL1TenantCache() *L1TenantCache {
	c := &L1TenantCache{
		items: make(map[string]*TenantCacheItem),
	}
	// Background cleanup goroutine
	go c.startCleanupTimer()
	return c
}

func (c *L1TenantCache) Get(subdomain string) (string, bool) {
	item, ok := c.Lookup(subdomain)
	if !ok || item.NotFound {
		return "", false
	}
	return item.TenantID, true
}

// Lookup returns a copy of the unexpired entry for a subdomain (including negative entries).
// Expired entries are reported as absent so the caller reloads them from the database.
func (c *L1TenantCache) Lookup(subdomain string) (TenantCacheItem, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	item, exists := c.items[subdomain]
	if !exists || time.Now().After(item.ExpiresAt) {
		return TenantCacheItem{}, false
	}
	return *item, true
}

// SetItem stores a full entry that expires after ttl.
func (c *L1TenantCache) SetItem(item TenantCacheItem, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	item.ExpiresAt = time.Now().Add(ttl)
	c.items[item.Subdomain] = &item
}

func (c *L1TenantCache) Set(subdomain, tenantID, status string, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.items[subdomain] = &TenantCacheItem{
		TenantID:  tenantID,
		Subdomain: subdomain,
		Status:    status,
		ExpiresAt: time.Now().Add(ttl),
	}
}

func (c *L1TenantCache) Evict(subdomain string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.items, subdomain)
}

func (c *L1TenantCache) startCleanupTimer() {
	ticker := time.NewTicker(5 * time.Minute)
	for range ticker.C {
		c.mu.Lock()
		now := time.Now()
		for k, v := range c.items {
			if now.After(v.ExpiresAt) {
				delete(c.items, k)
			}
		}
		c.mu.Unlock()
	}
}
