package academicclient_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

func TestCurrentYear(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		status     int
		body       string
		want       academicclient.CurrentYear
		wantErr    bool
		wantNoYear bool
	}{
		{name: "dates decoded", status: http.StatusOK, body: `{"success":true,"data":{"exists":true,"start_date":"2026-09-01","end_date":"2027-08-31"}}`, want: academicclient.CurrentYear{Exists: true, StartDate: "2026-09-01", EndDate: "2027-08-31"}},
		{name: "no current year is ErrNoCurrentYear", status: http.StatusOK, body: `{"success":true,"data":{"exists":false,"start_date":"","end_date":""}}`, wantErr: true, wantNoYear: true},
		{name: "a year without dates is an error", status: http.StatusOK, body: `{"success":true,"data":{"exists":true}}`, wantErr: true},
		{name: "a 404 is an error, never no year", status: http.StatusNotFound, body: `{"success":false}`, wantErr: true},
		{name: "500", status: http.StatusInternalServerError, body: `{"success":false}`, wantErr: true},
		{name: "invalid JSON", status: http.StatusOK, body: `{"success":true,"data":{`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.URL.Path
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()
			client := academicclient.NewClient(srv.URL, servicetokentest.ServiceSigner(caller), academicclient.WithRetryDelays())
			year, err := client.CurrentYear(context.Background(), tenant)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want error %v", err, tt.wantErr)
			}
			if errors.Is(err, academicclient.ErrNoCurrentYear) != tt.wantNoYear {
				t.Errorf("err = %v, want ErrNoCurrentYear %v", err, tt.wantNoYear)
			}
			if err == nil && *year != tt.want {
				t.Errorf("year = %+v, want %+v", year, tt.want)
			}
			if got != "/api/v1/internal/academic-years/current" {
				t.Errorf("path %q", got)
			}
		})
	}
	if _, err := academicclient.NewClient("http://127.0.0.1:1", servicetokentest.ServiceSigner(caller)).CurrentYear(context.Background(), ""); err == nil {
		t.Error("expected an error without a school")
	}
}
