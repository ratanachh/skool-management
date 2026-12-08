package handler_test

import (
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
)

func TestListenAddr(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		port    string
		want    string
		wantErr bool
	}{
		{name: "empty falls back to 3000", port: "", want: ":3000"},
		{name: "blank falls back to 3000", port: "  ", want: ":3000"},
		{name: "custom port", port: "3101", want: ":3101"},
		{name: "surrounding space is ignored", port: " 8080 ", want: ":8080"},
		{name: "lowest port", port: "1", want: ":1"},
		{name: "highest port", port: "65535", want: ":65535"},
		{name: "non-numeric is refused", port: "abc", wantErr: true},
		{name: "address form is refused", port: ":3000", wantErr: true},
		{name: "zero is refused", port: "0", wantErr: true},
		{name: "negative is refused", port: "-1", wantErr: true},
		{name: "above range is refused", port: "65536", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := handler.ListenAddr(tt.port)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ListenAddr(%q) = %q, want an error", tt.port, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ListenAddr(%q) error: %v", tt.port, err)
			}
			if got != tt.want {
				t.Errorf("ListenAddr(%q) = %q, want %q", tt.port, got, tt.want)
			}
		})
	}
}

func TestHealthAnswersWithoutSessionAndIsNotCached(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		method     string
		cookie     string
		wantStatus int
	}{
		{name: "no session", method: fiber.MethodGet, wantStatus: fiber.StatusOK},
		{name: "with an invalid session cookie", method: fiber.MethodGet, cookie: "access_token=bogus", wantStatus: fiber.StatusOK},
		{name: "head request", method: fiber.MethodHead, wantStatus: fiber.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app := fiber.New()
			handler.SetupHealthRoute(app)
			// Anything registered after the health route must not run for it.
			app.Use(func(c *fiber.Ctx) error {
				t.Errorf("middleware after the health route ran for %s", c.Path())
				return c.SendStatus(fiber.StatusUnauthorized)
			})

			req := httptest.NewRequest(tt.method, "/health", nil)
			if tt.cookie != "" {
				req.Header.Set("Cookie", tt.cookie)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("app.Test: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()

			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			if got := resp.Header.Get(fiber.HeaderCacheControl); got != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", got)
			}
			if tt.method == fiber.MethodGet {
				body, _ := io.ReadAll(resp.Body)
				if string(body) != `{"status":"ok"}` {
					t.Errorf("body = %s, want {\"status\":\"ok\"}", body)
				}
			}
		})
	}
}
