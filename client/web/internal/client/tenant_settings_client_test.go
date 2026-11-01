package client_test

import (
	"context"
	"encoding/json"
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
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": domain.TenantSettingsView{}})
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
		wantReason   bool
		wantNotFound bool
	}{
		{name: "a rejection keeps its reason", status: 400, wantReason: true},
		{name: "not found", status: 404, wantReason: true, wantNotFound: true},
		{name: "a server error's message isn't for users", status: 500},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				// The real API's error envelope.
				_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "reason"})
			}))
			defer server.Close()
			_, err := client.NewGatewayClient(&config.Config{GatewayURL: server.URL}, nil).GetTenantSettings(context.Background(), "", "t1")
			if err == nil {
				t.Fatal("expected an error")
			}
			message, ok := client.ValidationMessage(err)
			if ok != tt.wantReason || (ok && message != "reason") {
				t.Errorf("ValidationMessage = %q, %v", message, ok)
			}
			if client.IsTenantNotFound(err) != tt.wantNotFound {
				t.Errorf("IsTenantNotFound: %v", err)
			}
		})
	}
}

func TestGatewayClient_SchoolSMTP(t *testing.T) {
	var method, path string
	var received domain.SMTPConfig
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		if r.Method == http.MethodPut {
			_ = json.NewDecoder(r.Body).Decode(&received)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": domain.SchoolSMTP{Source: domain.SMTPSourceSchool}})
	}))
	defer server.Close()
	c := client.NewGatewayClient(&config.Config{GatewayURL: server.URL}, nil)
	ctx := context.Background()

	got, err := c.GetSchoolSMTP(ctx, "tok")
	if err != nil || got.Source != domain.SMTPSourceSchool || method != http.MethodGet || path != "/api/v1/platform/settings/smtp" {
		t.Errorf("get: %+v, err = %v, %s %s", got, err, method, path)
	}
	if _, err := c.UpdateSchoolSMTP(ctx, "tok", domain.SMTPConfig{Host: "h"}); err != nil || method != http.MethodPut || received.Host != "h" {
		t.Errorf("put: err = %v, %s, %+v", err, method, received)
	}
	if _, err := c.ResetSchoolSMTP(ctx, "tok"); err != nil || method != http.MethodDelete {
		t.Errorf("delete: err = %v, %s", err, method)
	}
}
