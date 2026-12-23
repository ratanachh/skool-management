package infrastructure_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/infrastructure"
	"github.com/ratanachh/skool-management/internal/tenant/service"
	"github.com/ratanachh/skool-management/pkg/billingclient"
	"github.com/ratanachh/skool-management/pkg/internalhttp"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

// New schools see billing-service's plans: the limits come from its internal route, a plan it
// doesn't have or no longer offers is the tenant's unknown plan, and a billing-service that fails or
// can't be reached is a different error (the tenant service then gives the default quota).
func TestBillingPlanLimits_ReadsBillingServicePlans(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		status    int
		body      string
		down      bool
		want      *service.PlanLimits
		wantErr   error
		wantOther bool
	}{
		{name: "a plan billing-service offers", status: http.StatusOK,
			body: `{"success":true,"data":{"max_students":450,"max_teachers":30,"max_storage_mb":2048}}`,
			want: &service.PlanLimits{MaxStudents: 450, MaxTeachers: 30, MaxStorageMB: 2048}},
		{name: "a plan billing-service doesn't have or retired", status: http.StatusNotFound,
			body: `{"success":false,"error":"subscription plan not found"}`, wantErr: domain.ErrUnknownPlan},
		{name: "billing-service failing", status: http.StatusInternalServerError,
			body: `{"success":false,"error":"Something went wrong"}`, wantOther: true},
		{name: "billing-service refusing tenant-service's key", status: http.StatusForbidden,
			body: `{"success":false,"error":"This service may not use this route"}`, wantOther: true},
		{name: "billing-service down", down: true, wantOther: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var askedFor string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				askedFor = r.URL.Path
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			if tt.down {
				srv.Close()
			} else {
				defer srv.Close()
			}
			client := billingclient.NewClient(srv.URL, servicetokentest.ServiceSigner("tenant-service"),
				internalhttp.WithTimeouts(5*time.Second, 10*time.Second), internalhttp.WithRetryDelays())
			plans := infrastructure.NewBillingPlanLimits(client)

			got, err := plans.PlanLimits(context.Background(), "school-new", "plan-custom-monthly")
			switch {
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
			case tt.wantOther:
				if err == nil || errors.Is(err, domain.ErrUnknownPlan) {
					t.Fatalf("err = %v, want a failure that is not an unknown plan", err)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
				if *got != *tt.want {
					t.Errorf("limits = %+v, want %+v", *got, *tt.want)
				}
				if askedFor != "/api/v1/internal/plans/plan-custom-monthly/limits" {
					t.Errorf("asked %s", askedFor)
				}
			}
		})
	}
}
