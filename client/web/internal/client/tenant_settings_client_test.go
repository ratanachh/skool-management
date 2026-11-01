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

func TestGatewayClient_TenantSettings(t *testing.T) {
	var method, path, auth string
	var received domain.TenantSettingsOverrides
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path, auth = r.Method, r.URL.EscapedPath(), r.Header.Get("Authorization")
		received = domain.TenantSettingsOverrides{}
		if r.Method == http.MethodPut {
			_ = json.NewDecoder(r.Body).Decode(&received)
		}
		_ = json.NewEncoder(w).Encode(domain.TenantSettingsAPIResponse{Success: true, Data: &domain.TenantSettingsView{}})
	}))
	defer server.Close()
	c := client.NewGatewayClient(&config.Config{GatewayURL: server.URL}, nil)
	ctx := context.Background()

	if _, err := c.GetTenantSettings(ctx, "tok", "a/b"); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodGet || path != "/api/v1/platform/tenants/a%2Fb/settings" || auth != "Bearer tok" {
		t.Errorf("get: %s %s auth=%q: a school ID must not change the path", method, path, auth)
	}

	update := domain.TenantSettingsOverrides{FeatureFlags: map[string]bool{"x": false}}
	if _, err := c.UpdateTenantSettings(ctx, "tok", "t1", update); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPut || path != "/api/v1/platform/tenants/t1/settings" {
		t.Errorf("put: %s %s", method, path)
	}
	if enabled, sent := received.FeatureFlags["x"]; !sent || enabled || received.SMTP != nil {
		t.Errorf("body = %+v: a false flag must be sent and other sections left out", received)
	}

	if _, err := c.ResetTenantSettingsSection(ctx, "tok", "t1", "smtp"); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodDelete || path != "/api/v1/platform/tenants/t1/settings/smtp" {
		t.Errorf("delete: %s %s", method, path)
	}
}

func TestGatewayClient_TenantSettingsFailures(t *testing.T) {
	tests := []struct {
		name         string
		status       int
		wantRejected bool
		wantNotFound bool
	}{
		{name: "a rejection keeps its reason", status: 400, wantRejected: true},
		{name: "not found", status: 404, wantRejected: true, wantNotFound: true},
		{name: "a server error's message isn't for users", status: 500},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_ = json.NewEncoder(w).Encode(domain.TenantSettingsAPIResponse{Message: "reason"})
			}))
			defer server.Close()
			_, err := client.NewGatewayClient(&config.Config{GatewayURL: server.URL}, nil).GetTenantSettings(context.Background(), "", "t1")
			if err == nil {
				t.Fatal("expected an error")
			}
			var rejected *client.TenantSettingsRejectedError
			if errors.As(err, &rejected) != tt.wantRejected {
				t.Errorf("rejected = %v: %v", !tt.wantRejected, err)
			}
			if client.IsTenantNotFound(err) != tt.wantNotFound {
				t.Errorf("IsTenantNotFound: %v", err)
			}
		})
	}
}
