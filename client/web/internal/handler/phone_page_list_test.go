package handler_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/mock"
)

// phonePageList is the part of test/responsive/pages.json this test reads.
type phonePageList struct {
	Pages []struct {
		Name string `json:"name"`
		Role string `json:"role"`
		Path string `json:"path"`
		Skip string `json:"skip"`
	} `json:"pages"`
}

func loadPhonePageList(t *testing.T) phonePageList {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "test", "responsive", "pages.json"))
	if err != nil {
		t.Fatalf("read pages.json: %v", err)
	}
	var list phonePageList
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatalf("decode pages.json: %v", err)
	}
	return list
}

// routePattern turns a Fiber route such as /parent/tuition/:studentId/invoices/:invoiceId into a
// regexp that matches a concrete page path from the list.
func routePattern(route string) *regexp.Regexp {
	parts := strings.Split(route, "/")
	for i, p := range parts {
		if strings.HasPrefix(p, ":") {
			parts[i] = `[^/]+`
		} else {
			parts[i] = regexp.QuoteMeta(p)
		}
	}
	return regexp.MustCompile(`^` + strings.Join(parts, "/") + `$`)
}

// The 390 px CI check only sees the pages in pages.json. A parent, student or teacher page that is
// registered but missing from the list would never be checked, so a new route without a list entry
// fails here instead of passing CI unchecked.
func TestPhonePageList_CoversEveryParentStudentAndTeacherPage(t *testing.T) {
	cfg := &config.Config{Environment: "test", MockMode: true}
	app := fiber.New()
	handler.NewDashboardHandler(cfg, client.NewGatewayClient(cfg, mock.NewHandler(cfg))).SetupRoutes(app)

	list := loadPhonePageList(t)
	var routes []string
	for _, r := range app.GetRoutes(true) {
		if r.Method != http.MethodGet {
			continue
		}
		for _, prefix := range []string{"/parent/", "/student/", "/teacher/"} {
			if strings.HasPrefix(r.Path, prefix) {
				routes = append(routes, r.Path)
			}
		}
	}
	if len(routes) < 16 {
		t.Fatalf("found only %d portal routes; the route walk is broken: %v", len(routes), routes)
	}

	for _, route := range routes {
		re := routePattern(route)
		role, _, _ := strings.Cut(strings.Trim(route, "/"), "/")
		found := false
		for _, p := range list.Pages {
			path, _, _ := strings.Cut(p.Path, "?")
			if re.MatchString(path) {
				found = true
				if p.Role != role {
					t.Errorf("page %q (%s) is checked as role %q, want %q", p.Name, p.Path, p.Role, role)
				}
			}
		}
		if !found {
			t.Errorf("route %s is not in test/responsive/pages.json, so the 390 px check never opens it", route)
		}
	}
}

// Every listed page must be a real route of its role: a typo in a path would make the check open a
// not-found page and pass it.
func TestPhonePageList_EveryListedPathIsARegisteredRoute(t *testing.T) {
	cfg := &config.Config{Environment: "test", MockMode: true}
	app := fiber.New()
	handler.NewDashboardHandler(cfg, client.NewGatewayClient(cfg, mock.NewHandler(cfg))).SetupRoutes(app)

	var patterns []*regexp.Regexp
	for _, r := range app.GetRoutes(true) {
		if r.Method == http.MethodGet {
			patterns = append(patterns, routePattern(r.Path))
		}
	}
	for _, p := range loadPhonePageList(t).Pages {
		path, _, _ := strings.Cut(p.Path, "?")
		matched := false
		for _, re := range patterns {
			if re.MatchString(path) {
				matched = true
				break
			}
		}
		if !matched {
			t.Errorf("page %q has path %s, which no route serves", p.Name, p.Path)
		}
		portal := p.Role
		if portal == "school_admin" {
			portal = "admin" // the school admin's pages live under /admin
		}
		if !strings.HasPrefix(path, "/"+portal+"/") {
			t.Errorf("page %q (%s) is outside the %s portal", p.Name, p.Path, p.Role)
		}
	}
}
