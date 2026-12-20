package handler_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
)

// noticeApp has one page making a gateway call, against a gateway answering with kind.
func noticeApp(t *testing.T, kind string, status int) *fiber.App {
	t.Helper()
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if kind != "" {
			w.Header().Set(client.GatewayNoticeHeader, kind)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"success":false,"error":"nope"}`))
	}))
	t.Cleanup(gateway.Close)
	gatewayClient := client.NewGatewayClient(&config.Config{GatewayURL: gateway.URL}, nil)

	app := fiber.New()
	app.Use(handler.GatewayNoticeMiddleware())
	app.Get("/page", func(c *fiber.Ctx) error {
		if _, err := gatewayClient.GetPlatformInfo(c.UserContext()); err != nil {
			return c.SendString("page with an error")
		}
		return c.SendString("page")
	})
	return app
}

func TestGatewayNoticeMiddleware(t *testing.T) {
	tests := []struct {
		name         string
		kind         string
		status       int
		htmx         bool
		wantStatus   int
		wantLocation string
		wantHX       string
		wantBody     string
	}{
		{name: "maintenance sends the page to the notice", kind: client.GatewayNoticeMaintenance, status: 503, wantStatus: 303, wantLocation: "/maintenance"},
		{name: "HTMX redirects with its header", kind: client.GatewayNoticeMaintenance, status: 503, htmx: true, wantStatus: 200, wantHX: "/maintenance"},
		{name: "closed parent portal", kind: client.GatewayNoticeParentOff, status: 403, wantStatus: 303, wantLocation: "/parent-portal-unavailable"},
		{name: "an ordinary failure stays with the page", status: 500, wantStatus: 200, wantBody: "page with an error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/page", nil)
			if tt.htmx {
				req.Header.Set("HX-Request", "true")
			}
			resp, err := noticeApp(t, tt.kind, tt.status).Test(req, 5000)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.wantStatus || resp.Header.Get("Location") != tt.wantLocation || resp.Header.Get("HX-Redirect") != tt.wantHX {
				t.Errorf("status = %d, location = %q, HX = %q", resp.StatusCode, resp.Header.Get("Location"), resp.Header.Get("HX-Redirect"))
			}
			if tt.wantBody != "" && string(body) != tt.wantBody {
				t.Errorf("body = %q", body)
			}
			if tt.wantBody == "" && strings.Contains(string(body), "page") {
				t.Errorf("the failed page's body was kept: %q", body)
			}
		})
	}
}

type noticeSource struct {
	status *domain.MaintenanceStatus
	err    error
}

func (noticeSource) GetPlatformInfo(context.Context) (*domain.PlatformInfo, error) {
	return &domain.PlatformInfo{}, nil
}

func (s noticeSource) GetMaintenanceStatus(context.Context) (*domain.MaintenanceStatus, error) {
	return s.status, s.err
}

func TestMaintenancePage(t *testing.T) {
	end := time.Date(2030, 3, 9, 14, 5, 0, 0, time.UTC)
	tests := []struct {
		name       string
		source     noticeSource
		wantStatus int
		wantText   string
	}{
		{name: "shows the notice", source: noticeSource{status: &domain.MaintenanceStatus{IsActive: true, NoticeMessage: "Back at noon", EstimatedEndAt: &end}}, wantStatus: 503, wantText: "Back at noon"},
		{name: "shows the end time", source: noticeSource{status: &domain.MaintenanceStatus{IsActive: true, EstimatedEndAt: &end}}, wantStatus: 503, wantText: "2030"},
		{name: "ended goes back to the app", source: noticeSource{status: &domain.MaintenanceStatus{}}, wantStatus: 303},
		{name: "unreadable status still shows a notice", source: noticeSource{err: errors.New("down")}, wantStatus: 503},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			handler.SetupGatewayNoticeRoutes(app, tt.source)
			resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/maintenance", nil))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			if !strings.Contains(string(body), tt.wantText) {
				t.Errorf("page doesn't contain %q", tt.wantText)
			}
		})
	}
}

// With mock fallback on, as it is by default, a 503 otherwise looks like an offline gateway and gets mock
// data, which would hide maintenance from the user.
func TestGatewayNotice_NotHiddenByMockFallback(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(client.GatewayNoticeHeader, client.GatewayNoticeMaintenance)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"success":false,"error":"Back soon"}`))
	}))
	defer gateway.Close()
	mockUsed := false
	mockHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mockUsed = true
		_, _ = w.Write([]byte(`{"success":true,"data":{}}`))
	})
	gatewayClient := client.NewGatewayClient(&config.Config{GatewayURL: gateway.URL, Environment: "test", MockFallback: true}, mockHandler)

	ctx, notice := client.WithGatewayNotice(context.Background())
	if _, err := gatewayClient.GetPlatformInfo(ctx); err == nil {
		t.Error("the call should report the 503")
	}
	if mockUsed {
		t.Error("mock data replaced the maintenance answer")
	}
	if notice.Kind() != client.GatewayNoticeMaintenance {
		t.Errorf("notice = %q", notice.Kind())
	}
}
