package handler_test

import (
	"net/http"
	"strings"
	"testing"
)

// TestQA_AdminOnboarding_StepDataBackendError_500 verifies W4 and W5:
// on 500 backend error when loading tenant on GET, a localized generic error
// is rendered and no raw Go error text leaks into the response body.
func TestQA_AdminOnboarding_StepDataBackendError_500(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.failMethod = http.MethodGet
	gw.failPath = "/api/v1/tenants/me"
	gw.failStatus = http.StatusInternalServerError
	gw.failMessage = "database connection failure 500"

	app := setupOnboardingTestApp(t, gw)

	resp, body := doOnboardingRequest(t, app, http.MethodGet, "/admin/onboarding", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	// Should show localized retry error message from onboarding.stepDataFailed
	if !strings.Contains(body, "Failed to load step data") {
		t.Errorf("expected localized error message 'Failed to load step data' in body, got: %s", body)
	}

	// Raw backend error string must NOT leak to client
	if strings.Contains(body, "database connection failure") {
		t.Errorf("raw backend error text leaked into response body: %s", body)
	}
}

// TestQA_AdminOnboarding_StepDataBackendError_502 verifies W4 and W5:
// on 502 Bad Gateway when loading step data on GET, a localized generic error
// is rendered and no upstream error text leaks.
func TestQA_AdminOnboarding_StepDataBackendError_502(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.schoolStep = 2 // Step 2 completed, opening step 3
	gw.failMethod = http.MethodGet
	gw.failPath = "/api/v1/academic/classes"
	gw.failStatus = http.StatusBadGateway
	gw.failMessage = "upstream gateway unavailable 502"

	app := setupOnboardingTestApp(t, gw)

	resp, body := doOnboardingRequest(t, app, http.MethodGet, "/admin/onboarding?step=3", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	if !strings.Contains(body, "Failed to load step data") {
		t.Errorf("expected localized error message 'Failed to load step data' in body, got: %s", body)
	}

	if strings.Contains(body, "upstream gateway unavailable") {
		t.Errorf("raw backend error text leaked into response body: %s", body)
	}
}

// TestQA_AdminOnboarding_Step3_EmptyClasses verifies W4 and W10:
// When opening step 3 and no classes exist yet, the shared localized empty state is rendered.
func TestQA_AdminOnboarding_Step3_EmptyClasses(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.schoolStep = 2
	gw.classes = nil // empty classes list

	app := setupOnboardingTestApp(t, gw)

	resp, body := doOnboardingRequest(t, app, http.MethodGet, "/admin/onboarding?step=3", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	// Localized empty state for classes
	if !strings.Contains(body, "No classes added yet") {
		t.Errorf("expected localized empty state 'No classes added yet', got: %s", body)
	}
}

// TestQA_AdminOnboarding_TenantIsolation verifies tenant isolation:
// School admin requests are strictly scoped to the authenticated school tenant.
func TestQA_AdminOnboarding_TenantIsolation(t *testing.T) {
	gw := newOnboardingFakeGateway()
	gw.schoolStep = 0
	app := setupOnboardingTestApp(t, gw)

	resp, body := doOnboardingRequest(t, app, http.MethodGet, "/admin/onboarding", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	// Must load authenticated school's data
	if !strings.Contains(body, "Riverside Academy") {
		t.Errorf("expected body to contain school name 'Riverside Academy'")
	}

	// Gateway call must be to /api/v1/tenants/me
	if !gw.hasCall("GET /api/v1/tenants/me") {
		t.Errorf("expected call to GET /api/v1/tenants/me for tenant scoping")
	}
}
