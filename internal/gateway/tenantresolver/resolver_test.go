package tenantresolver_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/tenantresolver"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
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
	r := tenantresolver.New(fakeTenantService(t, &hits, &id).URL, time.Minute)
	var elapsed atomic.Int64 // the clock moves only when the test moves it
	start := time.Now()
	r.SetClock(func() time.Time { return start.Add(time.Duration(elapsed.Load())) })

	if got, _ := r.ResolveTenantID(context.Background(), "greenwood"); got != "tenant-1" {
		t.Fatalf("got %q", got)
	}
	id.Store("tenant-2") // database changed while the entry was cached
	if got, _ := r.ResolveTenantID(context.Background(), "greenwood"); got != "tenant-1" {
		t.Fatalf("within TTL the cached value must be served, got %q", got)
	}
	elapsed.Store(int64(59 * time.Second))
	if got, _ := r.ResolveTenantID(context.Background(), "greenwood"); got != "tenant-1" {
		t.Fatalf("just before the TTL ends the cached value must still be served, got %q", got)
	}
	elapsed.Store(int64(time.Minute + time.Second))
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

// echoTenantService knows every name except those starting with "no-", and counts its requests.
func echoTenantService(t *testing.T, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		name := strings.TrimPrefix(r.URL.Path, "/api/v1/tenants/public/")
		if strings.HasPrefix(name, "no-") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": "id-" + name, "name": name, "subdomain": name}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// serveResolver answers with the id r resolves, on a real listener whose strings are only valid during
// their request. It returns a function asking over one reused connection.
func serveResolver(t *testing.T, r *tenantresolver.Resolver) func(name string) string {
	t.Helper()
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Get("/", func(c *fiber.Ctx) error {
		id, found := r.ResolveTenantID(c.UserContext(), c.Query("name"))
		if !found {
			id = "not found"
		}
		return c.SendString(id)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	cl := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}, Timeout: 10 * time.Second}
	t.Cleanup(func() {
		cl.CloseIdleConnections()
		_ = app.Shutdown()
	})
	return func(name string) string {
		resp, err := cl.Get("http://" + ln.Addr().String() + "/?name=" + url.QueryEscape(name))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return string(raw)
	}
}

func TestResolver_KeepsItsOwnCopyOfTheName(t *testing.T) {
	var hits atomic.Int32
	ask := serveResolver(t, tenantresolver.New(echoTenantService(t, &hits).URL, time.Minute))
	var names []string // enough for the cache to rearrange what it keeps
	for i := range 60 {
		names = append(names, fmt.Sprintf([]string{"s-%03d", "no-%02d"}[i%2], i))
	}
	for i := range 4 * len(names) {
		name := names[i%len(names)]
		want := "id-" + name
		if strings.HasPrefix(name, "no-") {
			want = "not found"
		}
		if got := ask(name); got != want {
			t.Fatalf("request %d for %s was answered %q", i, name, got)
		}
	}
	// Each name is found where it was kept, so nothing is loaded twice.
	if hits.Load() != int32(len(names)) {
		t.Errorf("database hits = %d, want %d", hits.Load(), len(names))
	}
}

func TestResolver_TrafficNeverGrowsTheCachePastItsLimit(t *testing.T) {
	var hits atomic.Int32
	r := tenantresolver.New(echoTenantService(t, &hits).URL, 5*time.Millisecond)
	r.SetMaxEntries(20)
	ask := serveResolver(t, r)
	for i := range 300 {
		ask(fmt.Sprintf("s%05d", i))
		if n := r.Entries(); n > 20 {
			t.Fatalf("%d entries kept after %d names, limit 20", n, i+1)
		}
	}
	time.Sleep(20 * time.Millisecond)
	r.SetMaxEntries(r.Entries()) // full, so the next store sweeps what has expired
	ask("last00")
	if n := r.Entries(); n != 1 {
		t.Errorf("%d entries kept, want only the one that has not expired", n)
	}
}

// A load keeps running after its caller has gone, and must still be about the name that was asked.
func TestResolver_LoadUsesItsOwnCopyAfterTheCallerLeft(t *testing.T) {
	entered, release, asked := make(chan struct{}), make(chan struct{}), make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		asked <- r.URL.Path
		_, _ = w.Write([]byte(`{"data":{"id":"id-alpha"}}`))
	}))
	defer srv.Close()
	r := tenantresolver.New(srv.URL, time.Minute)
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Get("/", func(c *fiber.Ctx) error {
		ctx, cancel := context.WithCancel(context.Background())
		if name := c.Query("name"); name == "alpha" {
			go func() { <-entered; cancel() }()
			_, _, err := r.Resolve(ctx, name)
			if !errors.Is(err, context.Canceled) {
				t.Errorf("err = %v", err)
			}
		}
		cancel()
		return nil
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	defer func() { _ = app.Shutdown() }()
	cl := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}}
	for _, name := range []string{"alpha", "bravo"} {
		resp, err := cl.Get("http://" + ln.Addr().String() + "/?name=" + name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	cl.CloseIdleConnections()
	close(release)
	if path := <-asked; path != "/api/v1/tenants/public/alpha" {
		t.Errorf("loaded %s", path)
	}
	deadline := time.Now().Add(5 * time.Second)
	for r.Entries() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if item, fromCache, err := r.Resolve(ctx, "alpha"); err != nil || !fromCache || item.TenantID != "id-alpha" || item.Subdomain != "alpha" {
		t.Errorf("alpha: %+v fromCache=%v err=%v", item, fromCache, err)
	}
}

func TestResolver_ASharedAnswerAboutAnotherNameIsLoadedAgainOnce(t *testing.T) {
	tests := []struct {
		name   string
		answer tenantresolver.Tenant
		err    error
		asked  string
		wantID string
	}{
		{"another school", tenantresolver.Tenant{TenantID: "id-bravo", Subdomain: "bravo"}, nil, "alpha", "id-alpha"},
		{"another name not found", tenantresolver.Tenant{Subdomain: "bravo", NotFound: true}, tenantresolver.ErrTenantNotFound, "alpha", "id-alpha"},
		{"another school for a name that does not exist", tenantresolver.Tenant{TenantID: "id-bravo", Subdomain: "bravo"}, nil, "no-alpha", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var hits atomic.Int32
			r := tenantresolver.New(echoTenantService(t, &hits).URL, time.Minute)
			release := make(chan struct{})
			r.ShareLoad(tt.asked, tt.answer, tt.err, release)
			time.AfterFunc(50*time.Millisecond, func() { close(release) })
			item, _, err := r.Resolve(context.Background(), tt.asked)
			if item.TenantID != tt.wantID || (tt.wantID == "") != errors.Is(err, tenantresolver.ErrTenantNotFound) {
				t.Errorf("%s: %+v, %v", tt.asked, item, err)
			}
			if hits.Load() != 1 {
				t.Errorf("database hits = %d, want 1", hits.Load())
			}
		})
	}
}

func TestResolver_RefusesNamesNoHostCanHaveBeforeLoadingThem(t *testing.T) {
	var hits atomic.Int32
	r := tenantresolver.New(echoTenantService(t, &hits).URL, time.Minute)
	refused := []string{"", strings.Repeat("a", 254), "a\xffb", "a\x00b", "a\x7fb", "a\u0085b", "a b", "a\tb", "a\u00a0b"}
	for _, char := range "/\\?#@%\"<>{}|^`," {
		refused = append(refused, "a"+string(char)+"b")
	}
	for _, name := range refused {
		if item, _, err := r.Resolve(context.Background(), name); !errors.Is(err, tenantresolver.ErrTenantNotFound) {
			t.Errorf("%q: %+v, %v", name, item, err)
		}
	}
	if hits.Load() != 0 || r.Entries() != 0 {
		t.Errorf("refused names: %d loaded, %d kept", hits.Load(), r.Entries())
	}

	for _, name := range []string{"greenwood", "school.example.edu", "my_school.example.edu", "សាលា.example.edu", "school.example.edu:8443",
		"UPPER.Example", strings.Repeat("a", 253)} {
		if id, found := r.ResolveTenantID(context.Background(), name); !found || id != "id-"+name {
			t.Errorf("%q resolved to %q, %v", name, id, found)
		}
	}
}

// An answer without an id is an answer about the name asked, so it isn't loaded a second time.
func TestResolver_AnAnswerWithoutAnIDIsNotFoundAfterOneLoad(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, `{"data":{}}`)
	}))
	defer srv.Close()
	r := tenantresolver.New(srv.URL, time.Minute)
	if item, _, err := r.Resolve(context.Background(), "alpha"); !errors.Is(err, tenantresolver.ErrTenantNotFound) || item.TenantID != "" {
		t.Errorf("%+v, %v", item, err)
	}
	if hits.Load() != 1 || r.Entries() != 0 {
		t.Errorf("%d loads, %d entries kept, want 1 and 0", hits.Load(), r.Entries())
	}
}

// statusTenantService answers greenwood with the status held in status, or 404 while it is "".
func statusTenantService(t *testing.T, hits *atomic.Int32, status *atomic.Value) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		current, _ := status.Load().(string)
		if r.URL.Path != "/api/v1/tenants/public/greenwood" || current == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"data":{"id":"tenant-1","name":"Greenwood","subdomain":"greenwood","status":"` + current + `"}}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestResolver_ASchoolOutOfServiceNeverResolves(t *testing.T) {
	for _, status := range []string{"SUSPENDED", "DEACTIVATED"} {
		t.Run(status, func(t *testing.T) {
			var hits atomic.Int32
			var current atomic.Value
			current.Store(status)
			r := tenantresolver.New(statusTenantService(t, &hits, &current).URL, time.Minute)
			for i := range 2 {
				if item, _, err := r.Resolve(context.Background(), "greenwood"); !errors.Is(err, tenantresolver.ErrTenantNotFound) {
					t.Fatalf("resolve %d = %+v, %v, want ErrTenantNotFound", i+1, item, err)
				}
			}
			if hits.Load() != 1 {
				t.Errorf("loads = %d, want 1: the second answer comes from the cached entry's status", hits.Load())
			}
			if _, ok := r.ResolveTenantID(context.Background(), "greenwood"); ok {
				t.Error("ResolveTenantID found a school out of service")
			}
		})
	}
}

func TestResolver_ForgetAppliesAStatusChangeAtOnce(t *testing.T) {
	var hits atomic.Int32
	var current atomic.Value
	current.Store("ACTIVE")
	r := tenantresolver.New(statusTenantService(t, &hits, &current).URL, time.Hour)
	ctx := context.Background()
	if _, _, err := r.Resolve(ctx, "greenwood"); err != nil {
		t.Fatalf("resolve: %v", err)
	}

	// Suspended: tenant-service stops answering for it, and the cached entry has to go.
	current.Store("")
	r.Forget("tenant-1", "greenwood")
	if _, _, err := r.Resolve(ctx, "greenwood"); !errors.Is(err, tenantresolver.ErrTenantNotFound) {
		t.Fatalf("after suspension: %v, want ErrTenantNotFound", err)
	}

	// Reactivated: the negative entry has to go too.
	current.Store("ACTIVE")
	r.Forget("tenant-1", "greenwood")
	if item, _, err := r.Resolve(ctx, "greenwood"); err != nil || item.TenantID != "tenant-1" {
		t.Fatalf("after reactivation: %+v, %v", item, err)
	}

	current.Store("")
	r.ForgetAll()
	if _, _, err := r.Resolve(ctx, "greenwood"); !errors.Is(err, tenantresolver.ErrTenantNotFound) {
		t.Fatalf("after ForgetAll: %v, want a fresh load", err)
	}
}

// fakeStatuses answers TenantInService's lookups by tenant ID.
type fakeStatuses struct {
	mu     sync.Mutex
	calls  int
	status map[string]string
	err    error
}

func (f *fakeStatuses) GetStatus(_ context.Context, tenantID string) (*tenantclient.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	status, ok := f.status[tenantID]
	if !ok {
		return nil, fmt.Errorf("%w: %s", tenantclient.ErrTenantNotFound, tenantID)
	}
	return &tenantclient.Status{ID: tenantID, Status: status, InService: status != "SUSPENDED" && status != "DEACTIVATED"}, nil
}

func (f *fakeStatuses) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeStatuses) remove(tenantID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.status, tenantID)
}

func (f *fakeStatuses) set(tenantID string, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status[tenantID] = status
}

func (f *fakeStatuses) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func TestResolver_TenantInService(t *testing.T) {
	ctx := context.Background()
	newResolver := func(statuses *fakeStatuses) *tenantresolver.Resolver {
		r := tenantresolver.New("http://127.0.0.1:1", time.Minute)
		r.UseStatusSource(statuses)
		return r
	}

	t.Run("answers by status, cached", func(t *testing.T) {
		statuses := &fakeStatuses{status: map[string]string{"active": "ACTIVE", "trial": "TRIAL", "suspended": "SUSPENDED", "deactivated": "DEACTIVATED"}}
		r := newResolver(statuses)
		for id, want := range map[string]bool{"active": true, "trial": true, "suspended": false, "deactivated": false} {
			for range 2 {
				if got, err := r.TenantInService(ctx, id); err != nil || got != want {
					t.Errorf("TenantInService(%s) = %v, %v, want %v", id, got, err, want)
				}
			}
		}
		if statuses.count() != 4 {
			t.Errorf("status reads = %d, want 4: one per school", statuses.count())
		}
	})
	t.Run("a status change applies once the school is forgotten", func(t *testing.T) {
		statuses := &fakeStatuses{status: map[string]string{"school": "ACTIVE"}}
		r := newResolver(statuses)
		if got, _ := r.TenantInService(ctx, "school"); !got {
			t.Fatal("an active school is out of service")
		}
		statuses.set("school", "SUSPENDED")
		r.Forget("school", "")
		if got, err := r.TenantInService(ctx, "school"); err != nil || got {
			t.Errorf("after suspension = %v, %v, want false", got, err)
		}
		statuses.set("school", "ACTIVE")
		r.Forget("school", "")
		if got, err := r.TenantInService(ctx, "school"); err != nil || !got {
			t.Errorf("after reactivation = %v, %v, want true", got, err)
		}
	})
	t.Run("an unreadable status is an error and is not kept", func(t *testing.T) {
		statuses := &fakeStatuses{status: map[string]string{}, err: errors.New("tenant-service down")}
		r := newResolver(statuses)
		for range 2 {
			if got, err := r.TenantInService(ctx, "school"); err == nil || got {
				t.Errorf("TenantInService = %v, %v, want an error", got, err)
			}
		}
		if statuses.count() != 2 {
			t.Errorf("status reads = %d, want 2: errors are not cached", statuses.count())
		}
	})
	t.Run("an unknown school is an error", func(t *testing.T) {
		if got, err := newResolver(&fakeStatuses{status: map[string]string{}}).TenantInService(ctx, "nowhere"); err == nil || got {
			t.Errorf("TenantInService = %v, %v, want an error", got, err)
		}
	})
	t.Run("no status source is an error", func(t *testing.T) {
		if got, err := tenantresolver.New("http://127.0.0.1:1", time.Minute).TenantInService(ctx, "school"); err == nil || got {
			t.Errorf("TenantInService = %v, %v, want an error", got, err)
		}
	})
}

func TestResolver_TenantInServiceWhileTenantServiceIsUnreachable(t *testing.T) {
	ctx := context.Background()
	down := errors.New("dial tcp 127.0.0.1:8082: connect: connection refused")
	type step struct {
		after   time.Duration // since the first read
		do      func(statuses *fakeStatuses, r *tenantresolver.Resolver)
		want    bool
		wantErr bool
	}
	unreachable := func(statuses *fakeStatuses, _ *tenantresolver.Resolver) { statuses.fail(down) }
	tests := []struct {
		name      string
		status    string
		steps     []step
		wantReads int
	}{
		{
			name: "an active school stays usable for the stale window, then fails closed", status: "ACTIVE",
			steps: []step{
				{after: 0, want: true},
				{after: time.Second, do: unreachable, want: true}, // still cached
				{after: 31 * time.Second, want: true},             // cache expired: last known status
				{after: 50 * time.Second, want: true},             // kept, without another read
				{after: 4*time.Minute + 59*time.Second, want: true},
				{after: 5*time.Minute + time.Second, wantErr: true},
			},
			wantReads: 1 + 1 + 1 + 1, // first read, the miss at 31 s, the one at 4:59, the one past the window
		},
		{
			name: "a known suspended school stays refused", status: "SUSPENDED",
			steps: []step{
				{after: 0, want: false},
				{after: 31 * time.Second, do: unreachable, want: false},
			},
			wantReads: 2,
		},
		{
			name: "a status change heard over NATS drops the last known status", status: "ACTIVE",
			steps: []step{
				{after: 0, want: true},
				{after: time.Second, do: func(statuses *fakeStatuses, r *tenantresolver.Resolver) {
					statuses.fail(down)
					r.Forget("school", "greenwood")
				}, wantErr: true},
			},
			wantReads: 2,
		},
		{
			name: "a school tenant-service no longer has is not answered from memory", status: "ACTIVE",
			steps: []step{
				{after: 0, want: true},
				{after: 31 * time.Second, do: func(statuses *fakeStatuses, _ *tenantresolver.Resolver) { statuses.remove("school") }, wantErr: true},
				{after: 32 * time.Second, do: unreachable, wantErr: true},
			},
			wantReads: 3,
		},
		{
			name: "tenant-service back before the window ends is read again", status: "ACTIVE",
			steps: []step{
				{after: 0, want: true},
				{after: 31 * time.Second, do: unreachable, want: true},
				{after: 62 * time.Second, do: func(statuses *fakeStatuses, _ *tenantresolver.Resolver) {
					statuses.fail(nil)
					statuses.set("school", "SUSPENDED")
				}, want: false},
			},
			wantReads: 3,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
			var elapsed atomic.Int64
			statuses := &fakeStatuses{status: map[string]string{"school": tt.status}}
			r := tenantresolver.New("http://127.0.0.1:1", time.Minute)
			r.SetClock(func() time.Time { return start.Add(time.Duration(elapsed.Load())) })
			r.UseStatusSource(statuses)
			for i, st := range tt.steps {
				elapsed.Store(int64(st.after))
				if st.do != nil {
					st.do(statuses, r)
				}
				got, err := r.TenantInService(ctx, "school")
				if (err != nil) != st.wantErr || (err == nil && got != st.want) {
					t.Fatalf("step %d at %s: TenantInService = %v, %v; want %v, error %v", i, st.after, got, err, st.want, st.wantErr)
				}
			}
			if statuses.count() != tt.wantReads {
				t.Errorf("status reads = %d, want %d", statuses.count(), tt.wantReads)
			}
		})
	}
}
