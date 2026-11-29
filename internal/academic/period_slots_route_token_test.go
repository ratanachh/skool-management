package academic_test

import (
	"net/http/httptest"
	"testing"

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
