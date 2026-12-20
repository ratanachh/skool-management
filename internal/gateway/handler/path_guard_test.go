package handler_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
)

func TestIsCanonicalPath(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		// Ordinary paths are kept as they are, whatever the case of an ID.
		{"/", true},
		{"/health", true},
		{"/api/v1/exams/ex-1/marksheet", true},
		{"/api/v1/exams/", true},
		{"/api/v1/students/STD-0001A", true},
		{"/api/v1/people/search/Jane%20Doe", true},
		{"/api/v1/people/search/%C3%A9l%C3%A8ve", true},
		{"/api/v1/files/a%2Bb", true},
		{"/api/v1/x/a.b/..c/c..", true},

		// Dot segments, plain or behind a routed prefix.
		{"/api/v1/academic/../internal/x", false},
		{"/api/v1/academic/./x", false},
		{"/api/v1/academic/..", false},
		{"/api/v1/academic/.", false},
		{"/..", false},
		// Encoded dots, either case, alone or mixed.
		{"/api/v1/academic/%2e%2e/internal/x", false},
		{"/api/v1/academic/%2E%2E/internal/x", false},
		{"/api/v1/academic/.%2e/internal/x", false},
		{"/api/v1/academic/%2e./internal/x", false},
		{"/api/v1/academic/%2e/x", false},
		// Encoded separators.
		{"/api/v1/academic/..%2finternal/x", false},
		{"/api/v1/academic/..%2Finternal/x", false},
		{"/api/v1/academic/%2e%2e%2finternal/x", false},
		{"/api/v1/academic/..%5cinternal/x", false},
		{"/api/v1/internal%2fstaff/exists", false},
		// Double encoding.
		{"/api/v1/academic/%252e%252e/internal/x", false},
		{"/api/v1/academic/..%252finternal/x", false},
		// Backslashes and empty segments.
		{"/api/v1/academic\\..\\internal/x", false},
		{"/api/v1//internal/x", false},
		{"//api/v1/exams", false},
		{"/api/v1/exams//", false},
		// Encoded characters that never need encoding, which would only disguise a segment.
		{"/api/v1/%65xams/ex-1", false},
		{"/api/v1/%69nternal/x", false},
		{"/api/v1/exams%2Dx", false},
		// Control characters and malformed escapes.
		{"/api/v1/exams%00/x", false},
		{"/api/v1/exams/%0d%0a", false},
		{"/api/v1/exams/%", false},
		{"/api/v1/exams/%2", false},
		{"/api/v1/exams/%zz", false},
		// Not a path.
		{"", false},
		{"*", false},
		{"api/v1/exams", false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := handler.IsCanonicalPath(tt.path); got != tt.want {
				t.Fatalf("IsCanonicalPath(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}

// The guard answers a refused path with 400 and a fixed message before any later handler runs,
// and lets a canonical path, with its query string, through untouched.
func TestPathGuard(t *testing.T) {
	var mu sync.Mutex
	var reached []string
	seen := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), reached...)
	}
	app := fiber.New()
	app.Use(handler.NewPathGuard())
	app.Use(func(c *fiber.Ctx) error {
		mu.Lock()
		reached = append(reached, c.OriginalURL())
		mu.Unlock()
		return c.SendStatus(http.StatusOK)
	})
	listener := listen(t, app)

	for _, path := range []string{"/api/v1/academic/../internal/x", "/api/v1/academic/%2e%2e/internal/x", "/api/v1//internal/x"} {
		status, body := rawGetBody(t, listener, path)
		if status != http.StatusBadRequest || !strings.Contains(body, "Invalid request path") {
			t.Errorf("GET %s = %d %q, want 400 Invalid request path", path, status, body)
		}
	}
	if got := seen(); len(got) != 0 {
		t.Fatalf("refused paths reached the next handler: %v", got)
	}

	const ordinary = "/api/v1/exams/ex-1/marksheet?term=t1&q=a%2Fb"
	if status, _ := rawGetBody(t, listener, ordinary); status != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", ordinary, status)
	}
	if got := seen(); len(got) != 1 || got[0] != ordinary {
		t.Fatalf("next handler saw %v, want [%s]", got, ordinary)
	}

	// Through Fiber's test client too, as the other gateway tests send requests.
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/academic/%2E%2E/internal/x", nil), 3000)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("encoded dot-segment through app.Test = %d, want 400", resp.StatusCode)
	}
}
