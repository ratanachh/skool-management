package client_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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

