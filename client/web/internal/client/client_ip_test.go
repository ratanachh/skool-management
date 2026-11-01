package client_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
)

func TestGatewayTransport_ForwardsTheClientIP(t *testing.T) {
	tests := []struct {
		name    string
		ctx     context.Context
		spoofed string
		want    string
	}{
		{name: "the browser's IP is sent", ctx: client.WithClientIP(context.Background(), "203.0.113.7"), want: "203.0.113.7"},
		{name: "it replaces anything already on the request", ctx: client.WithClientIP(context.Background(), "203.0.113.7"), spoofed: "1.2.3.4", want: "203.0.113.7"},
		{name: "server-initiated calls send none", ctx: context.Background()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			var body string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Values("X-Forwarded-For")
				raw, _ := io.ReadAll(r.Body)
				body = string(raw)
			}))
			defer srv.Close()

			c := client.NewGatewayClient(&config.Config{GatewayURL: srv.URL}, nil)
			req, err := http.NewRequestWithContext(tt.ctx, http.MethodPost, srv.URL+"/x", strings.NewReader("payload"))
			if err != nil {
				t.Fatal(err)
			}
			if tt.spoofed != "" {
				req.Header.Set("X-Forwarded-For", tt.spoofed)
			}
			resp, err := c.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()

			if tt.want == "" && len(got) != 0 {
				t.Errorf("X-Forwarded-For = %v, want none", got)
			}
			if tt.want != "" && (len(got) != 1 || got[0] != tt.want) {
				t.Errorf("X-Forwarded-For = %v, want only %q", got, tt.want)
			}
			if body != "payload" {
				t.Errorf("body = %q, the request must still arrive intact", body)
			}
		})
	}
}
