package tenantresolver_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/gateway/tenantresolver"
)

// fakeTenantService stands in for tenant-service's public discovery endpoint (the database).
func fakeTenantService(t *testing.T, hits *atomic.Int32, tenantID *atomic.Value) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/api/v1/tenants/public/greenwood":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":"` + tenantID.Load().(string) + `","name":"Greenwood Academy","subdomain":"greenwood","status":"ACTIVE","branding":{"logo_url":"/l.png","primary_color":"#123456"}}}`))
		case "/api/v1/tenants/public/broken":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestResolver_LoadsFromDatabaseThenServesFromCache(t *testing.T) {
	var hits atomic.Int32
	var id atomic.Value
	id.Store("tenant-1")
	r := tenantresolver.New(fakeTenantService(t, &hits, &id).URL, time.Minute)

	item, fromCache, err := r.Resolve(context.Background(), "greenwood")
	if err != nil || fromCache || item.TenantID != "tenant-1" || item.Name != "Greenwood Academy" || item.PrimaryColor != "#123456" {
		t.Fatalf("first resolve: %+v fromCache=%v err=%v", item, fromCache, err)
	}
	if _, fromCache, err = r.Resolve(context.Background(), "greenwood"); err != nil || !fromCache {
		t.Fatalf("second resolve should hit cache: fromCache=%v err=%v", fromCache, err)
	}
	if hits.Load() != 1 {
		t.Errorf("database hits = %d, want 1", hits.Load())
	}
}

func TestResolver_ReloadsFromDatabaseAfterTTLExpiry(t *testing.T) {
	var hits atomic.Int32
	var id atomic.Value
	id.Store("tenant-1")
	r := tenantresolver.New(fakeTenantService(t, &hits, &id).URL, 50*time.Millisecond)

	if got, _ := r.ResolveTenantID(context.Background(), "greenwood"); got != "tenant-1" {
		t.Fatalf("got %q", got)
	}
	id.Store("tenant-2") // database changed while the entry was cached
	if got, _ := r.ResolveTenantID(context.Background(), "greenwood"); got != "tenant-1" {
		t.Fatalf("within TTL the cached value must be served, got %q", got)
	}
	time.Sleep(80 * time.Millisecond)
	if got, _ := r.ResolveTenantID(context.Background(), "greenwood"); got != "tenant-2" {
		t.Fatalf("after TTL the value must be reloaded from the database, got %q", got)
	}
	if hits.Load() != 2 {
		t.Errorf("database hits = %d, want 2", hits.Load())
	}
}

func TestResolver_NotFoundIsNegativelyCachedButErrorsAreNot(t *testing.T) {
	var hits atomic.Int32
	var id atomic.Value
	id.Store("x")
	r := tenantresolver.New(fakeTenantService(t, &hits, &id).URL, time.Minute)

	for range 3 {
		if _, _, err := r.Resolve(context.Background(), "ghost"); !errors.Is(err, tenantresolver.ErrTenantNotFound) {
			t.Fatalf("expected ErrTenantNotFound, got %v", err)
		}
	}
	if hits.Load() != 1 {
		t.Errorf("unknown subdomain hit the database %d times, want 1", hits.Load())
	}

	hits.Store(0)
	for range 2 {
		if _, ok := r.ResolveTenantID(context.Background(), "broken"); ok {
			t.Fatal("upstream failure must not resolve")
		}
	}
	if hits.Load() != 2 {
		t.Errorf("failed loads must be retried, hits = %d, want 2", hits.Load())
	}
}

func TestResolver_UnreachableTenantService(t *testing.T) {
	r := tenantresolver.New("http://127.0.0.1:1", time.Minute)
	if _, ok := r.ResolveTenantID(context.Background(), "greenwood"); ok {
		t.Fatal("unreachable tenant service must not resolve")
	}
}

// A caller that gives up mid-load gets its own error straight away, while another caller sharing
// that load still gets the tenant: the load must not be tied to whichever caller started it.
func TestResolver_CallerGivingUpDoesNotFailOthersSharingTheLoad(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			close(started)
		}
		<-release
		_, _ = w.Write([]byte(`{"data":{"id":"tenant-1","subdomain":"greenwood","status":"ACTIVE"}}`))
	}))
	defer srv.Close()
	r := tenantresolver.New(srv.URL, time.Minute)

	firstCtx, cancelFirst := context.WithCancel(context.Background())
	defer cancelFirst()
	firstErr := make(chan error, 1)
	go func() {
		_, _, err := r.Resolve(firstCtx, "greenwood")
		firstErr <- err
	}()
	<-started

	secondID := make(chan string, 1)
	go func() {
		id, _ := r.ResolveTenantID(context.Background(), "greenwood")
		secondID <- id
	}()
	time.Sleep(20 * time.Millisecond) // let the second caller join the load

	cancelFirst()
	select {
	case err := <-firstErr:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("first caller: err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first caller must return as soon as its context ends, not wait for the load")
	}

	close(release)
	select {
	case id := <-secondID:
		if id != "tenant-1" {
			t.Errorf("second caller got %q, want tenant-1", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second caller never got a result")
	}
	if hits.Load() != 1 {
		t.Errorf("database hits = %d, want 1", hits.Load())
	}
}

func TestResolver_ConcurrentMissesShareOneLoad(t *testing.T) {
	var hits atomic.Int32
	var id atomic.Value
	id.Store("tenant-1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(50 * time.Millisecond)
		_, _ = w.Write([]byte(`{"data":{"id":"tenant-1","subdomain":"greenwood","status":"ACTIVE"}}`))
	}))
	defer srv.Close()
	r := tenantresolver.New(srv.URL, time.Minute)

	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if got, ok := r.ResolveTenantID(context.Background(), "greenwood"); !ok || got != "tenant-1" {
				t.Errorf("got %q ok=%v", got, ok)
			}
		})
	}
	wg.Wait()
	if hits.Load() != 1 {
		t.Errorf("database hits = %d, want 1 (singleflight)", hits.Load())
	}
}
