package academicclient_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

func TestTermDates(t *testing.T) {
	t.Parallel()
	day := func(s string) time.Time {
		d, _ := time.Parse(time.DateOnly, s)
		return d
	}
	tests := []struct {
		name    string
		ids     []string
		status  int
		body    string
		want    map[string]academicclient.Term
		wantErr bool
		wantIDs string // the ids query sent; "" means no request
	}{
		{name: "dates decoded, unknown ids missing", ids: []string{"t1", " t2 ", "t1", "", "gone"}, status: http.StatusOK,
			body: `{"success":true,"data":[{"id":"t1","start_date":"2026-01-05","end_date":"2026-06-30"},{"id":"t2","start_date":"2026-07-01","end_date":"2026-12-20"}]}`,
			want: map[string]academicclient.Term{
				"t1": {StartDate: day("2026-01-05"), EndDate: day("2026-06-30")},
				"t2": {StartDate: day("2026-07-01"), EndDate: day("2026-12-20")},
			}, wantIDs: "t1,t2,gone"},
		{name: "no ids makes no request", ids: []string{"", " "}, want: map[string]academicclient.Term{}},
		{name: "a 404 is an error", ids: []string{"t1"}, status: http.StatusNotFound, body: `{"success":false}`, wantErr: true, wantIDs: "t1"},
		{name: "a 500 is an error", ids: []string{"t1"}, status: http.StatusInternalServerError, body: `{"success":false}`, wantErr: true, wantIDs: "t1"},
		{name: "invalid JSON is an error", ids: []string{"t1"}, status: http.StatusOK, body: `{"success":true,"data":[`, wantErr: true, wantIDs: "t1"},
		{name: "a term without valid dates is an error", ids: []string{"t1"}, status: http.StatusOK,
			body: `{"success":true,"data":[{"id":"t1","start_date":"","end_date":"2026-06-30"}]}`, wantErr: true, wantIDs: "t1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			var gotPath, gotIDs string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				gotPath, gotIDs = r.URL.Path, r.URL.Query().Get("ids")
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()
			client := academicclient.NewClient(srv.URL, servicetokentest.ServiceSigner(caller), academicclient.WithRetryDelays())
			got, err := client.TermDates(context.Background(), tenant, tt.ids)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want error %v", err, tt.wantErr)
			}
			if tt.wantIDs == "" {
				if calls.Load() != 0 {
					t.Errorf("made %d requests, want none", calls.Load())
				}
			} else if gotPath != "/api/v1/internal/terms" || gotIDs != tt.wantIDs {
				t.Errorf("request %s ids=%q, want /api/v1/internal/terms ids=%q", gotPath, gotIDs, tt.wantIDs)
			}
			if err != nil {
				return
			}
			if len(got) != len(tt.want) {
				t.Fatalf("terms = %v, want %v", got, tt.want)
			}
			for id, want := range tt.want {
				if g, ok := got[id]; !ok || !g.StartDate.Equal(want.StartDate) || !g.EndDate.Equal(want.EndDate) {
					t.Errorf("term %s = %+v, want %+v", id, g, want)
				}
			}
		})
	}

	client := academicclient.NewClient("http://127.0.0.1:1", servicetokentest.ServiceSigner(caller), academicclient.WithRetryDelays())
	if _, err := client.TermDates(context.Background(), "", []string{"t1"}); err == nil {
		t.Error("expected an error without a school")
	}
	many := make([]string, academicclient.MaxIDsPerCall+1)
	for i := range many {
		many[i] = "t" + strings.Repeat("x", i+1)
	}
	if _, err := client.TermDates(context.Background(), tenant, many); err == nil {
		t.Error("expected an error above MaxIDsPerCall ids")
	}
}

func TestTermContainsBothEnds(t *testing.T) {
	t.Parallel()
	term := academicclient.Term{StartDate: time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)}
	for _, tt := range []struct {
		day  time.Time
		want bool
	}{
		{time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC), false},
		{time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC), true},
		{time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC), true},
		{time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), false},
	} {
		if got := term.Contains(tt.day); got != tt.want {
			t.Errorf("Contains(%s) = %v, want %v", tt.day.Format(time.DateOnly), got, tt.want)
		}
	}
}
