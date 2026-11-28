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
