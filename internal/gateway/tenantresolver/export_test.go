package tenantresolver

import "time"

// CacheForTest exposes the unexported cache to the black-box tests.
type CacheForTest struct{ cache *tenantCache }

func NewCacheForTest(maxEntries int, now func() time.Time) *CacheForTest {
	return &CacheForTest{cache: newTenantCache(maxEntries, now)}
}

func (c *CacheForTest) Lookup(subdomain string) (Tenant, bool) { return c.cache.lookup(subdomain) }

func (c *CacheForTest) Store(tenant Tenant, ttl time.Duration) { c.cache.store(tenant, ttl) }

func (c *CacheForTest) Len() int {
	c.cache.mu.RLock()
	defer c.cache.mu.RUnlock()
	return len(c.cache.items)
}

// StoreUnder keeps tenant under a name it does not carry.
func (c *CacheForTest) StoreUnder(subdomain string, tenant Tenant, ttl time.Duration) {
	c.cache.items[subdomain] = cacheEntry{tenant: tenant, expiresAt: c.cache.now().Add(ttl)}
}

// SetMaxEntries limits the resolver's cache, and Entries counts what it holds.
func (r *Resolver) SetMaxEntries(entries int) { r.cache.maxEntries = entries }

func (r *Resolver) Entries() int { return (&CacheForTest{cache: r.cache}).Len() }

// ShareLoad has callers asking for subdomain share an answer, given once release is closed.
func (r *Resolver) ShareLoad(subdomain string, answer Tenant, err error, release <-chan struct{}) {
	r.group.DoChan(subdomain, func() (any, error) {
		<-release
		return answer, err
	})
}

// SetClock has the resolver's cache read the time from now. Call it before the first lookup.
func (r *Resolver) SetClock(now func() time.Time) {
	r.cache.now = now
	r.statuses.now = now
	r.lastStatuses.now = now
}
