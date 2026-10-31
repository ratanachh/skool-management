package tenantclient_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
)

const testSecret = "tenantclient-test-secret-0123456789"

func TestGetPolicies(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		want    tenantclient.Policies
		wantErr bool
	}{
		{name: "reads the policies", status: 200, body: `{"success":true,"data":{"require_staff_2fa":true,"parent_self_registration":true}}`, want: tenantclient.Policies{RequireStaff2FA: true, ParentSelfRegistration: true}},
		{name: "a server error isn't read as no policy", status: 500, body: `{}`, wantErr: true},
		{name: "a rejected token isn't read as no policy", status: 401, body: `{}`, wantErr: true},
		{name: "a malformed answer isn't read as no policy", status: 200, body: `not json`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			verifier := servicetoken.NewVerifier(testSecret, "tenant-service")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/internal/tenant/policies" {
					t.Errorf("path = %s", r.URL.Path)
				}
				claims, err := verifier.Verify(r.Header.Get(servicetoken.Header))
				if err != nil || claims.TenantID != "t-1" {
					t.Errorf("service token: claims = %+v, err = %v", claims, err)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			got, err := tenantclient.NewClient(srv.URL, servicetoken.NewSigner(testSecret, "auth-service")).GetPolicies(context.Background(), "t-1")
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got %+v", got)
				}
				return
			}
			if err != nil || *got != tt.want {
				t.Fatalf("got %+v, err = %v, want %+v", got, err, tt.want)
			}
		})
	}
}

func TestGetPolicies_UnreachableIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	if _, err := tenantclient.NewClient(srv.URL, servicetoken.NewSigner(testSecret, "auth-service")).GetPolicies(context.Background(), "t-1"); err == nil {
		t.Fatal("expected an error")
	}
}
