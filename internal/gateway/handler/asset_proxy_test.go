package handler_test

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/pkg/middleware"
)

// The staff-role check at the edge covers the protected asset routes and nothing else, answers as
// asset-service does, and lets staff through to the proxy.
func TestRegisterAssetRoleGuard(t *testing.T) {
	t.Parallel()
	newApp := func(role string, enablePresigned bool) *fiber.App {
		app := fiber.New()
		api := app.Group("/api/v1", func(c *fiber.Ctx) error {
			c.Locals(middleware.LocalUserRole, role)
			return c.Next()
		})
		handler.RegisterAssetRoleGuard(api, enablePresigned)
		api.Use("/assets", func(c *fiber.Ctx) error { return c.SendString("proxied") })
		return app
	}
	tests := []struct {
		name            string
		method          string
		path            string
		role            string
		enablePresigned bool
		want            int
	}{
		{name: "public file for anyone", method: "GET", path: "/api/v1/assets/public/school-1/logo.png", want: 200},
		{name: "private file for a teacher", method: "GET", path: "/api/v1/assets/private/school-1/a.pdf", role: "TEACHER", want: 200},
		{name: "private file for a parent", method: "GET", path: "/api/v1/assets/private/school-1/a.pdf", role: "PARENT", want: 403},
		{name: "private head for a student", method: "HEAD", path: "/api/v1/assets/private/school-1/a.pdf", role: "STUDENT", want: 403},
		{name: "private file in another case", method: "GET", path: "/api/v1/ASSETS/Private/school-1/a.pdf", role: "PARENT", want: 403},
		{name: "upload for a parent", method: "POST", path: "/api/v1/assets/upload", role: "PARENT", want: 403},
		{name: "upload for a school admin", method: "POST", path: "/api/v1/assets/upload/", role: "SCHOOL_ADMIN", want: 200},
		{name: "delete for a parent", method: "DELETE", path: "/api/v1/assets/school-1/a.pdf", role: "PARENT", want: 403},
		{name: "delete without a role", method: "DELETE", path: "/api/v1/assets/school-1/a.pdf", want: 403},
		{name: "presign for a parent when enabled", method: "POST", path: "/api/v1/assets/upload/presign", role: "PARENT", enablePresigned: true, want: 403},
		{name: "presign for a parent when disabled goes on as asset-service answers it", method: "POST", path: "/api/v1/assets/upload/presign", role: "PARENT", want: 200},
		{name: "multipart abort for a parent when enabled", method: "POST", path: "/api/v1/assets/upload/multipart/abort", role: "PARENT", enablePresigned: true, want: 403},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			resp, err := newApp(tt.role, tt.enablePresigned).Test(httptest.NewRequest(tt.method, tt.path, nil))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.want {
				t.Fatalf("status = %d, want %d (%s)", resp.StatusCode, tt.want, body)
			}
			if tt.want != 403 {
				return
			}
			if (tt.method != "HEAD" && string(body) != `{"success":false,"error":"Forbidden"}`) || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("refusal = %s, Cache-Control %q, X-Content-Type-Options %q", body, resp.Header.Get("Cache-Control"), resp.Header.Get("X-Content-Type-Options"))
			}
		})
	}
}

// A forwarded asset answer keeps the headers the gateway set before forwarding (as CORS does) unless
// asset-service sends its own of that name, and a large body reaches the client whole.
func TestForwardAsset_KeepsTheGatewaysHeadersAndStreamsTheBody(t *testing.T) {
	t.Parallel()
	const size = 1 << 20
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Vary", "Accept-Encoding")
		w.Header().Set("Content-Length", "1048576")
		_, _ = w.Write(make([]byte, size))
	}))
	t.Cleanup(upstream.Close)
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Set("Access-Control-Allow-Origin", "https://app.example.com")
		c.Set("Vary", "Origin")
		return c.Next()
	})
	app.Get("/file", func(c *fiber.Ctx) error { return handler.ForwardAsset(c, upstream.URL+"/file", 5*time.Second) })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	t.Cleanup(func() { _ = app.ShutdownWithTimeout(time.Second) })

	resp, err := http.Get("http://" + ln.Addr().String() + "/file")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	n, err := io.Copy(io.Discard, resp.Body)
	if err != nil || n != size {
		t.Fatalf("read %d bytes (%v), want %d", n, err, size)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "https://app.example.com" {
		t.Errorf("Access-Control-Allow-Origin = %q, want the gateway's", got)
	}
	if got := strings.Join(resp.Header.Values("Vary"), ","); got != "Accept-Encoding" {
		t.Errorf("Vary = %q, want asset-service's own", got)
	}
	if got := resp.Header.Get("Content-Type"); got != "image/png" {
		t.Errorf("Content-Type = %q", got)
	}
}
