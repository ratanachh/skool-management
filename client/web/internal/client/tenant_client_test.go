package client_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

func TestGatewayClient_LookupTenantAndFetchSchoolName(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		subdomain := r.URL.Query().Get("subdomain")
		if subdomain == "starlight" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(domain.TenantLookupResponse{
				Data: &domain.TenantData{
					TenantID:     "tenant-starlight-1",
					Subdomain:    "starlight",
					SchoolName:   "Starlight Academy of Sciences",
					PrimaryColor: "#6366f1",
				},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	cfg := &config.Config{GatewayURL: server.URL}
	gc := client.NewGatewayClientWithHTTP(cfg, server.Client())

	ctx := context.Background()

	// 1. First fetch - hits API
	tenant, err := gc.LookupTenant(ctx, "starlight")
	if err != nil {
		t.Fatalf("unexpected error looking up tenant: %v", err)
	}
	if tenant.SchoolName != "Starlight Academy of Sciences" {
		t.Fatalf("expected 'Starlight Academy of Sciences', got %q", tenant.SchoolName)
	}
	if callCount != 1 {
		t.Fatalf("expected 1 API call, got %d", callCount)
	}

	// 2. FetchSchoolName on same subdomain hits in-memory cache
	schoolName := gc.FetchSchoolName(ctx, "starlight")
	if schoolName != "Starlight Academy of Sciences" {
		t.Fatalf("expected cached school name 'Starlight Academy of Sciences', got %q", schoolName)
	}
	if callCount != 1 {
		t.Fatalf("expected callCount to stay 1 due to cache, got %d", callCount)
	}
}

func TestGatewayClient_FetchSchoolName_SystemAndAdmin(t *testing.T) {
	gc := client.NewGatewayClientWithHTTP(&config.Config{}, http.DefaultClient)
	ctx := context.Background()

	tests := []string{"", "admin", "global", "system", "  SYSTEM  "}
	for _, sub := range tests {
		name := gc.FetchSchoolName(ctx, sub)
		if name != "Skool Cloud" {
			t.Errorf("for subdomain %q expected 'Skool Cloud', got %q", sub, name)
		}
	}
}

func TestGatewayClient_FetchSchoolName_FallbackOnError(t *testing.T) {
	cfg := &config.Config{GatewayURL: "http://127.0.0.1:59998"}
	gc := client.NewGatewayClientWithHTTP(cfg, &http.Client{Timeout: 50 * time.Millisecond})

	ctx := context.Background()
	name := gc.FetchSchoolName(ctx, "crestview-high")
	if name != "Crestview High" {
		t.Fatalf("expected fallback 'Crestview High', got %q", name)
	}
}

// newLookupClient answers every lookup with answer(subdomain asked) and records the raw queries.
func newLookupClient(t *testing.T, answer func(asked string) string) (*client.GatewayClient, *[]string) {
	t.Helper()
	queries := &[]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*queries = append(*queries, r.URL.RawQuery)
		sub := answer(r.URL.Query().Get("subdomain"))
		_ = json.NewEncoder(w).Encode(domain.TenantLookupResponse{Data: &domain.TenantData{
			TenantID: "id-" + sub, Subdomain: sub, SchoolName: "School " + sub,
		}})
	}))
	t.Cleanup(server.Close)
	return client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client()), queries
}

func sameSubdomain(asked string) string { return asked }

func TestLookupTenant_KeepsItsOwnCopyOfTheSubdomain(t *testing.T) {
	gc, queries := newLookupClient(t, sameSubdomain)
	ctx := context.Background()

	// A caller's string over memory that is reused afterwards, as a web request's strings are.
	buf := []byte("alpha")
	if _, err := gc.LookupTenant(ctx, unsafe.String(&buf[0], len(buf))); err != nil {
		t.Fatal(err)
	}
	copy(buf, "bravo")

	// The kept entry is still found under the name it was stored for.
	got, err := gc.LookupTenant(ctx, "alpha")
	if err != nil || got.TenantID != "id-alpha" {
		t.Fatalf("alpha: got %+v, %v", got, err)
	}
	if len(*queries) != 1 {
		t.Errorf("alpha was asked %d times, want 1: its entry changed name with the caller's memory", len(*queries))
	}
	got, err = gc.LookupTenant(ctx, "bravo")
	if err != nil || got.TenantID != "id-bravo" {
		t.Errorf("bravo: got %+v, %v", got, err)
	}
}

func TestLookupTenant_KeptEntryOfAnotherSubdomainIsNotUsed(t *testing.T) {
	gc, queries := newLookupClient(t, sameSubdomain)
	ctx := context.Background()
	kept, err := gc.LookupTenant(ctx, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	// The entry under "alpha" now describes another school.
	kept.TenantID, kept.Subdomain = "id-bravo", "bravo"

	got, err := gc.LookupTenant(ctx, "alpha")
	if err != nil || got.TenantID != "id-alpha" {
		t.Errorf("alpha: got %+v, %v", got, err)
	}
	if len(*queries) != 2 {
		t.Errorf("%d lookups reached the gateway, want 2", len(*queries))
	}
}

func TestLookupTenant_AnswerForAnotherSubdomainIsNeitherUsedNorKept(t *testing.T) {
	for _, answered := range []string{"bravo", "alpha2", ""} {
		gc, queries := newLookupClient(t, func(string) string { return answered })
		for range 2 {
			if got, err := gc.LookupTenant(context.Background(), "alpha"); err == nil {
				t.Errorf("an answer for %q was used: %+v", answered, got)
			}
		}
		if len(*queries) != 2 {
			t.Errorf("answer for %q: %d lookups reached the gateway, want 2", answered, len(*queries))
		}
		if name := gc.FetchSchoolName(context.Background(), "alpha"); name != "Alpha" {
			t.Errorf("answer for %q: school name %q, want the fallback", answered, name)
		}
	}
}

func TestLookupTenant_LetterCaseAndSpacesNameTheSameSchool(t *testing.T) {
	gc, queries := newLookupClient(t, func(string) string { return " Alpha " })
	for _, asked := range []string{"alpha", " ALPHA "} {
		if got, err := gc.LookupTenant(context.Background(), asked); err != nil || got.TenantID != "id- Alpha " {
			t.Errorf("%q: got %+v, %v", asked, got, err)
		}
	}
	if len(*queries) != 1 {
		t.Errorf("%d lookups reached the gateway, want 1", len(*queries))
	}
}

func TestLookupTenant_SubdomainIsOneEncodedQueryValue(t *testing.T) {
	for _, asked := range []string{"alpha&subdomain=bravo", "alpha#bravo", "alpha+bravo", "alpha%62", "a b", "alpha;x=1"} {
		gc, queries := newLookupClient(t, sameSubdomain)
		_, _ = gc.LookupTenant(context.Background(), asked)
		if len(*queries) != 1 {
			t.Errorf("%q: %d lookups, want 1", asked, len(*queries))
			continue
		}
		raw := (*queries)[0]
		values, err := http.NewRequest(http.MethodGet, "/?"+raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		if q := values.URL.Query(); len(q) != 1 || len(q["subdomain"]) != 1 || q.Get("subdomain") != asked || strings.Contains(raw, "#") {
			t.Errorf("%q arrived as %q", asked, raw)
		}
	}
}

func TestLookupTenant_ASchoolOutOfServiceIsNeitherUsedNorKept(t *testing.T) {
	for _, status := range []string{"SUSPENDED", "DEACTIVATED"} {
		t.Run(status, func(t *testing.T) {
			queries := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				queries++
				_ = json.NewEncoder(w).Encode(domain.TenantLookupResponse{Data: &domain.TenantData{
					TenantID: "id-alpha", Subdomain: "alpha", SchoolName: "School alpha", Status: status,
				}})
			}))
			t.Cleanup(server.Close)
			gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
			for range 2 {
				if got, err := gc.LookupTenant(context.Background(), "alpha"); err == nil {
					t.Errorf("a %s school was used: %+v", status, got)
				}
			}
			if queries != 2 {
				t.Errorf("%d lookups reached the gateway, want 2: the answer must not be kept", queries)
			}
		})
	}
}
