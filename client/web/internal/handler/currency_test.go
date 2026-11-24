package handler_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
)

func TestPageHandler_SchoolCurrency(t *testing.T) {
	t.Run("memoizes once per request and does not make second call", func(t *testing.T) {
		var callCount int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/tenants/me/currency" {
				atomic.AddInt32(&callCount, 1)
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"success": true,
					"data": map[string]string{
						"currency": "KHR",
					},
				})
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer server.Close()

		cfg := &config.Config{GatewayURL: server.URL}
		cli := client.NewGatewayClientWithHTTP(cfg, server.Client())
		h := handler.NewDashboardHandler(cfg, cli)

		app := fiber.New()
		var first, second string
		var err1, err2 error
		app.Get("/test", func(c *fiber.Ctx) error {
			first, err1 = h.SchoolCurrency(c)
			second, err2 = h.SchoolCurrency(c)
			return c.SendString(first)
		})

		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: "jwt-test-token"})
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}

		if err1 != nil || err2 != nil {
			t.Fatalf("unexpected error: err1=%v, err2=%v", err1, err2)
		}
		if first != "KHR" || second != "KHR" {
			t.Errorf("got first=%q, second=%q, want KHR", first, second)
		}
		if count := atomic.LoadInt32(&callCount); count != 1 {
			t.Errorf("expected exactly 1 gateway call per request, got %d", count)
		}
	})

	t.Run("error returns error and does not guess currency", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": false,
				"message": "database unavailable",
			})
		}))
		defer server.Close()

		cfg := &config.Config{GatewayURL: server.URL}
		cli := client.NewGatewayClientWithHTTP(cfg, server.Client())
		h := handler.NewDashboardHandler(cfg, cli)

		app := fiber.New()
		var currency string
		var currencyErr error
		app.Get("/test", func(c *fiber.Ctx) error {
			currency, currencyErr = h.SchoolCurrency(c)
			if currencyErr != nil {
				return c.Status(fiber.StatusInternalServerError).SendString("error")
			}
			return c.SendString(currency)
		})

		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test failed: %v", err)
		}
		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d", resp.StatusCode)
		}
		if currencyErr == nil {
			t.Fatal("expected error, got nil")
		}
		if currency != "" {
			t.Errorf("expected empty currency on error, got %q (must not guess a currency)", currency)
		}
	})
}
