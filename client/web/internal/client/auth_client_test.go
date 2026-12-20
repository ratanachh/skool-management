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

func TestGatewayClient_RevokeToken(t *testing.T) {
	t.Run("Successful Revoke", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/auth/logout" {
				t.Errorf("expected path /api/v1/auth/logout, got %s", r.URL.Path)
			}
			if r.Method != http.MethodPost {
				t.Errorf("expected POST method, got %s", r.Method)
			}
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("failed to decode request body: %v", err)
			}
			if body["refresh_token"] != "rt-cookie-val" {
				t.Errorf("expected refresh_token 'rt-cookie-val', got %q", body["refresh_token"])
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		if err := gc.RevokeToken(context.Background(), "rt-cookie-val"); err != nil {
			t.Fatalf("unexpected error revoking token: %v", err)
		}
	})

	t.Run("Empty Token Is No-Op", func(t *testing.T) {
		gc := client.NewGatewayClientWithHTTP(&config.Config{}, http.DefaultClient)
		if err := gc.RevokeToken(context.Background(), "   "); err != nil {
			t.Fatalf("expected nil for empty token, got %v", err)
		}
	})

	t.Run("Server Error Returns Error Without Token", func(t *testing.T) {
		const secret = "rt-do-not-log-me"
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer server.Close()

		gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
		err := gc.RevokeToken(context.Background(), secret)
		if err == nil {
			t.Fatal("expected error on 503 response, got nil")
		}
		if err.Error() == "" || err.Error() == secret {
			t.Fatalf("unexpected error string: %v", err)
		}
	})
}
