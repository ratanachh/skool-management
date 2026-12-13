package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/internal/gateway/tenantresolver"
)

type stubTenantResolver struct {
	bySubdomain map[string]tenantresolver.Tenant
	err         error
	lastSub     string
}

func (s *stubTenantResolver) Resolve(_ context.Context, subdomain string) (tenantresolver.Tenant, bool, error) {
	s.lastSub = subdomain
	if s.err != nil {
		return tenantresolver.Tenant{}, false, s.err
	}
	info, ok := s.bySubdomain[subdomain]
	if !ok {
		return tenantresolver.Tenant{}, false, tenantresolver.ErrTenantNotFound
	}
	return info, true, nil
}

func TestTenantLookupHandler_Lookup(t *testing.T) {
	resolver := &stubTenantResolver{
		bySubdomain: map[string]tenantresolver.Tenant{
			"greenwood": {
				TenantID:     "t-gw",
				Subdomain:    "greenwood",
				Name:         "Greenwood High",
				Status:       "ACTIVE",
				PrimaryColor: "#112233",
			},
		},
	}
	app := fiber.New()
	handler.NewTenantLookupHandler(service.NewTenantLookupService(resolver)).RegisterRoutes(app.Group("/api/v1"))

	tests := []struct {
		name       string
		target     string
		headerSub  string
		wantStatus int
		wantSub    string
		wantText   string
	}{
		{name: "missing subdomain returns 400", target: "/api/v1/tenants/public/lookup", wantStatus: http.StatusBadRequest},
		{name: "query param resolves tenant", target: "/api/v1/tenants/public/lookup?subdomain=greenwood", wantStatus: http.StatusOK, wantSub: "greenwood", wantText: "Greenwood High"},
		{name: "header resolves tenant", target: "/api/v1/tenants/public/lookup", headerSub: "greenwood", wantStatus: http.StatusOK, wantSub: "greenwood", wantText: "t-gw"},
		{name: "query overrides header", target: "/api/v1/tenants/public/lookup?subdomain=greenwood", headerSub: "other", wantStatus: http.StatusOK, wantSub: "greenwood"},
		{name: "unknown subdomain returns 404", target: "/api/v1/tenants/public/lookup?subdomain=ghost", wantStatus: http.StatusNotFound, wantSub: "ghost"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.target, nil)
			if tt.headerSub != "" {
				req.Header.Set("X-Tenant-Subdomain", tt.headerSub)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			raw, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d (%s)", resp.StatusCode, tt.wantStatus, raw)
			}
			if tt.wantSub != "" && resolver.lastSub != tt.wantSub {
				t.Errorf("resolved subdomain = %q, want %q", resolver.lastSub, tt.wantSub)
			}
			if tt.wantText != "" && !strings.Contains(string(raw), tt.wantText) {
				t.Errorf("body = %s, want %q", raw, tt.wantText)
			}
		})
	}

	t.Run("resolver error returns 502 without leaking internal error", func(t *testing.T) {
		errApp := fiber.New()
		errResolver := &stubTenantResolver{err: errors.New("dial tcp 10.0.0.5:5432: secret")}
		handler.NewTenantLookupHandler(service.NewTenantLookupService(errResolver)).RegisterRoutes(errApp.Group("/api/v1"))

		resp, err := errApp.Test(httptest.NewRequest(http.MethodGet, "/api/v1/tenants/public/lookup?subdomain=greenwood", nil))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var body map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&body)
		if resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", resp.StatusCode)
		}
		if errMsg, _ := body["error"].(string); strings.Contains(errMsg, "10.0.0.5") || strings.Contains(errMsg, "secret") {
			t.Errorf("502 error leaked internal detail: %q", errMsg)
		}
	})
}
