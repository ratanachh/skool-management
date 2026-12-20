package tenantresolver_test

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/gateway/tenantresolver"
)

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newCache(maxEntries int) (*tenantresolver.CacheForTest, *clock) {
	clk := &clock{now: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}
	return tenantresolver.NewCacheForTest(maxEntries, clk.Now), clk
}

func school(name string) tenantresolver.Tenant {
	return tenantresolver.Tenant{Subdomain: name, TenantID: "id-" + name}
}

func unknown(name string) tenantresolver.Tenant {
	return tenantresolver.Tenant{Subdomain: name, NotFound: true}
}

func TestCache_Expiry(t *testing.T) {
	c, clk := newCache(10)
	c.Store(school("green"), time.Minute)

	if got, ok := c.Lookup("green"); !ok || got.TenantID != "id-green" {
		t.Fatalf("lookup = %+v, %v", got, ok)
	}
	clk.Advance(time.Minute + time.Second)
	if _, ok := c.Lookup("green"); ok {
		t.Error("an expired entry must read as absent")
	}
}

func TestCache_ExpiredEntriesAreSweptWhileStoring(t *testing.T) {
	c, clk := newCache(100)
	for i := range 10 {
		c.Store(unknown(fmt.Sprintf("ghost-%d", i)), 30*time.Second)
	}
	clk.Advance(2 * time.Minute)
	c.Store(school("green"), time.Minute)

	if c.Len() != 1 {
		t.Errorf("entries = %d, want only the fresh one", c.Len())
	}
}

func TestCache_MadeUpSubdomainsCantGrowItOrPushOutSchools(t *testing.T) {
	const maxEntries = 5
	c, _ := newCache(maxEntries)
	c.Store(school("green"), time.Hour)

	for i := range 1000 {
		c.Store(unknown(fmt.Sprintf("ghost-%d", i)), time.Minute)
	}

	if c.Len() > maxEntries {
		t.Errorf("entries = %d, want at most %d", c.Len(), maxEntries)
	}
	if _, ok := c.Lookup("green"); !ok {
		t.Error("a flood of made-up subdomains pushed out a real school")
	}
}

func TestCache_WhenFull(t *testing.T) {
	t.Run("a real school takes a negative entry's place", func(t *testing.T) {
		c, _ := newCache(2)
		c.Store(school("green"), time.Hour)
		c.Store(unknown("ghost"), time.Hour)
		c.Store(school("oak"), time.Hour)

		if _, ok := c.Lookup("ghost"); ok {
			t.Error("the negative entry should have been evicted")
		}
		for _, name := range []string{"green", "oak"} {
			if _, ok := c.Lookup(name); !ok {
				t.Errorf("%s should be cached", name)
			}
		}
	})
	t.Run("a made-up subdomain never evicts a real school", func(t *testing.T) {
		c, _ := newCache(2)
		c.Store(school("green"), time.Hour)
		c.Store(school("oak"), time.Hour)
		c.Store(unknown("ghost"), time.Hour)

		if _, ok := c.Lookup("ghost"); ok {
			t.Error("a negative entry shouldn't be stored in a cache full of schools")
		}
		for _, name := range []string{"green", "oak"} {
			if _, ok := c.Lookup(name); !ok {
				t.Errorf("%s was evicted by a made-up subdomain", name)
			}
		}
	})
	t.Run("a real school still fits when only schools are cached", func(t *testing.T) {
		c, _ := newCache(2)
		c.Store(school("green"), time.Hour)
		c.Store(school("oak"), time.Hour)
		c.Store(school("pine"), time.Hour)

		if _, ok := c.Lookup("pine"); !ok || c.Len() != 2 {
			t.Errorf("pine cached = %v, entries = %d", ok, c.Len())
		}
	})
	t.Run("an expired entry makes room first", func(t *testing.T) {
		c, clk := newCache(1)
		c.Store(school("green"), time.Second)
		clk.Advance(time.Minute)
		c.Store(unknown("ghost"), time.Minute)

		if got, ok := c.Lookup("ghost"); !ok || !got.NotFound {
			t.Errorf("lookup = %+v, %v", got, ok)
		}
	})
	t.Run("updating an existing entry evicts nothing", func(t *testing.T) {
		c, _ := newCache(2)
		c.Store(school("green"), time.Hour)
		c.Store(school("oak"), time.Hour)
		c.Store(school("oak"), time.Hour)

		if _, ok := c.Lookup("green"); !ok || c.Len() != 2 {
			t.Errorf("green cached = %v, entries = %d", ok, c.Len())
		}
	})
}

func TestCache_ConcurrentUse(t *testing.T) {
	c, clk := newCache(50)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for j := range 500 {
				name := fmt.Sprintf("s-%d", (i*j)%200)
				c.Store(school(name), time.Second)
				c.Lookup(name)
				if j%100 == 0 {
					clk.Advance(time.Minute)
				}
			}
		})
	}
	wg.Wait()
	if c.Len() > 50 {
		t.Errorf("entries = %d, want at most 50", c.Len())
	}
}

func TestCache_AnEntryNamingAnotherSchoolIsAMiss(t *testing.T) {
	for _, kept := range []tenantresolver.Tenant{school("bravo"), unknown("bravo")} {
		cache, _ := newCache(10)
		cache.StoreUnder("alpha", kept, time.Minute)
		if got, ok := cache.Lookup("alpha"); ok {
			t.Errorf("alpha was answered with %+v", got)
		}
	}
}
