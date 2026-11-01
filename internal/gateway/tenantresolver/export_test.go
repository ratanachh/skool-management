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
