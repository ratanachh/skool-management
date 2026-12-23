package billingclient_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/billingclient"
	"github.com/ratanachh/skool-management/pkg/internalhttp"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

// generousTimeouts replaces the production deadlines in tests whose server answers at once: under a
// full -race run a local round trip can take seconds to be scheduled.
var generousTimeouts = internalhttp.WithTimeouts(30*time.Second, 60*time.Second)

// The client sends tenant-service's token for billing-service and the school, asks for the plan's
// limits at an escaped path, and reads the answer; a 404 is ErrUnknownPlan and every other failure
// is a different error.
func TestPlanLimits(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		planID   string
		status   int
		body     string
		wantPath string
		want     *billingclient.PlanLimits
		wantErr  error
		anyErr   bool
	}{
		{name: "limits of a plan", planID: "plan-starter-monthly", status: 200,
			body:     `{"success":true,"data":{"max_students":300,"max_teachers":25,"max_storage_mb":25600}}`,
			wantPath: "/api/v1/internal/plans/plan-starter-monthly/limits",
			want:     &billingclient.PlanLimits{MaxStudents: 300, MaxTeachers: 25, MaxStorageMB: 25600}},
		{name: "unlimited plan", planID: "plan-enterprise-monthly", status: 200,
			body:     `{"success":true,"data":{"max_students":0,"max_teachers":0,"max_storage_mb":0}}`,
			wantPath: "/api/v1/internal/plans/plan-enterprise-monthly/limits",
			want:     &billingclient.PlanLimits{}},
		{name: "unknown or inactive plan", planID: "plan-gone", status: 404,
			body: `{"success":false,"error":"subscription plan not found"}`, wantPath: "/api/v1/internal/plans/plan-gone/limits", wantErr: billingclient.ErrUnknownPlan},
		{name: "an ID cannot leave the route", planID: "../../students", status: 404,
			body: `{"success":false,"error":"subscription plan not found"}`, wantPath: "/api/v1/internal/plans/..%2F..%2Fstudents/limits", wantErr: billingclient.ErrUnknownPlan},
		{name: "refused caller is not an unknown plan", planID: "plan-x", status: 403,
			body: `{"success":false,"error":"This service may not use this route"}`, wantPath: "/api/v1/internal/plans/plan-x/limits", anyErr: true},
		{name: "server failure is unavailable", planID: "plan-x", status: 500,
			body: `{"success":false,"error":"Something went wrong"}`, wantPath: "/api/v1/internal/plans/plan-x/limits", wantErr: internalhttp.ErrUnavailable},
		{name: "an answer that says it failed", planID: "plan-x", status: 200,
			body: `{"success":false,"error":"no"}`, wantPath: "/api/v1/internal/plans/plan-x/limits", anyErr: true},
	}
	verifier := servicetokentest.ServiceVerifier("billing-service", "tenant-service")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.EscapedPath() != tt.wantPath {
					t.Errorf("path = %s, want %s", r.URL.EscapedPath(), tt.wantPath)
				}
				claims, err := verifier.Verify(r.Header.Get(servicetoken.Header))
				if err != nil || claims.Subject != "tenant-service" || claims.TenantID != "school-a" {
					t.Errorf("token: claims = %+v, err = %v", claims, err)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()
			client := billingclient.NewClient(srv.URL, servicetokentest.ServiceSigner("tenant-service"), generousTimeouts, internalhttp.WithRetryDelays())

			got, err := client.PlanLimits(context.Background(), "school-a", tt.planID)
			switch {
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("error = %v, want %v", err, tt.wantErr)
				}
			case tt.anyErr:
				if err == nil || errors.Is(err, billingclient.ErrUnknownPlan) {
					t.Fatalf("error = %v, want an error other than ErrUnknownPlan", err)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
				if *got != *tt.want {
					t.Errorf("limits = %+v, want %+v", *got, *tt.want)
				}
			}
		})
	}
}

// No plan ID is an unknown plan without a call; a billing-service that can't be reached is
// unavailable, never an unknown plan; and an unconfigured key fails without a call.
func TestPlanLimits_FailsWithoutACall(t *testing.T) {
	t.Parallel()
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer srv.Close()

	if _, err := billingclient.NewClient(srv.URL, servicetokentest.ServiceSigner("tenant-service"), generousTimeouts).PlanLimits(context.Background(), "school-a", ""); !errors.Is(err, billingclient.ErrUnknownPlan) {
		t.Errorf("empty plan ID: error = %v, want ErrUnknownPlan", err)
	}
	if _, err := billingclient.NewClient(srv.URL, nil, generousTimeouts).PlanLimits(context.Background(), "school-a", "plan-x"); err == nil || errors.Is(err, billingclient.ErrUnknownPlan) {
		t.Errorf("no signing key: error = %v, want a failure that is not ErrUnknownPlan", err)
	}
	if hits != 0 {
		t.Errorf("billing-service was called %d times", hits)
	}

	down := billingclient.NewClient("http://127.0.0.1:1", servicetokentest.ServiceSigner("tenant-service"), generousTimeouts, internalhttp.WithRetryDelays())
	if _, err := down.PlanLimits(context.Background(), "school-a", "plan-x"); !errors.Is(err, internalhttp.ErrUnavailable) {
		t.Errorf("billing-service down: error = %v, want ErrUnavailable", err)
	}
}
