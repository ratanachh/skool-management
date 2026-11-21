package tenantclient_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/circuitbreaker"
	"github.com/ratanachh/skool-management/pkg/internalhttp"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
)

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
			verifier := servicetokentest.ServiceVerifier("tenant-service", "auth-service")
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

			got, err := tenantclient.NewClient(srv.URL, servicetokentest.ServiceSigner("auth-service")).GetPolicies(context.Background(), "t-1")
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
	if _, err := tenantclient.NewClient(srv.URL, servicetokentest.ServiceSigner("auth-service")).GetPolicies(context.Background(), "t-1"); err == nil {
		t.Fatal("expected an error")
	}
}

func TestGetPolicies_RetriesThenFailsFast(t *testing.T) {
	t.Run("a brief failure doesn't block a login", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if calls.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"data":{"require_staff_2fa":true}}`))
		}))
		defer srv.Close()

		got, err := tenantclient.NewClient(srv.URL, servicetokentest.ServiceSigner("auth-service")).GetPolicies(context.Background(), "t-1")
		if err != nil || !got.RequireStaff2FA {
			t.Fatalf("got %+v, err = %v", got, err)
		}
	})
	t.Run("an outage stops being called", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		client := tenantclient.NewClient(srv.URL, servicetokentest.ServiceSigner("auth-service"), internalhttp.WithRetryDelays(), internalhttp.WithBreakerSettings(circuitbreaker.Settings{FailureThreshold: 2, OpenTimeout: time.Hour}))
		for range 5 {
			if _, err := client.GetPolicies(context.Background(), "t-1"); !errors.Is(err, internalhttp.ErrUnavailable) {
				t.Fatalf("err = %v, want it unavailable so a policy is never read as not required", err)
			}
		}
		if calls.Load() != 2 {
			t.Errorf("calls = %d, want 2", calls.Load())
		}
	})
}

// Policies are read during sign-in, so tenant-service stalling must not outlast the old 5s limit.
func TestGetPolicies_StallStaysWithinTheLoginBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("waits out the real timeouts")
	}
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	start := time.Now()
	_, err := tenantclient.NewClient(srv.URL, servicetokentest.ServiceSigner("auth-service")).GetPolicies(context.Background(), "t-1")
	if !errors.Is(err, internalhttp.ErrUnavailable) {
		t.Errorf("err = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 6*time.Second {
		t.Errorf("took %s, want at most about 5s", elapsed)
	}
}
