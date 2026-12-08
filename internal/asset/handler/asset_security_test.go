package handler_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/asset/handler"
	"github.com/ratanachh/skool-management/internal/asset/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/storage"
)

func newAssetSecurityApp(cli storage.Client, tenantID, role string) *fiber.App {
	svc := service.NewAssetService(cli, service.AssetServiceConfig{
		PublicBucket:       "skool-public",
		PrivateBucket:      "skool-private",
		PresignedTTL:       15 * time.Minute,
		MaxSmallUploadSize: 10 << 20,
		MaxLargeUploadSize: 100 << 20,
	})
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		if tenantID != "" {
			c.Locals(middleware.LocalTenantID, tenantID)
		}
		c.Locals(middleware.LocalUserID, "usr-sec30")
		if role != "" {
			c.Locals(middleware.LocalUserRole, role)
		}
		return c.Next()
	})
	handler.NewAssetHandler(svc).RegisterRoutes(app.Group("/api/v1"))
	return app
}

// TestAssetSecurity_PrivateFileAccessAndHeaders re-runs C-09 (role guard on private files), C-15 (CSP + nosniff on
// every file delivery; SVG opens as a download), and C-01 (cross-tenant private asset key isolation) against develop.
func TestAssetSecurity_PrivateFileAccessAndHeaders(t *testing.T) {
	t.Run("C-09 PARENT and STUDENT receive 403 on all private asset operations", func(t *testing.T) {
		for _, role := range []string{"PARENT", "STUDENT"} {
			for _, route := range protectedRoutes() {
				t.Run(role+"/"+route.name, func(t *testing.T) {
					var calls atomic.Int32
					app := newAssetSecurityApp(countingStorage(&calls), accessTenant, role)
					st, body := send(t, app, route)
					if st != http.StatusForbidden {
						t.Fatalf("status = %d, want 403 (%s)", st, body)
					}
					if calls.Load() != 0 {
						t.Errorf("storage touched %d times by %s", calls.Load(), role)
					}
				})
			}
		}
	})

	t.Run("C-15 SVG asset delivery is a sandboxed download with nosniff", func(t *testing.T) {
		svgStorage := &mockStorageClient{
			getObjectFunc: func(_ context.Context, bucket, key string, _, _ int64) (io.ReadCloser, storage.ObjectInfo, error) {
				const svg = `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`
				return io.NopCloser(strings.NewReader(svg)),
					storage.ObjectInfo{Key: key, Bucket: bucket, Size: int64(len(svg)), ContentType: "image/svg+xml"}, nil
			},
		}
		for _, path := range []string{
			"/api/v1/assets/public/" + accessTenant + "/branding/logo.svg",
			"/api/v1/assets/private/" + accessTenant + "/docs/diagram.svg",
		} {
			app := newAssetSecurityApp(svgStorage, accessTenant, "SCHOOL_ADMIN")
			resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), 5000)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s status = %d, want 200", path, resp.StatusCode)
			}
			if got := resp.Header.Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
				t.Errorf("%s CSP = %q, want \"default-src 'none'; sandbox\"", path, got)
			}
			if got := resp.Header.Get("Content-Disposition"); got != "attachment" {
				t.Errorf("%s Content-Disposition = %q, want attachment", path, got)
			}
			if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("%s X-Content-Type-Options = %q, want nosniff", path, got)
			}
		}
	})

	t.Run("C-01 cross-tenant private asset key is rejected", func(t *testing.T) {
		var calls atomic.Int32
		app := newAssetSecurityApp(countingStorage(&calls), "tenant_other", "SCHOOL_ADMIN")
		for _, r := range []assetRoute{
			{name: "private GET other tenant", method: http.MethodGet, path: "/api/v1/assets/private/" + accessTenant + "/kyc/passport.pdf"},
			{name: "presign download other tenant", method: http.MethodPost, path: "/api/v1/assets/private/presign-download", body: jsonBody(`{"object_key":"` + privateKey + `"}`)},
			{name: "delete other tenant", method: http.MethodDelete, path: "/api/v1/assets/" + privateKey},
		} {
			st, _ := send(t, app, r)
			if st != http.StatusForbidden && st != http.StatusNotFound {
				t.Errorf("%s status = %d, want 403/404", r.name, st)
			}
			if calls.Load() != 0 {
				t.Errorf("%s touched storage %d times", r.name, calls.Load())
			}
		}
	})
}
