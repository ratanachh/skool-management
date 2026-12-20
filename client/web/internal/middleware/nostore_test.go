package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
	"github.com/ratanachh/skool-management/client/web/internal/session"
)

func TestNoStoreAuthenticatedHTML(t *testing.T) {
	app := fiber.New()
	app.Use(middleware.NoStoreAuthenticatedHTML())
	app.Get("/authed", func(c *fiber.Ctx) error {
		c.Locals("userSession", &session.UserSession{UserID: "u-1", Role: "parent"})
		c.Set(fiber.HeaderContentType, "text/html; charset=utf-8")
		return c.SendString("<html><body>ok</body></html>")
	})
	app.Get("/public", func(c *fiber.Ctx) error {
		c.Set(fiber.HeaderContentType, "text/html; charset=utf-8")
		return c.SendString("<html><body>login</body></html>")
	})

	// Authenticated HTML carries Cache-Control: no-store.
	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/authed", nil))
	if err != nil {
		t.Fatalf("GET /authed: %v", err)
	}
	if got := res.Header.Get(fiber.HeaderCacheControl); got != "no-store" {
		t.Errorf("authed Cache-Control = %q, want %q", got, "no-store")
	}

	// Unauthenticated HTML does not force no-store via this middleware.
	res, err = app.Test(httptest.NewRequest(http.MethodGet, "/public", nil))
	if err != nil {
		t.Fatalf("GET /public: %v", err)
	}
	if got := res.Header.Get(fiber.HeaderCacheControl); got == "no-store" {
		t.Errorf("unauthed Cache-Control = %q, did not expect no-store", got)
	}
}
