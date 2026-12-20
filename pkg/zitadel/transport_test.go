package zitadel_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ratanachh/skool-management/pkg/zitadel"
)

// Regression guard for the "Instance not found" bug found this session: Zitadel resolves which
// instance a request belongs to by matching the HTTP Host header against the instance's
// registered ExternalDomain, not by whatever hostname the request URL actually dials — so a
// non-empty hostHeader must override the Host header Go would otherwise send (which always
// matches the request URL by default), on every outgoing request, not just some of them.
func TestNewClient_HostHeaderOverride(t *testing.T) {
	t.Parallel()

	var gotHost string
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/v2/token", func(w http.ResponseWriter, r *http.Request) {
		gotHost = r.Host
		writeJSON(w, http.StatusOK, map[string]any{
			"access_token": "access-1", "refresh_token": "refresh-1", "expires_in": 3600, "token_type": "Bearer",
		})
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	client := zitadel.NewClient(server.URL, "org-1", "proj-1", "client-1", "https://backend.example.com/callback", fakeTokenSource{token: "pat"}, "localhost")
	if _, err := client.RefreshToken(context.Background(), "refresh-1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotHost != "localhost" {
		t.Errorf("Host header = %q, want %q (hostHeader override was not applied)", gotHost, "localhost")
	}
}
