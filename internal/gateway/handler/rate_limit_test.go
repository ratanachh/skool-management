package handler_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
)

func TestPasswordResetRateLimits(t *testing.T) {
	tests := []struct {
		path string
		max  int
	}{
		{path: "/api/v1/auth/forgot-password", max: handler.ForgotPasswordMaxPerWindow},
		{path: "/api/v1/auth/reset-password", max: handler.ResetPasswordMaxPerWindow},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			forwarded := 0
			app := fiber.New()
			api := app.Group("/api/v1")
			handler.RegisterPasswordResetRateLimits(api)
			api.Use("/auth", func(c *fiber.Ctx) error { // stands in for the proxy to auth-service
				forwarded++
				return c.SendStatus(fiber.StatusAccepted)
			})

			post := func(path string) int {
				resp, err := app.Test(httptest.NewRequest(http.MethodPost, path, nil))
				if err != nil {
					t.Fatal(err)
				}
				return resp.StatusCode
			}

			for i := 0; i < tt.max; i++ {
				if got := post(tt.path); got != fiber.StatusAccepted {
					t.Fatalf("request %d: status %d, want it forwarded", i+1, got)
				}
			}
			if got := post(tt.path); got != fiber.StatusTooManyRequests {
				t.Fatalf("request %d: status %d, want 429", tt.max+1, got)
			}
			if forwarded != tt.max {
				t.Errorf("forwarded %d requests, want %d", forwarded, tt.max)
			}
			// Other auth routes aren't throttled by this limiter.
			if got := post("/api/v1/auth/login"); got != fiber.StatusAccepted {
				t.Errorf("login was throttled: %d", got)
			}
		})
	}
}
