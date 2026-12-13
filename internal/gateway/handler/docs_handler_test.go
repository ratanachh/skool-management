package handler_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/internal/gateway/service"
)

func TestDocsHandler_RoutesAndErrors(t *testing.T) {
	t.Chdir("../../..")
	app := fiber.New()
	handler.NewDocsHandler(service.NewDocsService()).RegisterRoutes(app)

	for _, path := range []string{"/docs", "/docs/index.html"} {
		t.Run("UI "+path, func(t *testing.T) {
			resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("%s status = %d, want 200", path, resp.StatusCode)
			}
			if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
				t.Errorf("%s Content-Type = %q, want text/html", path, ct)
			}
		})
	}

	for _, path := range []string{"/openapi.json", "/swagger.json", "/openapi/auth.json", "/openapi/auth"} {
		t.Run("spec "+path, func(t *testing.T) {
			resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("%s status = %d, want 200", path, resp.StatusCode)
			}
			if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
				t.Errorf("%s Content-Type = %q, want application/json", path, ct)
			}
		})
	}

	t.Run("unknown spec returns 404", func(t *testing.T) {
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/openapi/does-not-exist.json", nil))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("status = %d, want 404 (%s)", resp.StatusCode, body)
		}
	})
}
