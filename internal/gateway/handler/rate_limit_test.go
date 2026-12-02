package handler_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/valyala/fasthttp"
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
			handler.RegisterAuthRateLimits(api)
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

// refreshApp limits session renewals in front of a stand-in for auth-service, reading the address from
// X-Forwarded-For.
func refreshApp(t *testing.T, answer func(token string) int) func(address string, token string) int {
	t.Helper()
	app := fiber.New(fiber.Config{ProxyHeader: fiber.HeaderXForwardedFor, Immutable: true})
	api := app.Group("/api/v1")
	handler.RegisterAuthRateLimits(api)
	api.Post("/auth/*", func(c *fiber.Ctx) error { return c.SendStatus(answer(c.Get("X-Token"))) })
	return func(address string, token string) int {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.Header.SetMethod(http.MethodPost)
		ctx.Request.SetRequestURI("/api/v1/auth/refresh")
		ctx.Request.Header.Set("X-Forwarded-For", address)
		ctx.Request.Header.Set("X-Token", token)
		app.Handler()(ctx)
		return ctx.Response.StatusCode()
	}
}

func TestAuthRateLimits_FailedRefreshesOfOneAddress(t *testing.T) {
	refresh := refreshApp(t, func(token string) int {
		if token == "good" {
			return http.StatusOK
		}
		return http.StatusUnauthorized
	})
	for i := range 300 {
		if got := refresh("192.0.2.1", "bad"); got != http.StatusUnauthorized {
			t.Fatalf("failure %d: %d", i+1, got)
		}
	}
	for _, token := range []string{"bad", "good"} {
		if got := refresh("192.0.2.1", token); got != http.StatusTooManyRequests {
			t.Errorf("after 300 failures, a %s one: %d, want 429", token, got)
		}
	}
	// Another address, and another route for the same one, have their own counts.
	if got := refresh("192.0.2.2", "good"); got != http.StatusOK {
		t.Errorf("another address: %d", got)
	}
}

func TestAuthRateLimits_SuccessfulRefreshesNeverCount(t *testing.T) {
	refresh := refreshApp(t, func(string) int { return http.StatusOK })
	for i := range 1000 {
		if got := refresh("192.0.2.1", "good"); got != http.StatusOK {
			t.Fatalf("success %d: %d", i+1, got)
		}
	}
}

// A whole school renews through one address, at the same time.
func TestAuthRateLimits_ParallelRefreshesOfOneAddressPass(t *testing.T) {
	arrived, release := make(chan struct{}, 200), make(chan struct{})
	refresh := refreshApp(t, func(string) int {
		arrived <- struct{}{}
		<-release
		return http.StatusOK
	})
	results := make(chan int, 200)
	for range 200 {
		go func() { results <- refresh("192.0.2.1", "good") }()
	}
	for range 200 {
		select {
		case <-arrived:
		case <-time.After(20 * time.Second):
			t.Fatal("not all 200 renewals reached auth-service at once")
		}
	}
	close(release)
	for range 200 {
		if got := <-results; got != http.StatusOK {
			t.Errorf("a parallel success: %d", got)
		}
	}
}

// Sign-in and renewal of one address are counted apart.
func TestAuthRateLimits_SignInAndRefreshAreCountedApart(t *testing.T) {
	app := fiber.New()
	api := app.Group("/api/v1")
	handler.RegisterAuthRateLimits(api)
	api.Post("/auth/*", func(c *fiber.Ctx) error { return c.SendStatus(http.StatusUnauthorized) })
	post := func(path string) int {
		resp, err := app.Test(httptest.NewRequest(http.MethodPost, path, nil))
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode
	}
	for range handler.LoginFailuresMaxPerWindow + 1 {
		post("/api/v1/auth/login")
	}
	if got := post("/api/v1/auth/login"); got != http.StatusTooManyRequests {
		t.Fatalf("sign-in: %d, want 429", got)
	}
	if got := post("/api/v1/auth/refresh"); got != http.StatusUnauthorized {
		t.Errorf("renewal: %d, want it passed on", got)
	}
}
