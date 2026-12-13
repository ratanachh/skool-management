package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

func newTeacherOverviewApp(t *testing.T, gw http.HandlerFunc) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(gw)
	t.Cleanup(srv.Close)
	cfg := newTestConfig(srv.URL)
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, srv.Client())).SetupRoutes(app)
	return app
}

func doTeacherGet(t *testing.T, app *fiber.App, path string) *http.Response {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("teacher", "teacher.user", "Test Teacher", "Skool Academy")})
	req.AddCookie(&http.Cookie{Name: "skool_lang", Value: "en"})
	res, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	return res
}

func TestTeacherOverview_RealDataAndEmptyStates(t *testing.T) {
	app := newTeacherOverviewApp(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"user_id": "u-1", "subdomain": "greenwood", "tenant_id": "t-1"},
			})
		case "/api/v1/academic/teachers/me/dashboard":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": domain.TeacherDashboard{
					TeacherID:            "stf-1",
					TotalTodayClasses:    2,
					PendingUngradedCount: 4,
					TodayPeriods: []domain.TeacherScheduleSlot{
						{SlotID: "s-1", SubjectName: "Physics", ClassName: "Grade 8", SectionName: "8A", StartTime: "08:00", EndTime: "09:00"},
					},
				},
			})
		case "/api/v1/academic/teachers/me/scope":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": domain.TeacherScopeView{
					Classes: []domain.TeacherScopeClass{
						{
							ClassID: "cls-8", ClassName: "Grade 8", SectionID: "sec-8a", SectionName: "8A",
							IsHeadTeacher: true,
							Subjects:      []domain.TeacherScopeSubject{{SubjectID: "sub-phy", Name: "Physics"}},
						},
					},
				},
			})
		case "/api/v1/academic/timetable/teachers/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": domain.TeacherSchedule{
					TeacherID:    "stf-1",
					TotalPeriods: 1,
					Slots: []domain.TeacherTimetableSlot{
						{ID: "slot-1", DayOfWeek: "TUESDAY", SubjectName: "Physics", ClassName: "Grade 8", StartTime: "08:00", EndTime: "09:00"},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	// Dashboard shows real counts and today's periods, no lesson plans/materials.
	res := doTeacherGet(t, app, "/teacher/")
	b, _ := io.ReadAll(res.Body)
	body := string(b)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Physics") {
		t.Fatalf("dashboard status=%d body=%s", res.StatusCode, body)
	}
	if strings.Contains(strings.ToLower(body), "lesson plan") || strings.Contains(strings.ToLower(body), "study material") {
		t.Fatalf("dashboard must not render lesson plans or study materials (AC5)")
	}

	// Classes shows head-teacher badge and links to attendance & grading.
	res = doTeacherGet(t, app, "/teacher/classes")
	b, _ = io.ReadAll(res.Body)
	classesBody := string(b)
	if res.StatusCode != http.StatusOK || !strings.Contains(classesBody, "Head teacher") {
		t.Fatalf("classes status=%d missing Head teacher badge", res.StatusCode)
	}
	if !strings.Contains(classesBody, "/teacher/attendance?class_id=cls-8") || !strings.Contains(classesBody, "/teacher/grading?class_id=cls-8") {
		t.Fatalf("classes missing attendance/grading links")
	}

	// Schedule shows weekday slots.
	res = doTeacherGet(t, app, "/teacher/schedule")
	b, _ = io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(b), "Tuesday") {
		t.Fatalf("schedule status=%d missing Tuesday", res.StatusCode)
	}
}

func TestTeacherOverview_BackendFailureNeverLeaksRawError(t *testing.T) {
	rawErr := "pq: relation timetable_slots does not exist at 10.0.0.5"
	app := newTeacherOverviewApp(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/auth/me" {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"user_id": "u-1"}})
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": rawErr}})
	})

	for _, path := range []string{"/teacher/", "/teacher/classes", "/teacher/schedule"} {
		res := doTeacherGet(t, app, path)
		b, _ := io.ReadAll(res.Body)
		body := string(b)
		if !strings.Contains(body, "Could not load your teaching information") {
			t.Errorf("%s missing localized error message", path)
		}
		if strings.Contains(body, rawErr) {
			t.Errorf("%s leaked raw error %q", path, rawErr)
		}
	}
}
