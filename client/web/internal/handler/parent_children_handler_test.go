package handler_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

func TestParentChildren_DataReturned(t *testing.T) {
	gw := newFakeParentGateway()
	app := parentApp(t, gw)

	status, body := getAs(t, app, "parent", "/parent/children")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	assertContains(t, body,
		"Dara Sok", "ADM-7731", "Year Six", "Blue",
		"Vanna Chan", "ADM-7732", "Year Two", "Red",
		`alt="Dara Sok"`, ">VC<",
		`href="/parent/attendance?child=stu-2"`,
	)
	assertNotContains(t, body, parentMockFigures...)
	if n := strings.Count(body, `data-testid="child-card"`); n != 2 {
		t.Errorf("expected 2 child cards, got %d", n)
	}
	// The children page only lists children; it does not load attendance or invoices.
	if gw.callCount("/api/v1/parent/children/stu-1/attendance") != 0 || gw.callCount("/api/v1/parent/children/stu-1/invoices") != 0 {
		t.Errorf("children page must call only /parent/children")
	}
}

func TestParentChildren_ExtraBackendFieldsNotRendered(t *testing.T) {
	gw := newFakeParentGateway()
	gw.children = []domain.PortalStudent{{ID: "stu-9", FirstName: "Mealea", ClassName: "Year One"}}
	app := parentApp(t, gw)

	_, body := getAs(t, app, "parent", "/parent/children")
	assertContains(t, body, "Mealea", "Year One", ">M<")
	assertNotContains(t, body, "Student ID")
}

func TestParentChildren_NoChildren(t *testing.T) {
	gw := newFakeParentGateway()
	gw.children = []domain.PortalStudent{}
	app := parentApp(t, gw)

	_, body := getAs(t, app, "parent", "/parent/children")
	assertContains(t, body, `data-testid="list-empty"`, "No children linked to your account. Contact your school.")
	assertNotContains(t, body, `data-testid="child-card"`)

	_, kmBody := getAs(t, app, "parent", "/parent/children", "km")
	assertContains(t, kmBody, "មិនមានកូនភ្ជាប់ជាមួយគណនីរបស់អ្នកទេ")
}

func TestParentChildren_BackendError(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			gw := newFakeParentGateway()
			gw.fail["/api/v1/parent/children"] = status
			app := parentApp(t, gw)

			_, body := getAs(t, app, "parent", "/parent/children")
			assertContains(t, body, `data-testid="list-error"`, "Something went wrong")
			assertNotContains(t, body, rawPortalError, `data-testid="child-card"`)
			assertNotContains(t, body, parentMockFigures...)
		})
	}
}
