package handler_test

import (
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/handler"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

// The period-slot lookup needs assessment-service's own token. This app has no scope repository, so
// an accepted request answers 503 and a refused one 401.
func TestPeriodSlotsRouteAcceptsOnlyTheTrustedServiceToken(t *testing.T) {
	app := setupInternalAcademicApp(t, newMockAcademicRepository())
	tests := []struct {
		name, header, token string
		want                int
	}{
		{"no token", servicetoken.Header, "", 401},
		{"garbage", servicetoken.Header, "not.a.token", 401},
		{"untrusted caller", servicetoken.Header, signAs(t, "finance-service", "academic-service", internalSchoolA), 401},
		{"the gateway", servicetoken.Header, signAs(t, "api-gateway", "academic-service", internalSchoolA), 401},
		{"token for another service", servicetoken.Header, signAs(t, "assessment-service", "member-service", internalSchoolA), 401},
		{"service token as a bearer token", "Authorization", "Bearer " + signAs(t, "assessment-service", "academic-service", internalSchoolA), 401},
		{"trusted caller", servicetoken.Header, signAs(t, "assessment-service", "academic-service", internalSchoolA), 503},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, path := range []string{"/api/v1/internal/timetable/period-slots", "/API/V1/Internal/Timetable/Period-Slots"} {
				req := httptest.NewRequest("GET", path+"?period_id=p1&class_id=c1&date=2026-11-30", nil)
				if tt.token != "" {
					req.Header.Set(tt.header, tt.token)
				}
				req.Header.Set("X-Tenant-ID", internalSchoolA)
				resp, err := app.Test(req)
				if err != nil {
					t.Fatal(err)
				}
				_ = resp.Body.Close()
				if resp.StatusCode != tt.want {
					t.Errorf("%s: status %d, want %d", path, resp.StatusCode, tt.want)
				}
			}
		})
	}
}

// Without the teacher-scope resolver the handler fails closed for teachers and still serves admins.
func TestAcademicHandler_TeacherRoutesFailClosedWithoutResolver(t *testing.T) {
	t.Parallel()
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals(middleware.LocalTenantID, "school-a")
		c.Locals(middleware.LocalUserID, "usr-1")
		c.Locals(middleware.LocalUserRole, c.Get("X-Test-Role"))
		return c.Next()
	})
	handler.NewAcademicHTTPHandler(newAcademicServiceForTest(newMockAcademicRepository())).RegisterRoutes(app.Group("/api/v1"))

	tests := []struct {
		role string
		path string
		want int
	}{
		{"TEACHER", "/api/v1/academic/teachers/me/scope", fiber.StatusServiceUnavailable},
		{"TEACHER", "/api/v1/academic/teachers/me/dashboard", fiber.StatusServiceUnavailable},
		{"TEACHER", "/api/v1/academic/timetable/teachers/me", fiber.StatusServiceUnavailable},
		{"TEACHER", "/api/v1/academic/teachers/stf-1/dashboard", fiber.StatusServiceUnavailable},
		{"TEACHER", "/api/v1/academic/timetable/teachers/stf-1", fiber.StatusServiceUnavailable},
		{"SCHOOL_ADMIN", "/api/v1/academic/teachers/stf-1/dashboard", fiber.StatusOK},
		{"SCHOOL_ADMIN", "/api/v1/academic/timetable/teachers/stf-1", fiber.StatusOK},
		{"SCHOOL_ADMIN", "/api/v1/academic/teachers/me/scope", fiber.StatusForbidden},
	}
	for _, tt := range tests {
		req := httptest.NewRequest("GET", tt.path, nil)
		req.Header.Set("X-Test-Role", tt.role)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tt.want {
			t.Errorf("%s %s = %d, want %d", tt.role, tt.path, resp.StatusCode, tt.want)
		}
	}
}
