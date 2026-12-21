package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func getTeacherPage(t *testing.T, app *fiber.App, role string, path string, lang string, htmx bool) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if role != "" {
		req.AddCookie(&http.Cookie{Name: "access_token", Value: forgedJWT(role, "teacher-user-1")})
	}
	if lang != "" {
		req.AddCookie(&http.Cookie{Name: "skool_lang", Value: lang})
	}
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func teacherAuthMeResponse(w http.ResponseWriter) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success": true,
		"data": map[string]any{
			"username":  "sarah.teacher",
			"full_name": "Sarah Jenkins",
			"tenant_id": "tenant-isolation",
			"subdomain": "alpha",
		},
	})
}

func TestTeacherOverview_DataAndNoLessonPlans(t *testing.T) {
	t.Parallel()

	var requestedPaths []string
	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		requestedPaths = append(requestedPaths, r.URL.Path)
		switch r.URL.Path {
		case "/api/v1/auth/me":
			teacherAuthMeResponse(w)
		case "/api/v1/academic/teachers/me/dashboard":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"teacher_id":             "staff-99",
					"teacher_name":           "Sarah Jenkins",
					"date":                   "2026-12-14",
					"day_of_week":            "MONDAY",
					"total_today_classes":    2,
					"pending_ungraded_count": 4,
					"total_lesson_plans":     9,
					"total_study_materials":  12,
					"current_period": map[string]any{
						"slot_id":      "s1",
						"day_of_week":  "MONDAY",
						"period_name":  "Period 1",
						"start_time":   "08:00",
						"end_time":     "08:45",
						"class_id":     "cls-1",
						"class_name":   "Grade 10",
						"section_name": "A",
						"subject_name": "Mathematics",
						"room_number":  "101",
					},
					"today_periods": []map[string]any{
						{
							"slot_id":      "s1",
							"day_of_week":  "MONDAY",
							"period_name":  "Period 1",
							"start_time":   "08:00",
							"end_time":     "08:45",
							"class_id":     "cls-1",
							"class_name":   "Grade 10",
							"section_name": "A",
							"subject_name": "Mathematics",
							"room_number":  "101",
						},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	app := newGatewayBackedApp(t, gw)
	status, body := getTeacherPage(t, app, "TEACHER", "/teacher/", "en", false)
	if status != http.StatusOK {
		t.Fatalf("GET /teacher/ = %d, want 200", status)
	}
	for _, want := range []string{"Sarah Jenkins", "Mathematics", "Grade 10", "Period 1", "08:00 - 08:45", "101", "/teacher/schedule", "/teacher/classes", "/teacher/grading"} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard missing %q", want)
		}
	}
	// Lesson plans and study materials must stay out (criterion 5), and teacher ID must not appear in URLs.
	for _, forbid := range []string{"Lesson Plan", "Study Material", "Syllabus", "staff-99"} {
		if strings.Contains(body, forbid) {
			t.Errorf("dashboard must not contain %q", forbid)
		}
	}
	for _, p := range requestedPaths {
		if strings.Contains(p, "staff-99") || strings.Contains(p, "teacher-user-1") {
			t.Errorf("gateway request path %q leaked teacher/user ID", p)
		}
	}

	// HTMX partial omits full HTML shell.
	htmxStatus, htmxBody := getTeacherPage(t, app, "TEACHER", "/teacher/", "en", true)
	if htmxStatus != http.StatusOK {
		t.Fatalf("HTMX GET /teacher/ = %d, want 200", htmxStatus)
	}
	if strings.Contains(htmxBody, "<!doctype html>") || strings.Contains(htmxBody, "<html") {
		t.Error("HTMX response should return partial content without full layout")
	}
}

func TestTeacherClasses_DataLinksAndHeadTeacherBadge(t *testing.T) {
	t.Parallel()

	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/me":
			teacherAuthMeResponse(w)
		case "/api/v1/academic/teachers/me/scope":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"classes": []map[string]any{
						{
							"class_id":        "cls-10",
							"class_name":      "Grade 10",
							"section_id":      "sec-a",
							"section_name":    "A",
							"is_head_teacher": true,
							"can_take_daily":  true,
							"can_take_period": true,
							"subjects": []map[string]any{
								{"subject_id": "sub-1", "name": "Mathematics", "name_km": "គណិតវិទ្យា"},
							},
						},
						{
							"class_id":        "cls-11",
							"class_name":      "Grade 11",
							"section_id":      "sec-b",
							"section_name":    "B",
							"is_head_teacher": false,
							"subjects": []map[string]any{
								{"subject_id": "sub-2", "name": "Physics", "name_km": ""},
							},
						},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	app := newGatewayBackedApp(t, gw)
	status, body := getTeacherPage(t, app, "TEACHER", "/teacher/classes", "en", false)
	if status != http.StatusOK {
		t.Fatalf("GET /teacher/classes = %d, want 200", status)
	}
	for _, want := range []string{
		"Grade 10 · A",
		"Grade 11 · B",
		"Head Teacher",
		"Mathematics",
		"Physics",
		"/teacher/attendance?class_id=cls-10&amp;section_id=sec-a",
		"/teacher/grading?class_id=cls-10&amp;section_id=sec-a",
		"/teacher/attendance?class_id=cls-11&amp;section_id=sec-b",
		"/teacher/grading?class_id=cls-11&amp;section_id=sec-b",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("classes page missing %q", want)
		}
	}
	if count := strings.Count(body, `data-testid="head-teacher-badge"`); count != 1 {
		t.Errorf("head-teacher-badge count = %d, want 1", count)
	}
}

func TestTeacherSchedule_GroupedByWeekday(t *testing.T) {
	t.Parallel()

	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/me":
			teacherAuthMeResponse(w)
		case "/api/v1/academic/timetable/teachers/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"total_periods": 2,
					"slots": []map[string]any{
						{
							"id": "slot-2", "class_id": "cls-11", "class_name": "Grade 11", "section_name": "B",
							"subject_id": "sub-2", "subject_name": "Physics", "period_name": "Period 2",
							"period_number": 2, "start_time": "09:00", "end_time": "09:45", "day_of_week": "TUESDAY", "room_number": "202",
						},
						{
							"id": "slot-1", "class_id": "cls-10", "class_name": "Grade 10", "section_name": "A",
							"subject_id": "sub-1", "subject_name": "Mathematics", "period_name": "Period 1",
							"period_number": 1, "start_time": "08:00", "end_time": "08:45", "day_of_week": "MONDAY", "room_number": "101",
						},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	app := newGatewayBackedApp(t, gw)
	status, body := getTeacherPage(t, app, "TEACHER", "/teacher/schedule", "en", false)
	if status != http.StatusOK {
		t.Fatalf("GET /teacher/schedule = %d, want 200", status)
	}
	monIdx := strings.Index(body, "Monday")
	tueIdx := strings.Index(body, "Tuesday")
	if monIdx == -1 || tueIdx == -1 || monIdx > tueIdx {
		t.Errorf("schedule weekdays out of order: Monday=%d Tuesday=%d", monIdx, tueIdx)
	}
	for _, want := range []string{"Mathematics", "Physics", "Grade 10 · A", "Grade 11 · B", "08:00 - 08:45", "09:00 - 09:45"} {
		if !strings.Contains(body, want) {
			t.Errorf("schedule missing %q", want)
		}
	}
}

// The dashboard and the schedule show a subject's Khmer name in km, the other name when a subject has
// none, and never the Khmer name in en.
func TestTeacherDashboardAndScheduleShowTheKhmerSubjectNameInKhmer(t *testing.T) {
	t.Parallel()
	period := func(id string, name string, nameKm string) map[string]any {
		return map[string]any{
			"slot_id": id, "id": id, "day_of_week": "MONDAY", "period_name": "Period 1", "period_number": 1,
			"start_time": "08:00", "end_time": "08:45", "class_id": "cls-1", "class_name": "Grade 10",
			"section_name": "A", "subject_id": id, "subject_name": name, "subject_name_km": nameKm,
		}
	}
	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/me":
			teacherAuthMeResponse(w)
		case "/api/v1/academic/teachers/me/dashboard":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{
				"date": "2026-12-14", "day_of_week": "MONDAY", "total_today_classes": 2,
				"current_period": period("s1", "Mathematics", "គណិតវិទ្យា"),
				"today_periods":  []map[string]any{period("s1", "Mathematics", "គណិតវិទ្យា"), period("s2", "Physics", "")},
			}})
		case "/api/v1/academic/timetable/teachers/me":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{
				"total_periods": 2,
				"slots":         []map[string]any{period("s1", "Mathematics", "គណិតវិទ្យា"), period("s2", "Physics", "")},
			}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	app := newGatewayBackedApp(t, gw)
	for _, path := range []string{"/teacher/", "/teacher/schedule"} {
		_, body := getTeacherPage(t, app, "TEACHER", path, "km", false)
		assertContains(t, body, "គណិតវិទ្យា", "Physics")
		assertNotContains(t, body, "Mathematics")
		_, body = getTeacherPage(t, app, "TEACHER", path, "en", false)
		assertContains(t, body, "Mathematics", "Physics")
		assertNotContains(t, body, "គណិតវិទ្យា")
	}
}

func TestTeacherPages_EmptyStatesEnAndKm(t *testing.T) {
	t.Parallel()

	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/me":
			teacherAuthMeResponse(w)
		case "/api/v1/academic/teachers/me/dashboard":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"teacher_name":           "Sarah Jenkins",
					"date":                   "2026-12-14",
					"day_of_week":            "MONDAY",
					"total_today_classes":    0,
					"pending_ungraded_count": 0,
					"today_periods":          []any{},
				},
			})
		case "/api/v1/academic/teachers/me/scope":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"classes": []any{}},
			})
		case "/api/v1/academic/timetable/teachers/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"total_periods": 0, "slots": []any{}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	app := newGatewayBackedApp(t, gw)
	tests := []struct {
		name     string
		path     string
		lang     string
		wantText string
	}{
		{"dashboard en", "/teacher/", "en", "No classes scheduled for today."},
		{"dashboard km", "/teacher/", "km", "មិនមានថ្នាក់រៀនត្រូវបង្រៀនថ្ងៃនេះទេ។"},
		{"classes en", "/teacher/classes", "en", "You have no classes assigned yet."},
		{"classes km", "/teacher/classes", "km", "អ្នកមិនទាន់មានថ្នាក់រៀនដែលត្រូវបានចាត់តាំងនៅឡើយទេ។"},
		{"schedule en", "/teacher/schedule", "en", "No teaching periods scheduled yet."},
		{"schedule km", "/teacher/schedule", "km", "មិនទាន់មានម៉ោងបង្រៀនក្នុងកាលវិភាគនៅឡើយទេ។"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status, body := getTeacherPage(t, app, "TEACHER", tc.path, tc.lang, false)
			if status != http.StatusOK {
				t.Fatalf("GET %s = %d, want 200", tc.path, status)
			}
			if !strings.Contains(body, `data-testid="list-empty"`) {
				t.Errorf("%s missing shared list-empty state", tc.name)
			}
			if !strings.Contains(body, tc.wantText) {
				t.Errorf("%s missing %q", tc.name, tc.wantText)
			}
		})
	}
}

func TestTeacherPages_BackendErrorsShowGenericMessageWithoutLeak(t *testing.T) {
	t.Parallel()

	for _, backendStatus := range []int{http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable} {
		sentinel := "pq: internal secret db host 10.20.30.40 failed"
		gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/api/v1/auth/me" {
				teacherAuthMeResponse(w)
				return
			}
			w.WriteHeader(backendStatus)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": sentinel})
		})
		app := newGatewayBackedApp(t, gw)

		for _, tc := range []struct {
			path string
			lang string
			want string
		}{
			{"/teacher/", "en", "Something went wrong"},
			{"/teacher/classes", "en", "Something went wrong"},
			{"/teacher/schedule", "en", "Something went wrong"},
			{"/teacher/", "km", "មានបញ្ហាកើតឡើង"},
		} {
			status, body := getTeacherPage(t, app, "TEACHER", tc.path, tc.lang, false)
			if status != http.StatusOK {
				t.Fatalf("GET %s (%d) = %d, want 200", tc.path, backendStatus, status)
			}
			if !strings.Contains(body, `data-testid="list-error"`) {
				t.Errorf("GET %s (%d) missing data-testid='list-error'", tc.path, backendStatus)
			}
			if !strings.Contains(body, tc.want) {
				t.Errorf("GET %s (%d) missing localized error %q", tc.path, backendStatus, tc.want)
			}
			if strings.Contains(body, sentinel) || strings.Contains(body, "10.20.30.40") {
				t.Errorf("GET %s (%d) leaked backend error text", tc.path, backendStatus)
			}
		}
	}
}

func TestTeacherPages_RoleGuardAndUnauthenticated(t *testing.T) {
	t.Parallel()

	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/auth/me" {
			teacherAuthMeResponse(w)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	app := newGatewayBackedApp(t, gw)

	for _, path := range []string{"/teacher/", "/teacher/classes", "/teacher/schedule"} {
		for _, role := range []string{"STUDENT", "PARENT", "SCHOOL_ADMIN"} {
			status, _ := getTeacherPage(t, app, role, path, "en", false)
			if status != http.StatusNotFound {
				t.Errorf("GET %s as %s = %d, want 404", path, role, status)
			}
		}
		status, _ := getTeacherPage(t, app, "", path, "en", false)
		if status != http.StatusFound && status != http.StatusSeeOther && status != http.StatusUnauthorized {
			t.Errorf("GET %s unauthenticated = %d, want redirect/401", path, status)
		}
	}
}
