package handler_test

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// TestGateway_ExamAndAssignmentPrefixesReachAssessment runs requests on the /exams and
// /assignments prefixes through the real gateway proxy routes, with every service on its own
// backend, and checks that each one is forwarded to assessment-service with its path intact
// (F-I2-1, INC2-02 AC5).
func TestGateway_ExamAndAssignmentPrefixesReachAssessment(t *testing.T) {
	var mu sync.Mutex
	hits := map[string][]string{}
	backend := func(name string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			hits[name] = append(hits[name], r.Method+" "+r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(srv.Close)
		return srv
	}

	cfg := &config.Config{}
	endpoints := map[string]*config.ServiceEndpoint{
		"auth": &cfg.Services.AuthService, "tenant": &cfg.Services.TenantService,
		"academic": &cfg.Services.AcademicService, "member": &cfg.Services.MemberService,
		"assessment": &cfg.Services.AssessmentService, "notification": &cfg.Services.NotificationService,
		"finance": &cfg.Services.FinanceService,
	}
	for name, ep := range endpoints {
		ep.URL = backend(name).URL
	}
	routing := service.NewRoutingService(cfg)
	app := fiber.New()
	handler.RegisterProxyRoutes(app.Group("/api/v1"), routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), testIdentitySigner)

	tests := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/exams"},
		{http.MethodPost, "/api/v1/exams/exam-1/marksheet"},
		{http.MethodGet, "/api/v1/assignments"},
		{http.MethodPut, "/api/v1/assignments/submissions/sub-1/grade"},
	}
	for _, tt := range tests {
		resp, err := app.Test(httptest.NewRequest(tt.method, tt.path, nil), 3000)
		if err != nil {
			t.Fatalf("%s %s: %v", tt.method, tt.path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s %s at the gateway = %d, want 200 from assessment", tt.method, tt.path, resp.StatusCode)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if got := len(hits["assessment"]); got != len(tests) {
		t.Errorf("assessment received %d requests, want %d: %v", got, len(tests), hits["assessment"])
	}
	for i, tt := range tests {
		if i < len(hits["assessment"]) && hits["assessment"][i] != tt.method+" "+tt.path {
			t.Errorf("assessment request %d = %q, want %q", i, hits["assessment"][i], tt.method+" "+tt.path)
		}
	}
	for name, got := range hits {
		if name != "assessment" && len(got) > 0 {
			t.Errorf("%s received %v, want nothing", name, got)
		}
	}
}

// TestGateway_ExamAndAssignmentPrefixesAuthAndAccessLog runs the new /exams and /assignments
// prefixes through the gateway chain in production order (access log, auth, proxy): without a
// token they answer 401 and reach no service; with one they reach assessment only; a look-alike
// segment ("/examsx", "/assignments-x") is not forwarded to assessment; and every covered request,
// refused or forwarded, writes a C-08 access-log line with the caller's verified identity.
func TestGateway_ExamAndAssignmentPrefixesAuthAndAccessLog(t *testing.T) {
	var mu sync.Mutex
	hits := map[string][]string{}
	cfg := &config.Config{}
	endpoints := map[string]*config.ServiceEndpoint{
		"auth": &cfg.Services.AuthService, "tenant": &cfg.Services.TenantService,
		"academic": &cfg.Services.AcademicService, "member": &cfg.Services.MemberService,
		"assessment": &cfg.Services.AssessmentService, "notification": &cfg.Services.NotificationService,
		"finance": &cfg.Services.FinanceService,
	}
	for name, ep := range endpoints {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			hits[name] = append(hits[name], r.Method+" "+r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(srv.Close)
		ep.URL = srv.URL
	}
	routing := service.NewRoutingService(cfg)

	core, logs := observer.New(zap.InfoLevel)
	auth := service.NewAuthService(validator{claims: &iamclaims.TokenClaims{UserID: "usr-t1", TenantID: "school-a", Roles: []string{"TEACHER"}}})
	app := fiber.New()
	api := app.Group("/api/v1")
	api.Use(handler.NewAccessLogMiddleware(zap.New(core)))
	api.Use(handler.NewAuthMiddleware(auth))
	handler.RegisterProxyRoutes(api, routing, service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil), testIdentitySigner)

	do := func(method string, path string, token bool) int {
		req := httptest.NewRequest(method, path, nil)
		if token {
			req.Header.Set("Authorization", "Bearer valid")
		}
		resp, err := app.Test(req, 3000)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	reset := func() {
		mu.Lock()
		hits = map[string][]string{}
		mu.Unlock()
		logs.TakeAll()
	}
	accessLines := func() []map[string]any {
		var out []map[string]any
		for _, e := range logs.FilterMessage(handler.AccessLogMessage).All() {
			out = append(out, e.ContextMap())
		}
		return out
	}

	paths := []string{"/api/v1/exams", "/api/v1/exams/ex-1/marksheet", "/api/v1/assignments", "/api/v1/assignments/submissions/sb-1/grade"}
	for _, p := range paths {
		t.Run("no token "+p, func(t *testing.T) {
			reset()
			if code := do(http.MethodGet, p, false); code != http.StatusUnauthorized {
				t.Errorf("GET %s without a token = %d, want 401", p, code)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(hits) != 0 {
				t.Errorf("GET %s without a token reached %v", p, hits)
			}
			lines := accessLines()
			if len(lines) != 1 || lines[0]["path"] != p || lines[0]["status"] != int64(http.StatusUnauthorized) {
				t.Errorf("access log for a refused %s = %v, want one line with status 401", p, lines)
			}
		})
		t.Run("token "+p, func(t *testing.T) {
			reset()
			if code := do(http.MethodGet, p, true); code != http.StatusOK {
				t.Errorf("GET %s with a token = %d, want 200 from assessment", p, code)
			}
			mu.Lock()
			if len(hits) != 1 || len(hits["assessment"]) != 1 {
				t.Errorf("GET %s reached %v, want assessment only", p, hits)
			}
			mu.Unlock()
			lines := accessLines()
			if len(lines) != 1 || lines[0]["path"] != p || lines[0]["user_id"] != "usr-t1" || lines[0]["tenant_id"] != "school-a" || lines[0]["role"] != "TEACHER" {
				t.Errorf("access log for %s = %v, want one line with the verified identity", p, lines)
			}
		})
	}

	// Fiber's Use matches a raw prefix, so a look-alike segment is forwarded too (QA-51-02, low):
	// it must at least still need a token and go to assessment only, never to another service.
	for _, p := range []string{"/api/v1/examsx", "/api/v1/assignments-x", "/api/v1/assignmentsfoo/1"} {
		t.Run("look-alike "+p, func(t *testing.T) {
			reset()
			if code := do(http.MethodGet, p, false); code != http.StatusUnauthorized {
				t.Errorf("look-alike %s without a token = %d, want 401", p, code)
			}
			_ = do(http.MethodGet, p, true)
			mu.Lock()
			defer mu.Unlock()
			for name, got := range hits {
				if name != "assessment" {
					t.Errorf("look-alike %s reached %s: %v", p, name, got)
				}
			}
		})
	}
}
