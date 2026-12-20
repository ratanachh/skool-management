package handler_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

func parentAttendanceAPIPath(studentID string) string {
	return "/api/v1/parent/children/" + studentID + "/attendance"
}

// parentAttendanceGateway returns the parent fake with day-by-day records for stu-1 (unordered on purpose).
func parentAttendanceGateway() *fakeParentGateway {
	gw := newFakeParentGateway()
	gw.attendance["stu-1"] = &domain.PortalAttendanceView{
		Stats: &domain.PortalAttendanceStats{StudentID: "stu-1", TotalDaysRecorded: 41, PresentDays: 37, AbsentDays: 2, LateDays: 1, ExcusedDays: 1, AttendancePercentage: 92.68},
		Records: []domain.PortalAttendanceRecord{
			{ID: "r1", Date: "2026-11-02", Status: "PRESENT"},
			{ID: "r2", Date: "2026-11-18", Status: "ABSENT", Remarks: "Fever reported by phone"},
			{ID: "r3", Date: "2026-11-10", Status: "LATE"},
			{ID: "r4", Date: "2026-11-05", Status: "EXCUSED", ExcuseReason: "Family wedding"},
		},
	}
	gw.attendance["stu-2"] = &domain.PortalAttendanceView{
		Stats:   &domain.PortalAttendanceStats{StudentID: "stu-2", TotalDaysRecorded: 1, PresentDays: 1, AttendancePercentage: 100},
		Records: []domain.PortalAttendanceRecord{{ID: "r9", Date: "2026-11-20", Status: "PRESENT", Remarks: "Early arrival"}},
	}
	return gw
}

// parentAttendanceAuthRecorder wraps a fake gateway and records the Authorization headers it receives.
type parentAttendanceAuthRecorder struct {
	next http.Handler
	mu   sync.Mutex
	auth []string
}

func (a *parentAttendanceAuthRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The school lookup is public: it carries no token.
	if r.URL.Path != "/api/v1/tenants/public/lookup" {
		a.mu.Lock()
		a.auth = append(a.auth, r.Header.Get("Authorization"))
		a.mu.Unlock()
	}
	a.next.ServeHTTP(w, r)
}

func TestParentAttendance_DataReturned(t *testing.T) {
	gw := parentAttendanceGateway()
	rec := &parentAttendanceAuthRecorder{next: gw}
	app := parentApp(t, rec)

	status, body := getAs(t, app, "parent", "/parent/attendance")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	assertContains(t, body,
		// selector: both children, first child selected by default
		`data-testid="child-selector"`,
		`href="/parent/attendance?child=stu-1" aria-current="page"`,
		`href="/parent/attendance?child=stu-2"`,
		`<option value="stu-2">Vanna Chan</option>`,
		// counts from the API stats
		">37<", ">2<", ">1<", "Present", "Absent", "Late", "Excused",
		// records: dates, localized day names, remarks (excuse reason as fallback)
		"2026-11-18", "Wednesday", "Fever reported by phone", "Family wedding", "2026-11-02", "Monday",
		// status badge colours per ui-spec
		"bg-rose-500/10", "bg-amber-500/10", "bg-blue-500/10", "bg-emerald-500/10",
	)
	assertNotContains(t, body, parentMockFigures...)
	assertNotContains(t, body, "Doctor Appointment", "08:24 AM", "Submit Absence Excuse", "Early arrival")

	if n := strings.Count(body, `data-testid="attendance-row"`); n != 4 {
		t.Errorf("expected 4 attendance rows, got %d", n)
	}
	// newest first
	order := []string{"2026-11-18", "2026-11-10", "2026-11-05", "2026-11-02"}
	last := -1
	for _, d := range order {
		i := strings.Index(body, d)
		if i <= last {
			t.Errorf("records not newest first: %s at %d after %d", d, i, last)
		}
		last = i
	}
	if gw.callCount(parentAttendanceAPIPath("stu-1")) != 1 || gw.callCount(parentAttendanceAPIPath("stu-2")) != 0 {
		t.Errorf("expected exactly one attendance call, for the selected child")
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	for _, h := range rec.auth {
		if !strings.HasPrefix(h, "Bearer ") || len(h) <= len("Bearer ") {
			t.Errorf("gateway call without the session bearer token: %q", h)
		}
	}
}

func TestParentAttendance_SelectChild(t *testing.T) {
	gw := parentAttendanceGateway()
	app := parentApp(t, gw)

	status, body := getAs(t, app, "parent", "/parent/attendance?child=stu-2")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	assertContains(t, body,
		`href="/parent/attendance?child=stu-2" aria-current="page"`,
		`<option value="stu-2" selected>Vanna Chan</option>`,
		"2026-11-20", "Friday", "Early arrival",
	)
	assertNotContains(t, body, "Fever reported by phone", "Family wedding", `href="/parent/attendance?child=stu-1" aria-current`)
	if gw.callCount(parentAttendanceAPIPath("stu-1")) != 0 || gw.callCount(parentAttendanceAPIPath("stu-2")) != 1 {
		t.Errorf("expected only the selected child's attendance to be fetched")
	}
}

func TestParentAttendance_SingleChildHasNoSelector(t *testing.T) {
	gw := parentAttendanceGateway()
	gw.children = gw.children[:1]
	app := parentApp(t, gw)

	status, body := getAs(t, app, "parent", "/parent/attendance")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	assertContains(t, body, "Dara Sok", "Fever reported by phone")
	assertNotContains(t, body, `data-testid="child-selector"`)
}

func TestParentAttendance_CountsFromRecordsWithoutStats(t *testing.T) {
	gw := parentAttendanceGateway()
	gw.attendance["stu-1"].Stats = nil
	app := parentApp(t, gw)

	_, body := getAs(t, app, "parent", "/parent/attendance")
	// 4 records: one of each status, so every count is 1 and the excused card shows.
	if n := strings.Count(body, ">1<"); n < 4 {
		t.Errorf("expected four counts of 1 derived from the records, got %d", n)
	}
	assertContains(t, body, "Excused")
}

func TestParentAttendance_ForeignChild(t *testing.T) {
	t.Run("child not in the parent's list is never requested", func(t *testing.T) {
		gw := parentAttendanceGateway()
		app := parentApp(t, gw)

		status, body := getAs(t, app, "parent", "/parent/attendance?child=stu-999")
		if status != http.StatusNotFound {
			t.Fatalf("expected 404, got %d", status)
		}
		assertContains(t, body, "Page Not Found")
		assertNotContains(t, body, "Fever reported by phone", "Early arrival", ">37<")
		if n := gw.callCount(parentAttendanceAPIPath("stu-999")); n != 0 {
			t.Errorf("foreign child attendance must not be requested, got %d calls", n)
		}
	})

	for _, code := range []int{http.StatusForbidden, http.StatusNotFound} {
		t.Run(http.StatusText(code)+" from gateway", func(t *testing.T) {
			gw := parentAttendanceGateway()
			gw.fail[parentAttendanceAPIPath("stu-2")] = code
			app := parentApp(t, gw)

			status, body := getAs(t, app, "parent", "/parent/attendance?child=stu-2")
			if status != http.StatusNotFound {
				t.Fatalf("expected 404 not-found page, got %d", status)
			}
			assertContains(t, body, "Page Not Found")
			assertNotContains(t, body, rawPortalError, "Early arrival", "Fever reported by phone", "Vanna Chan")
		})
	}
}

func TestParentAttendance_Empty(t *testing.T) {
	t.Run("no records", func(t *testing.T) {
		gw := newFakeParentGateway()
		gw.attendance["stu-1"] = &domain.PortalAttendanceView{Stats: &domain.PortalAttendanceStats{StudentID: "stu-1"}}
		app := parentApp(t, gw)

		status, body := getAs(t, app, "parent", "/parent/attendance")
		if status != http.StatusOK {
			t.Fatalf("expected 200, got %d", status)
		}
		assertContains(t, body, "No attendance recorded yet", `data-testid="child-selector"`)
		assertNotContains(t, body, `data-testid="attendance-counts"`, `data-testid="attendance-records"`)
	})

	t.Run("no children", func(t *testing.T) {
		gw := newFakeParentGateway()
		gw.children = []domain.PortalStudent{}
		app := parentApp(t, gw)

		status, body := getAs(t, app, "parent", "/parent/attendance")
		if status != http.StatusOK {
			t.Fatalf("expected 200, got %d", status)
		}
		assertContains(t, body, "No children linked to your account.")
		assertNotContains(t, body, `data-testid="child-selector"`, "No attendance recorded yet")
	})

	t.Run("khmer", func(t *testing.T) {
		gw := newFakeParentGateway()
		gw.attendance["stu-1"] = &domain.PortalAttendanceView{Stats: &domain.PortalAttendanceStats{StudentID: "stu-1"}}
		app := parentApp(t, gw)

		_, body := getAs(t, app, "parent", "/parent/attendance", "km")
		assertContains(t, body, "មិនទាន់មានការកត់ត្រាវត្តមាននៅឡើយទេ")
	})
}

func TestParentAttendance_BackendError(t *testing.T) {
	for _, code := range []int{http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable} {
		t.Run("children list "+http.StatusText(code), func(t *testing.T) {
			gw := parentAttendanceGateway()
			gw.fail["/api/v1/parent/children"] = code
			app := parentApp(t, gw)

			status, body := getAs(t, app, "parent", "/parent/attendance")
			if status != http.StatusOK {
				t.Fatalf("expected 200 with error state, got %d", status)
			}
			assertContains(t, body, "Retry", `href="/parent/attendance"`)
			assertNotContains(t, body, rawPortalError, "connection refused", "Fever reported by phone")
		})
		t.Run("attendance "+http.StatusText(code), func(t *testing.T) {
			gw := parentAttendanceGateway()
			gw.fail[parentAttendanceAPIPath("stu-2")] = code
			app := parentApp(t, gw)

			status, body := getAs(t, app, "parent", "/parent/attendance?child=stu-2")
			if status != http.StatusOK {
				t.Fatalf("expected 200 with error state, got %d", status)
			}
			// the selector still lets the parent switch child; the retry keeps the selection
			assertContains(t, body, "Retry", `href="/parent/attendance?child=stu-2"`, `data-testid="child-selector"`)
			assertNotContains(t, body, rawPortalError, "connection refused", "No attendance recorded yet", `data-testid="attendance-counts"`)
		})
	}
}

func TestParentAttendance_OtherRolesForbidden(t *testing.T) {
	for _, role := range []string{"teacher", "student", "admin", "school_admin", "superadmin"} {
		t.Run(role, func(t *testing.T) {
			gw := parentAttendanceGateway()
			app := parentApp(t, gw)

			status, body := getAs(t, app, role, "/parent/attendance?child=stu-1")
			if status == http.StatusOK {
				t.Fatalf("role %s must not get the parent attendance page", role)
			}
			assertNotContains(t, body, "Fever reported by phone", ">37<")
			if n := gw.callCount(parentAttendanceAPIPath("stu-1")); n != 0 {
				t.Errorf("role %s triggered %d attendance calls", role, n)
			}
		})
	}
}

func TestParentAttendance_Unauthenticated(t *testing.T) {
	gw := parentAttendanceGateway()
	app := parentApp(t, gw)

	req := httptest.NewRequest(http.MethodGet, "/parent/attendance", nil)
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("unauthenticated request must not return 200 OK")
	}
	if n := gw.callCount(parentAttendanceAPIPath("stu-1")); n != 0 {
		t.Errorf("unauthenticated request triggered %d gateway calls", n)
	}
}

func TestParentAttendance_ZeroExcusedHidesCard(t *testing.T) {
	gw := parentAttendanceGateway()
	app := parentApp(t, gw)

	status, body := getAs(t, app, "parent", "/parent/attendance?child=stu-2")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	assertContains(t, body, `sm:grid-cols-3`)
	assertNotContains(t, body, `sm:grid-cols-2 lg:grid-cols-4`, "Excused")
}

func TestParentAttendance_UnknownStatusAndExcuseFallback(t *testing.T) {
	gw := newFakeParentGateway()
	gw.attendance["stu-1"] = &domain.PortalAttendanceView{
		Records: []domain.PortalAttendanceRecord{
			{ID: "r1", Date: "2026-11-01", Status: "UNRECORDED", ExcuseReason: "Severe flooding"},
		},
	}
	app := parentApp(t, gw)

	status, body := getAs(t, app, "parent", "/parent/attendance")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	assertContains(t, body, "Other", "Severe flooding")
}

// sectionAfter returns the markup from marker up to the next closing tag end, for checking one block.
func sectionAfter(t *testing.T, body string, marker string, end string) string {
	t.Helper()
	start := strings.Index(body, marker)
	if start < 0 {
		t.Fatalf("missing %s", marker)
	}
	rest := body[start:]
	if stop := strings.Index(rest, end); stop >= 0 {
		return rest[:stop]
	}
	return rest
}

// On a phone the records are stacked cards with the same data and order as the desktop table
// (S-PA-ATT-PHONE), so the page never scrolls sideways.
func TestParentAttendance_PhoneCardsShowTheSameRecordsAsTheTable(t *testing.T) {
	app := parentApp(t, parentAttendanceGateway())

	status, body := getAs(t, app, "parent", "/parent/attendance")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	cards := sectionAfter(t, body, `data-testid="attendance-cards"`, `</ul>`)
	if !strings.Contains(body, `class="md:hidden space-y-3" data-testid="attendance-cards"`) {
		t.Errorf("cards must show only below md")
	}
	if !strings.Contains(body, `class="hidden md:block`) {
		t.Errorf("the table must show only from md up")
	}
	if cardCount, rowCount := strings.Count(cards, `data-testid="attendance-card"`), strings.Count(body, `data-testid="attendance-row"`); cardCount != rowCount || cardCount != 4 {
		t.Errorf("expected 4 cards matching 4 table rows, got %d cards and %d rows", cardCount, rowCount)
	}
	assertContains(t, cards, "Wednesday", "Fever reported by phone", "Family wedding", "bg-rose-500/10", "bg-emerald-500/10")
	last := -1
	for _, date := range []string{"2026-11-18", "2026-11-10", "2026-11-05", "2026-11-02"} {
		i := strings.Index(cards, date)
		if i <= last {
			t.Fatalf("cards are not in table order at %s", date)
		}
		last = i
	}
}

// The phone child selector and its button are 44 px tap targets (ui-spec I2-1.1).
func TestParentAttendance_PhoneChildSelectorIsATouchTarget(t *testing.T) {
	app := parentApp(t, parentAttendanceGateway())

	_, body := getAs(t, app, "parent", "/parent/attendance")
	selector := sectionAfter(t, body, `data-testid="child-selector"`, `</nav>`)
	if n := strings.Count(selector, "min-h-11"); n != 4 {
		t.Errorf("expected the two chips, the select and the button to be 44px high, got %d", n)
	}
	if !strings.Contains(selector, "text-base text-white") {
		t.Errorf("the select needs a 16px font so iOS does not zoom")
	}
}
