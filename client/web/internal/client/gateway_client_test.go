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

func TestGatewayClient_RefreshToken(t *testing.T) {
	t.Run("Successful Refresh", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/auth/refresh" {
				t.Errorf("expected path /api/v1/auth/refresh, got %s", r.URL.Path)
			}
			if r.Method != http.MethodPost {
				t.Errorf("expected POST method, got %s", r.Method)
			}

			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("failed to decode request body: %v", err)
			}
			if body["refresh_token"] != "valid-refresh-token" {
				t.Errorf("expected refresh_token 'valid-refresh-token', got %q", body["refresh_token"])
			}

			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(domain.AuthResponse{
				Success: true,
				Data: &domain.AuthData{
					AccessToken:  "new-access-token",
					RefreshToken: "new-refresh-token",
					ExpiresIn:    900,
				},
			})
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		resp, err := gc.RefreshToken(context.Background(), "valid-refresh-token")
		if err != nil {
			t.Fatalf("unexpected error refreshing token: %v", err)
		}
		if resp == nil || resp.Data == nil || resp.Data.AccessToken != "new-access-token" {
			t.Fatalf("expected new access token, got %+v", resp)
		}
		if resp.Data.RefreshToken != "new-refresh-token" {
			t.Fatalf("expected new refresh token, got %q", resp.Data.RefreshToken)
		}
	})

	t.Run("Empty Refresh Token Error", func(t *testing.T) {
		gc := client.NewGatewayClientWithHTTP(&config.Config{}, http.DefaultClient)
		_, err := gc.RefreshToken(context.Background(), "   ")
		if err == nil {
			t.Fatal("expected error for empty refresh token, got nil")
		}
	})

	t.Run("Server Error Response", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		_, err := gc.RefreshToken(context.Background(), "some-token")
		if err == nil {
			t.Fatal("expected error on 401 response, got nil")
		}
	})
}

func TestGatewayClient_ListTenants(t *testing.T) {
	t.Run("Happy path with pagination and status filter", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/tenants" {
				t.Fatalf("expected /api/v1/tenants, got %s", r.URL.Path)
			}
			if r.Header.Get("Authorization") != "Bearer test-jwt-token" {
				t.Fatalf("expected Bearer token, got %s", r.Header.Get("Authorization"))
			}
			if r.URL.Query().Get("status") != "ACTIVE" {
				t.Fatalf("expected status=ACTIVE, got %s", r.URL.Query().Get("status"))
			}

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(domain.TenantListResponse{
				Success: true,
				Data: []domain.SchoolTenant{
					{
						ID:        "tenant-1",
						Name:      "Alpha High",
						Subdomain: "alpha",
						Status:    "ACTIVE",
					},
				},
				Meta: domain.TenantListMeta{Total: 1, Page: 1, PageSize: 20},
			})
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		resp, err := gc.ListTenants(context.Background(), "test-jwt-token", "ACTIVE", 1, 20)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(resp.Data) != 1 || resp.Data[0].Name != "Alpha High" {
			t.Fatalf("unexpected response data: %+v", resp)
		}
	})

	t.Run("Server error returns error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		_, err := gc.ListTenants(context.Background(), "token", "all", 1, 10)
		if err == nil {
			t.Fatal("expected error on 500 status, got nil")
		}
	})
}

func TestGatewayClient_CreateTenant(t *testing.T) {
	t.Run("Happy path creates tenant", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				t.Fatalf("expected POST, got %s", r.Method)
			}
			var req domain.CreateTenantRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("failed decoding: %v", err)
			}
			if req.SchoolName != "New Academy" {
				t.Fatalf("unexpected school name: %s", req.SchoolName)
			}

			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(domain.SingleTenantResponse{
				Success: true,
				Data: &domain.SchoolTenant{
					ID:        "tenant-new-123",
					Name:      req.SchoolName,
					Subdomain: req.Subdomain,
					Status:    "ACTIVE",
				},
			})
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		created, err := gc.CreateTenant(context.Background(), "token", domain.CreateTenantRequest{
			SchoolName: "New Academy",
			Subdomain:  "newacademy",
			AdminEmail: "admin@newacademy.edu",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if created.ID != "tenant-new-123" {
			t.Fatalf("unexpected created ID: %s", created.ID)
		}
	})
}

func TestGatewayClient_UpdateTenantStatus(t *testing.T) {
	t.Run("Happy path updates status", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPatch {
				t.Fatalf("expected PATCH, got %s", r.Method)
			}
			if r.URL.Path != "/api/v1/tenants/t-99/status" {
				t.Fatalf("expected path /api/v1/tenants/t-99/status, got %s", r.URL.Path)
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		err := gc.UpdateTenantStatus(context.Background(), "token", "t-99", "SUSPENDED")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestGatewayClient_PlatformSettings(t *testing.T) {
	t.Run("GetPlatformSettings happy path", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Fatalf("expected GET, got %s", r.Method)
			}
			if r.URL.Path != "/api/v1/platform/settings" {
				t.Fatalf("expected path /api/v1/platform/settings, got %s", r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(domain.PlatformSettingsAPIResponse{
				Success: true,
				Data: &domain.PlatformSettings{
					ID: "ps-test-1",
					General: domain.GeneralConfig{
						PlatformName: "Test Cloud",
					},
					Security: domain.SecurityPolicyConfig{
						MinPasswordLength: 10,
					},
				},
			})
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		settings, err := gc.GetPlatformSettings(context.Background(), "test-token")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if settings.ID != "ps-test-1" || settings.General.PlatformName != "Test Cloud" {
			t.Fatalf("unexpected settings payload: %+v", settings)
		}
	})

	t.Run("UpdatePlatformSettings happy path", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPut {
				t.Fatalf("expected PUT, got %s", r.Method)
			}
			var dto domain.UpdatePlatformSettingsDTO
			if err := json.NewDecoder(r.Body).Decode(&dto); err != nil {
				t.Fatalf("invalid payload: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(domain.PlatformSettingsAPIResponse{
				Success: true,
				Data: &domain.PlatformSettings{
					ID: "ps-updated-1",
					General: domain.GeneralConfig{
						PlatformName: dto.General.PlatformName,
					},
				},
			})
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		res, err := gc.UpdatePlatformSettings(context.Background(), "test-token", domain.UpdatePlatformSettingsDTO{
			General: &domain.GeneralConfig{
				PlatformName: "Updated Platform",
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.General.PlatformName != "Updated Platform" {
			t.Fatalf("unexpected platform name: %s", res.General.PlatformName)
		}
	})
}

func TestGatewayClient_ToggleMaintenance(t *testing.T) {
	t.Run("ToggleMaintenance happy path", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPatch {
				t.Fatalf("expected PATCH, got %s", r.Method)
			}
			if r.URL.Path != "/api/v1/platform/maintenance" {
				t.Fatalf("expected path /api/v1/platform/maintenance, got %s", r.URL.Path)
			}
			var dto domain.ToggleMaintenanceDTO
			if err := json.NewDecoder(r.Body).Decode(&dto); err != nil {
				t.Fatalf("failed to decode dto: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(domain.MaintenanceAPIResponse{
				Success: true,
				Data: &domain.MaintenanceConfig{
					IsActive:      dto.IsActive,
					NoticeMessage: dto.NoticeMessage,
					AllowedIPs:    dto.AllowedIPs,
				},
			})
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		res, err := gc.ToggleMaintenance(context.Background(), "token", domain.ToggleMaintenanceDTO{
			IsActive:      true,
			NoticeMessage: "Emergency upgrade in progress",
			AllowedIPs:    []string{"10.0.0.1"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.IsActive || res.NoticeMessage != "Emergency upgrade in progress" {
			t.Fatalf("unexpected maintenance config: %+v", res)
		}
	})

	t.Run("GetClusterHealth with MockMode returns all healthy services", func(t *testing.T) {
		gc := client.NewGatewayClient(&config.Config{MockMode: true}, nil)
		health, err := gc.GetClusterHealth(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(health) != 10 {
			t.Fatalf("expected 10 cluster services, got %d", len(health))
		}
		for _, svc := range health {
			if svc.Status != "Healthy" {
				t.Errorf("expected service %s to be Healthy in mock mode, got %s", svc.Name, svc.Status)
			}
		}
	})

	t.Run("GetClusterHealth live probing marks unreachable services as Offline", func(t *testing.T) {
		// Start a fake server acting as auth-service only
		authServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":  "ready",
				"service": "auth-service",
				"checks": map[string]any{
					"postgres": map[string]any{"status": "up", "latency_ms": 1},
					"nats":     map[string]any{"status": "up", "latency_ms": 2},
				},
			})
		}))
		defer authServer.Close()

		t.Setenv("AUTH_SERVICE_URL", authServer.URL)
		t.Setenv("GATEWAY_URL", "http://127.0.0.1:59998") // non-listening port -> offline
		t.Setenv("TENANT_SERVICE_URL", "http://127.0.0.1:59997")
		t.Setenv("ACADEMIC_SERVICE_URL", "http://127.0.0.1:59996")
		t.Setenv("MEMBER_SERVICE_URL", "http://127.0.0.1:59995")
		t.Setenv("ASSESSMENT_SERVICE_URL", "http://127.0.0.1:59994")
		t.Setenv("NOTIFICATION_SERVICE_URL", "http://127.0.0.1:59993")
		t.Setenv("FINANCE_SERVICE_URL", "http://127.0.0.1:59992")

		gc := client.NewGatewayClient(&config.Config{MockMode: false}, nil)
		health, err := gc.GetClusterHealth(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		var authStatus, gatewayStatus, postgresStatus string
		for _, svc := range health {
			if svc.Name == "Authentication & Identity Service" {
				authStatus = svc.Status
			}
			if svc.Name == "API Gateway & Auth Proxy" {
				gatewayStatus = svc.Status
			}
			if svc.Name == "PostgreSQL Multi-Tenant Shards" {
				postgresStatus = svc.Status
			}
		}

		if authStatus != "Healthy" {
			t.Errorf("expected Auth Service to be Healthy, got %s", authStatus)
		}
		if gatewayStatus != "Offline" {
			t.Errorf("expected unreachable Gateway to be Offline, got %s", gatewayStatus)
		}
		if postgresStatus != "Healthy" {
			t.Errorf("expected Postgres to be Healthy from auth report, got %s", postgresStatus)
		}
	})
}


