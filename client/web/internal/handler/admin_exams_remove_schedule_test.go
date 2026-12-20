package handler_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

const removeSc1 = "/admin/exams/ex-mid/schedules/sc-1/remove"

func TestExamDetailOffersNamedRemoveButtonPerSubject(t *testing.T) {
	gateway := newFakeExamGateway()
	app := payrollApp(t, gateway)

	_, body := examRequest(t, app, "school_admin", http.MethodGet, "/admin/exams/ex-mid", nil, false)
	assertContains(t, body,
		`hx-post="`+removeSc1+`"`,
		`hx-post="/admin/exams/ex-mid/schedules/sc-2/remove"`,
		`aria-label="Remove Mathematics for Grade 7"`,
		`hx-confirm="Remove Mathematics for Grade 7 from this exam?"`,
		`min-h-[44px] min-w-[44px]`)
}

func TestExamDetailPublishedHasNoRemoveButton(t *testing.T) {
	gateway := newFakeExamGateway()
	app := payrollApp(t, gateway)

	_, body := examRequest(t, app, "school_admin", http.MethodGet, "/admin/exams/ex-pub", nil, false)
	assertNotContains(t, body, `data-testid="schedule-remove"`, "/schedules/sc-3/remove")

	resp, _ := examRequest(t, app, "school_admin", http.MethodPost, "/admin/exams/ex-pub/schedules/sc-3/remove", url.Values{"form_token": {"stale"}}, true)
	if resp.StatusCode != http.StatusOK || gateway.count("DELETE /api/v1/exams/ex-pub/schedules/sc-3") != 0 {
		t.Errorf("published exam got a schedule delete (status %d)", resp.StatusCode)
	}
}

func TestExamRemoveScheduleRemovesTheRowAndSaysSo(t *testing.T) {
	for _, tc := range []struct {
		name string
		htmx bool
	}{{"htmx swaps the card", true}, {"plain post redirects to the exam", false}} {
		t.Run(tc.name, func(t *testing.T) {
			gateway := newFakeExamGateway()
			app := payrollApp(t, gateway)
			token := examFormToken(t, app, "/admin/exams/ex-mid", removeSc1)

			resp, body := examRequest(t, app, "school_admin", http.MethodPost, removeSc1, url.Values{"form_token": {token}}, tc.htmx)
			if gateway.count("DELETE /api/v1/exams/ex-mid/schedules/sc-1") != 1 {
				t.Fatal("the exam API got no delete")
			}
			if !tc.htmx {
				if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/exams/ex-mid" {
					t.Errorf("status %d location %q, want 303 to the exam", resp.StatusCode, resp.Header.Get("Location"))
				}
				return
			}
			assertContains(t, body, `id="exam-subjects-card"`, "Subject removed", `id="exam-schedule-sc-2"`)
			assertNotContains(t, body, `id="exam-schedule-sc-1"`)
		})
	}
}

func TestExamRemoveScheduleWithMarksKeepsTheRowAndSaysWhy(t *testing.T) {
	gateway := newFakeExamGateway()
	gateway.overrides["DELETE /api/v1/exams/ex-mid/schedules/sc-1"] = examFail(http.StatusConflict, "marks have been entered for this subject, so it cannot be removed")
	app := payrollApp(t, gateway)
	token := examFormToken(t, app, "/admin/exams/ex-mid", removeSc1)

	_, body := examRequest(t, app, "school_admin", http.MethodPost, removeSc1, url.Values{"form_token": {token}}, true)
	assertContains(t, body, "Marks have been entered for this subject, so it can&#39;t be removed.", `id="exam-schedule-sc-1"`)
	assertNotContains(t, body, "Subject removed")
}

func TestExamRemoveScheduleKhmerMessages(t *testing.T) {
	gateway := newFakeExamGateway()
	app := payrollApp(t, gateway)

	_, body := examRequestLang(t, app, "km", "/admin/exams/ex-mid")
	assertContains(t, body, `aria-label="ដក Mathematics សម្រាប់ Grade 7"`)
}

func TestExamRemoveScheduleRefusesAStaleToken(t *testing.T) {
	gateway := newFakeExamGateway()
	app := payrollApp(t, gateway)
	token := examFormToken(t, app, "/admin/exams/ex-mid", removeSc1)

	for i, want := range []int{1, 1} {
		_, body := examRequest(t, app, "school_admin", http.MethodPost, removeSc1, url.Values{"form_token": {token}}, true)
		if got := gateway.count("DELETE /api/v1/exams/ex-mid/schedules/sc-1"); got != want {
			t.Fatalf("post %d: %d deletes, want %d", i+1, got, want)
		}
		if i == 1 && !strings.Contains(body, `role="alert"`) {
			t.Error("a reused token shows no error")
		}
	}
}

func TestExamRemoveScheduleHidesInternalErrors(t *testing.T) {
	gateway := newFakeExamGateway()
	gateway.overrides["DELETE /api/v1/exams/ex-mid/schedules/sc-1"] = examFail(http.StatusInternalServerError, "pq: connection refused")
	app := payrollApp(t, gateway)
	token := examFormToken(t, app, "/admin/exams/ex-mid", removeSc1)

	_, body := examRequest(t, app, "school_admin", http.MethodPost, removeSc1, url.Values{"form_token": {token}}, true)
	assertNotContains(t, body, "pq: connection refused", "Subject removed")
	assertContains(t, body, `role="alert"`)
}
