package memberclient_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
)

func TestStaffByUser(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		status    int
		body      string
		wantStaff string
		wantErr   bool
		wantUnav  bool
	}{
		{name: "staff found", status: http.StatusOK, body: `{"success":true,"data":{"staff_id":"stf-1"}}`, wantStaff: "stf-1"},
		{name: "no staff row", status: http.StatusOK, body: `{"success":true,"data":{"staff_id":""}}`},
		{name: "500 is unavailable", status: http.StatusInternalServerError, body: `{}`, wantErr: true, wantUnav: true},
		{name: "404 is an error", status: http.StatusNotFound, body: `{}`, wantErr: true},
		{name: "invalid JSON is an error", status: http.StatusOK, body: `{"success":true,"data":`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var gotPath, gotTenant string
			srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
				gotPath, gotTenant = r.URL.Path, memberclienttest.TenantID(r)
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			c := memberclienttest.NewClient(srv.URL)
			staffID, err := c.StaffByUser(context.Background(), "school-1", "usr-1")
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want error %v", err, tt.wantErr)
			}
			if tt.wantUnav && !errors.Is(err, memberclient.ErrUnavailable) {
				t.Errorf("err = %v, want ErrUnavailable", err)
			}
			if staffID != tt.wantStaff {
				t.Errorf("staff = %q, want %q", staffID, tt.wantStaff)
			}
			if gotPath != "/staff/by-user/usr-1" || gotTenant != "school-1" {
				t.Errorf("request = %q for %q, want /staff/by-user/usr-1 for school-1", gotPath, gotTenant)
			}
		})
	}
	if _, err := memberclienttest.NewClient("http://127.0.0.1:1").StaffByUser(context.Background(), "", "usr-1"); err == nil {
		t.Error("expected an error without a school")
	}
}
