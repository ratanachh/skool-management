package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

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
	t.Run("a refusal is an APIError with the API's message", func(t *testing.T) {
		tests := []struct {
			name        string
			status      int
			body        string
			wantMessage string
			wantShown   bool
		}{
			{name: "taken subdomain", status: http.StatusConflict, body: `{"success":false,"error":"subdomain is already registered"}`, wantMessage: "subdomain is already registered", wantShown: true},
			{name: "message field", status: http.StatusBadRequest, body: `{"success":false,"message":"school name is required"}`, wantMessage: "school name is required", wantShown: true},
			{name: "body that isn't the envelope", status: http.StatusBadRequest, body: `<html>proxy</html>`},
			{name: "server error", status: http.StatusInternalServerError, body: `{"success":false,"error":"Something went wrong"}`, wantMessage: "Something went wrong"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(tt.status)
					_, _ = w.Write([]byte(tt.body))
				}))
				defer server.Close()
				gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
				_, err := gc.CreateTenant(context.Background(), "token", domain.CreateTenantRequest{SchoolName: "S", Subdomain: "s", AdminEmail: "a@s.edu"})
				var apiErr *client.APIError
				if !errors.As(err, &apiErr) || apiErr.Status != tt.status || apiErr.Message != tt.wantMessage {
					t.Fatalf("err = %#v, want APIError %d %q", err, tt.status, tt.wantMessage)
				}
				if _, shown := client.ValidationMessage(err); shown != tt.wantShown {
					t.Errorf("ValidationMessage shown = %v, want %v", shown, tt.wantShown)
				}
			})
		}
	})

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
		gc := client.NewGatewayClient(&config.Config{Environment: "test", MockMode: true}, nil)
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

	t.Run("GetClusterHealth with MockMode in production probes the real services", func(t *testing.T) {
		for _, key := range []string{"AUTH_SERVICE_URL", "GATEWAY_URL", "TENANT_SERVICE_URL", "ACADEMIC_SERVICE_URL",
			"MEMBER_SERVICE_URL", "ASSESSMENT_SERVICE_URL", "NOTIFICATION_SERVICE_URL", "FINANCE_SERVICE_URL"} {
			t.Setenv(key, "http://127.0.0.1:59991") // non-listening port -> offline
		}
		gc := client.NewGatewayClient(&config.Config{Environment: "production", MockMode: true}, nil)
		health, err := gc.GetClusterHealth(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		for _, svc := range health {
			if svc.Status == "Healthy" {
				t.Fatalf("service %s is Healthy with nothing listening: production answered from demo data", svc.Name)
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

func TestGatewayClient_ListSuperAdminAuditLogs(t *testing.T) {
	t.Run("Happy path with tenant query and pagination", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/auth/audit-logs" {
				t.Fatalf("expected /api/v1/auth/audit-logs, got %s", r.URL.Path)
			}
			if r.Header.Get("Authorization") != "Bearer test-token" {
				t.Fatalf("expected Bearer token, got %s", r.Header.Get("Authorization"))
			}
			if r.URL.Query().Get("tenant_id") != "greenwood" {
				t.Fatalf("expected tenant_id=greenwood, got %s", r.URL.Query().Get("tenant_id"))
			}
			if r.URL.Query().Get("page") != "1" || r.URL.Query().Get("page_size") != "20" {
				t.Fatalf("unexpected pagination params: %s", r.URL.RawQuery)
			}

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": []domain.AuditLog{
					{
						ID:        "log-1",
						TenantID:  "greenwood",
						Username:  "sarah.teacher",
						Action:    "USER_LOGIN",
						Resource:  "auth/token",
						IPAddress: "192.168.1.10",
					},
					{
						ID:        "log-2",
						TenantID:  "greenwood",
						Username:  "principal",
						Action:    "LOGIN_FAILED",
						Resource:  "auth/login",
						IPAddress: "192.168.1.20",
					},
				},
				"meta": map[string]any{
					"total":       2,
					"page":        1,
					"page_size":   20,
					"total_pages": 1,
				},
			})
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		resp, err := gc.ListSuperAdminAuditLogs(context.Background(), "test-token", domain.SuperAdminLogFilter{
			TenantID: "greenwood",
			Page:     1,
			PageSize: 20,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp == nil || len(resp.Logs) != 2 {
			t.Fatalf("expected 2 logs, got %+v", resp)
		}
		if resp.Total != 2 || resp.Page != 1 {
			t.Errorf("unexpected pagination meta: total=%d, page=%d", resp.Total, resp.Page)
		}
	})

	t.Run("Level filtering isolates warn logs", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": []domain.AuditLog{
					{ID: "log-1", Username: "user1", Action: "USER_LOGIN"},
					{ID: "log-2", Username: "user2", Action: "LOGIN_FAILED"},
				},
				"meta": map[string]any{"total": 2, "page": 1, "page_size": 20, "total_pages": 1},
			})
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		resp, err := gc.ListSuperAdminAuditLogs(context.Background(), "test-token", domain.SuperAdminLogFilter{
			Level: "warn",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(resp.Logs) != 1 || resp.Logs[0].Action != "LOGIN_FAILED" {
			t.Fatalf("expected only LOGIN_FAILED in warn filter, got %+v", resp.Logs)
		}
	})

	t.Run("Search filtering matches keyword", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": []domain.AuditLog{
					{ID: "log-1", Username: "sarah.teacher", Action: "USER_LOGIN"},
					{ID: "log-2", Username: "admin.principal", Action: "SETTINGS_UPDATE"},
				},
				"meta": map[string]any{"total": 2, "page": 1, "page_size": 20, "total_pages": 1},
			})
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		resp, err := gc.ListSuperAdminAuditLogs(context.Background(), "test-token", domain.SuperAdminLogFilter{
			Search: "principal",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(resp.Logs) != 1 || resp.Logs[0].Username != "admin.principal" {
			t.Fatalf("expected only admin.principal matching keyword, got %+v", resp.Logs)
		}
	})

	t.Run("Gateway failure returns error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		_, err := gc.ListSuperAdminAuditLogs(context.Background(), "test-token", domain.SuperAdminLogFilter{})
		if err == nil {
			t.Fatalf("expected error from 500 gateway response, got nil")
		}
	})
}

func TestGatewayClient_Subscriptions(t *testing.T) {
	t.Run("ListSubscriptionPlans success", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/plans" {
				t.Fatalf("expected /api/v1/plans, got %s", r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []domain.SubscriptionPlan{
					{ID: "plan-growth", Name: "Growth Plan", Tier: "GROWTH", FlatPrice: 1199},
				},
			})
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		plans, err := gc.ListSubscriptionPlans(context.Background(), "test-token", false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(plans) != 1 || plans[0].Name != "Growth Plan" {
			t.Fatalf("expected Growth Plan, got %+v", plans)
		}
	})

	t.Run("ListTenantSubscriptions with filtering", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/subscriptions" {
				t.Fatalf("expected /api/v1/subscriptions, got %s", r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []domain.TenantSubscription{
					{ID: "sub-1", TenantID: "greenwood", SchoolName: "Greenwood High", PlanID: "plan-growth", Status: "ACTIVE"},
					{ID: "sub-2", TenantID: "oakridge", SchoolName: "Oakridge Academy", PlanID: "plan-starter", Status: "ACTIVE"},
				},
			})
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		page, err := gc.ListTenantSubscriptions(context.Background(), "test-token", domain.SubscriptionFilter{
			Search: "greenwood",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(page.Subscriptions) != 1 || page.Subscriptions[0].SchoolName != "Greenwood High" {
			t.Fatalf("expected Greenwood High subscription, got %+v", page.Subscriptions)
		}
	})

	t.Run("ChangeTenantSubscriptionPlan success", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/subscriptions/sub-1/change-plan" {
				t.Fatalf("expected path /api/v1/subscriptions/sub-1/change-plan, got %s", r.URL.Path)
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		err := gc.ChangeTenantSubscriptionPlan(context.Background(), "test-token", "sub-1", "plan-enterprise")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("CancelTenantSubscription success", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/subscriptions/sub-1/cancel" {
				t.Fatalf("expected path /api/v1/subscriptions/sub-1/cancel, got %s", r.URL.Path)
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		err := gc.CancelTenantSubscription(context.Background(), "test-token", "sub-1", true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}
