package handler_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// TestExamWritesAreNotFoundForEveryNonAdminRole checks every exam setup write of the web client, not
// only the schedule form: a teacher, parent or student posting to any of them gets the not-found page
// and the exam API sees no call at all (ui-spec S-AD-EXAMS, CTO F-5).
func TestExamWritesAreNotFoundForEveryNonAdminRole(t *testing.T) {
	writes := []struct {
		path string
		form url.Values
	}{
		{"/admin/exams", url.Values{"name": {"Mid"}, "exam_type": {"MID_TERM"}, "academic_year_id": {"yr-1"}, "start_date": {"2026-12-01"}, "end_date": {"2026-12-05"}}},
		{"/admin/exams/ex-mid", url.Values{"name": {"Renamed"}, "exam_type": {"FINAL"}, "academic_year_id": {"yr-1"}, "start_date": {"2026-12-01"}, "end_date": {"2026-12-05"}}},
		{"/admin/exams/ex-mid/schedules", url.Values{"class_id": {"cls-7"}, "subject_id": {"sub-kh"}, "exam_date": {"2026-12-03"}, "max_marks": {"50"}}},
		{"/admin/exams/ex-mid/grading-scale", url.Values{"grading_scale_id": {"gs-1"}}},
		{"/admin/exams/ex-mid/grading-scale/standard", url.Values{}},
		{"/admin/exams/ex-mid/schedules/sc-1/remove", url.Values{}},
	}
	for _, role := range []string{"teacher", "parent", "student"} {
		for _, w := range writes {
			for _, htmx := range []bool{false, true} {
				name := role + " " + w.path
				if htmx {
					name += " (htmx)"
				}
				t.Run(name, func(t *testing.T) {
					gateway := newFakeExamGateway()
					app := payrollApp(t, gateway)
					resp, body := examRequest(t, app, role, http.MethodPost, w.path, w.form, htmx)
					if resp.StatusCode != http.StatusNotFound {
						t.Errorf("status = %d, want 404", resp.StatusCode)
					}
					assertNotContains(t, body, "Mid-term 2026")
					gateway.mu.Lock()
					var examCalls []string
					for _, call := range gateway.calls {
						if strings.Contains(call, "/api/v1/exams") {
							examCalls = append(examCalls, call)
						}
					}
					gateway.mu.Unlock()
					if len(examCalls) != 0 {
						t.Errorf("a %s reached the exam API: %v", role, examCalls)
					}
				})
			}
		}
	}
}
