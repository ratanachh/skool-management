package gateway_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ratanachh/skool-management/internal/gateway"
	"github.com/ratanachh/skool-management/pkg/config"
)

func TestCORS_OnlyAllowedOriginsCanReadResponses(t *testing.T) {
	const web = "https://app.skool.test"
	tests := []struct {
		name      string
		web       config.WebConfig
		origin    string
		wantAllow string
	}{
		{name: "the web client by default", web: config.WebConfig{BaseURL: web}, origin: web, wantAllow: web},
		{name: "any other site is refused", web: config.WebConfig{BaseURL: web}, origin: "https://evil.example"},
		{name: "a lookalike is refused", web: config.WebConfig{BaseURL: web}, origin: web + ".evil.example"},
		{name: "another scheme is refused", web: config.WebConfig{BaseURL: web}, origin: "http://app.skool.test"},
		{name: "nothing configured refuses everyone", origin: web},
		{name: "a configured list replaces the default", web: config.WebConfig{BaseURL: web, AllowedOrigins: "https://a.test, https://b.test/"}, origin: "https://b.test", wantAllow: "https://b.test"},
		{name: "the default isn't added to a configured list", web: config.WebConfig{BaseURL: web, AllowedOrigins: "https://a.test"}, origin: web},
		{name: "a trailing slash in the default still matches", web: config.WebConfig{BaseURL: web + "/"}, origin: web, wantAllow: web},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{Web: tt.web}
			app := gateway.NewGatewayServer(cfg).SetupRoutes()

			for _, method := range []string{http.MethodOptions, http.MethodGet} {
				req := httptest.NewRequest(method, "/health", nil)
				req.Header.Set("Origin", tt.origin)
				req.Header.Set("Access-Control-Request-Method", http.MethodGet)
				resp, err := app.Test(req, 5000)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if got := resp.Header.Get("Access-Control-Allow-Origin"); got != tt.wantAllow {
					t.Errorf("%s: Access-Control-Allow-Origin = %q, want %q", method, got, tt.wantAllow)
				}
				if got := resp.Header.Get("Access-Control-Allow-Credentials"); got != "" {
					t.Errorf("%s: Access-Control-Allow-Credentials = %q, want none", method, got)
				}
			}
		})
	}
}
