package client_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
)

func TestGatewayClient_GetSchoolCurrency(t *testing.T) {
	t.Run("success KHR", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/tenants/me/currency" {
				t.Fatalf("unexpected path: %s", r.URL.Path)
			}
			if r.Header.Get("Authorization") != "Bearer test-token" {
				t.Fatalf("missing or wrong auth header: %s", r.Header.Get("Authorization"))
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]string{
					"currency": "KHR",
				},
			})
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		currency, err := gc.GetSchoolCurrency(context.Background(), "test-token")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if currency != "KHR" {
			t.Errorf("got %q, want KHR", currency)
		}
	})

	t.Run("backend error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": false,
				"message": "database error",
			})
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		_, err := gc.GetSchoolCurrency(context.Background(), "test-token")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})
}
