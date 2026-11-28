package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

func newTestRequest(method, path, host, origin, referer, secFetchSite string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	if host != "" {
		req.Host = host
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	if secFetchSite != "" {
		req.Header.Set("Sec-Fetch-Site", secFetchSite)
	}
	return req
}

func TestValidateOrigin(t *testing.T) {
	app := fiber.New()
	app.Use(middleware.ValidateOrigin())

	app.Get("/read", func(c *fiber.Ctx) error {
		return c.SendString("read OK")
	})
	app.Head("/read", func(c *fiber.Ctx) error {
		return c.SendString("head OK")
	})
	app.Post("/write", func(c *fiber.Ctx) error {
		return c.SendString("write OK")
	})
	app.Put("/write", func(c *fiber.Ctx) error {
		return c.SendString("put OK")
	})
	app.Patch("/write", func(c *fiber.Ctx) error {
		return c.SendString("patch OK")
	})
	app.Delete("/write", func(c *fiber.Ctx) error {
		return c.SendString("delete OK")
	})

	t.Run("GET and HEAD never blocked even with cross-origin headers", func(t *testing.T) {
		req := newTestRequest(http.MethodGet, "/read", "school-a.skool.com", "http://school-b.skool.com", "", "cross-site")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Errorf("expected GET to pass (200), got %d", resp.StatusCode)
		}

		headReq := newTestRequest(http.MethodHead, "/read", "school-a.skool.com", "", "", "")
		headResp, err := app.Test(headReq)
		if err != nil {
			t.Fatalf("app.Test failed: %v", err)
		}
		if headResp.StatusCode != http.StatusOK {
			t.Errorf("expected HEAD to pass (200), got %d", headResp.StatusCode)
		}
	})

	t.Run("POST same-host Origin passes (e.g. htmx)", func(t *testing.T) {
		req := newTestRequest(http.MethodPost, "/write", "school-a.skool.com", "http://school-a.skool.com", "", "same-origin")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Errorf("expected same-host POST to pass (200), got %d", resp.StatusCode)
		}
	})

	t.Run("POST with port in Origin and Host passes", func(t *testing.T) {
		req := newTestRequest(http.MethodPost, "/write", "localhost:3000", "http://localhost:3000", "", "")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Errorf("expected localhost:3000 POST to pass, got %d", resp.StatusCode)
		}
	})

	t.Run("POST cross-subdomain Origin gets 403", func(t *testing.T) {
		req := newTestRequest(http.MethodPost, "/write", "school-a.skool.com", "http://school-b.skool.com", "", "")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test failed: %v", err)
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("expected cross-subdomain POST to get 403, got %d", resp.StatusCode)
		}
	})

	t.Run("POST Sec-Fetch-Site same-site gets 403", func(t *testing.T) {
		req := newTestRequest(http.MethodPost, "/write", "school-a.skool.com", "http://school-a.skool.com", "", "same-site")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test failed: %v", err)
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("expected same-site Sec-Fetch-Site to get 403, got %d", resp.StatusCode)
		}
	})

	t.Run("POST same-host Referer without Origin passes", func(t *testing.T) {
		req := newTestRequest(http.MethodPost, "/write", "school-a.skool.com", "", "http://school-a.skool.com/admin/settings", "")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test failed: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Errorf("expected same-host Referer to pass (200), got %d", resp.StatusCode)
		}
	})

	t.Run("POST cross-subdomain Referer gets 403", func(t *testing.T) {
		req := newTestRequest(http.MethodPost, "/write", "school-a.skool.com", "", "http://school-b.skool.com/page", "")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test failed: %v", err)
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("expected cross-subdomain Referer to get 403, got %d", resp.StatusCode)
		}
	})

	t.Run("POST with both Origin and Referer absent gets 403", func(t *testing.T) {
		req := newTestRequest(http.MethodPost, "/write", "school-a.skool.com", "", "", "")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test failed: %v", err)
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("expected POST with neither Origin nor Referer to get 403, got %d", resp.StatusCode)
		}
	})

	t.Run("PUT, PATCH, DELETE protected by origin check", func(t *testing.T) {
		for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
			req := newTestRequest(method, "/write", "school-a.skool.com", "", "", "")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("app.Test failed: %v", err)
			}
			if resp.StatusCode != http.StatusForbidden {
				t.Errorf("expected %s without origin to get 403, got %d", method, resp.StatusCode)
			}
		}
	})
}
