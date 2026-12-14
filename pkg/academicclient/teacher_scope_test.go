package academicclient_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

func TestTeacherScope(t *testing.T) {
	t.Parallel()
	const okBody = `{"success":true,"data":{"staff_id":"stf-1","grants":[{"class_id":"c1","section_id":"","subject_id":"m1","source":"mapping"}],"class_wide":[{"class_id":"c1","subject_id":"m1"}]}}`
	tests := []struct {
		name       string
		status     int
		body       string
		wantErr    bool
		wantUnavai bool
		wantStaff  string
	}{
		{name: "grants decoded", status: http.StatusOK, body: okBody, wantStaff: "stf-1"},
		{name: "empty scope", status: http.StatusOK, body: `{"success":true,"data":{"staff_id":"","grants":[],"class_wide":[]}}`},
		{name: "503 is unavailable", status: http.StatusServiceUnavailable, body: `{"success":false}`, wantErr: true, wantUnavai: true},
		{name: "500 is unavailable", status: http.StatusInternalServerError, body: `{"success":false}`, wantErr: true, wantUnavai: true},
		{name: "a 4xx is an error, never an empty scope", status: http.StatusForbidden, body: `{"success":false}`, wantErr: true},
		{name: "invalid JSON is an error", status: http.StatusOK, body: `{"success":true,"data":{"staff_id":`, wantErr: true},
		{name: "a failure envelope is an error", status: http.StatusOK, body: `{"success":false,"error":"x"}`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			verifier := servicetokentest.ServiceVerifier("academic-service", caller)
			var gotPath, gotTenant string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				claims, err := verifier.Verify(r.Header.Get(servicetoken.Header))
				if err != nil {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				gotPath, gotTenant = r.URL.Path, claims.TenantID
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			client := academicclient.NewClient(srv.URL, servicetokentest.ServiceSigner(caller), academicclient.WithRetryDelays())
			scope, err := client.TeacherScope(context.Background(), tenant, "usr/1")
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want error %v", err, tt.wantErr)
			}
			if tt.wantUnavai && !errors.Is(err, academicclient.ErrUnavailable) {
				t.Errorf("err = %v, want ErrUnavailable", err)
			}
			if err == nil && scope.StaffID != tt.wantStaff {
				t.Errorf("staff = %q, want %q", scope.StaffID, tt.wantStaff)
			}
			if gotPath != "" && (gotPath != "/api/v1/internal/teachers/by-user/usr/1/assignments" && gotPath != "/api/v1/internal/teachers/by-user/usr%2F1/assignments") {
				t.Errorf("path = %q", gotPath)
			}
			if gotTenant != "" && gotTenant != tenant {
				t.Errorf("tenant = %q, want %q", gotTenant, tenant)
			}
		})
	}

	client := academicclient.NewClient("http://127.0.0.1:1", servicetokentest.ServiceSigner(caller))
	if _, err := client.TeacherScope(context.Background(), "", "usr-1"); err == nil {
		t.Error("expected an error without a school")
	}
	if _, err := client.TeacherScope(context.Background(), tenant, ""); err == nil {
		t.Error("expected an error without a user")
	}
}

func TestPeriodSlots(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		status     int
		body       string
		wantErr    bool
		wantExists bool
		wantSlots  int
		// wantUndecided is the reason of a cannot-decide answer; "-" means one with no reason.
		wantUndecided string
	}{
		{name: "slots decoded", status: http.StatusOK, body: `{"success":true,"data":{"period_exists":true,"slots":[{"teacher_id":"stf-1"}]}}`, wantExists: true, wantSlots: 1},
		{name: "free period", status: http.StatusOK, body: `{"success":true,"data":{"period_exists":true,"slots":[]}}`, wantExists: true},
		{name: "unknown period", status: http.StatusOK, body: `{"success":true,"data":{"period_exists":false,"slots":[]}}`},
		{name: "a missing slot list is an error, never a free period", status: http.StatusOK, body: `{"success":true,"data":{"period_exists":true}}`, wantErr: true},
		{name: "a 404 is an error, never an unknown period", status: http.StatusNotFound, body: `{"success":false}`, wantErr: true},
		{name: "500", status: http.StatusInternalServerError, body: `{"success":false}`, wantErr: true},
		{name: "invalid JSON", status: http.StatusOK, body: `{"success":true,"data":{`, wantErr: true},
		{name: "a 409 cannot decide, with its reason", status: http.StatusConflict, body: `{"success":false,"error":"x","data":{"reason":"no_current_year"}}`, wantErr: true, wantUndecided: academicclient.PeriodNoCurrentYear},
		{name: "a 409 with an unknown reason still cannot decide", status: http.StatusConflict, body: `{"success":false,"data":{"reason":"newer"}}`, wantErr: true, wantUndecided: "newer"},
		{name: "a 409 that does not decode still cannot decide", status: http.StatusConflict, body: `not json`, wantErr: true, wantUndecided: "-"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.URL.Path + "?" + r.URL.Query().Encode()
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()
			client := academicclient.NewClient(srv.URL, servicetokentest.ServiceSigner(caller), academicclient.WithRetryDelays())
			slots, err := client.PeriodSlots(context.Background(), tenant, "p&1", "c1", "s1", "2026-11-30")
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want error %v", err, tt.wantErr)
			}
			var undecided *academicclient.PeriodUndecidedError
			isUndecided := errors.As(err, &undecided)
			if isUndecided != (tt.wantUndecided != "") || isUndecided && !errors.Is(err, academicclient.ErrPeriodUndecided) {
				t.Errorf("err = %v, want undecided %q", err, tt.wantUndecided)
			}
			if isUndecided && tt.wantUndecided != "-" && undecided.Reason != tt.wantUndecided {
				t.Errorf("reason = %q, want %q", undecided.Reason, tt.wantUndecided)
			}
			if err == nil && (slots.PeriodExists != tt.wantExists || len(slots.Slots) != tt.wantSlots) {
				t.Errorf("slots = %+v", slots)
			}
			if want := "/api/v1/internal/timetable/period-slots?class_id=c1&date=2026-11-30&period_id=p%261&section_id=s1"; got != want {
				t.Errorf("request %q, want %q", got, want)
			}
		})
	}
	client := academicclient.NewClient("http://127.0.0.1:1", servicetokentest.ServiceSigner(caller))
	if _, err := client.PeriodSlots(context.Background(), tenant, "", "c1", "s1", "2026-11-30"); err == nil {
		t.Error("expected an error without a period")
	}
}
