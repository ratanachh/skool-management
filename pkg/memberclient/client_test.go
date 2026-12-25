package memberclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/circuitbreaker"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

const tenant = "tenant-1"

// fakeMember answers each call with the next status in statuses (repeating the last one), and a
// student list on 200.
func fakeMember(t *testing.T, statuses ...int) (url string, calls *atomic.Int32) {
	t.Helper()
	calls = &atomic.Int32{}
	srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		n := int(calls.Add(1))
		status := statuses[min(n, len(statuses))-1]
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status == http.StatusOK {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": []memberclient.Student{{ID: "std-1"}}})
		}
	})
	return srv.URL, calls
}

func newClient(url string, opts ...memberclient.Option) *memberclient.Client {
	opts = append([]memberclient.Option{memberclient.WithRetryDelays(time.Millisecond, time.Millisecond)}, opts...)
	return memberclient.NewClient(url, servicetokentest.ServiceSigner(memberclienttest.Caller), opts...)
}

func TestClient_Retries(t *testing.T) {
	tests := []struct {
		name      string
		statuses  []int
		wantErr   error
		wantCalls int32
	}{
		{name: "succeeds first time", statuses: []int{200}, wantCalls: 1},
		{name: "retries a 503 then succeeds", statuses: []int{503, 503, 200}, wantCalls: 3},
		{name: "retries a 429", statuses: []int{429, 200}, wantCalls: 2},
		{name: "gives up after two retries", statuses: []int{500}, wantErr: memberclient.ErrUnavailable, wantCalls: 3},
		{name: "does not retry a 404", statuses: []int{404}, wantCalls: 1},
		{name: "does not retry a 401", statuses: []int{401}, wantCalls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url, calls := fakeMember(t, tt.statuses...)
			students, err := newClient(url).ListStudents(context.Background(), tenant, "", "", "")
			switch {
			case tt.wantErr != nil && !errors.Is(err, tt.wantErr):
				t.Errorf("err = %v, want %v", err, tt.wantErr)
			case tt.wantErr == nil && tt.statuses[len(tt.statuses)-1] == 200 && (err != nil || len(students) != 1):
				t.Errorf("students = %v, err = %v", students, err)
			case tt.wantErr == nil && tt.statuses[len(tt.statuses)-1] != 200 && (err == nil || errors.Is(err, memberclient.ErrUnavailable)):
				t.Errorf("err = %v, want a plain error for a %d answer", err, tt.statuses[0])
			}
			if calls.Load() != tt.wantCalls {
				t.Errorf("calls = %d, want %d", calls.Load(), tt.wantCalls)
			}
		})
	}
}

func TestClient_UnreachableIsUnavailable(t *testing.T) {
	url, _ := fakeMember(t, 200)
	client := newClient(url + "-gone") // unresolvable host:port suffix
	if _, err := client.ListStudents(context.Background(), tenant, "", "", ""); !errors.Is(err, memberclient.ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
}

func TestClient_OwnershipDeniedIsNotRetried(t *testing.T) {
	url, calls := fakeMember(t, 404)
	_, err := newClient(url).VerifyStudentAccess(context.Background(), tenant, "kc-parent", "std-1")
	if !errors.Is(err, memberclient.ErrAccessDenied) {
		t.Errorf("err = %v, want ErrAccessDenied", err)
	}
	if calls.Load() != 1 {
		t.Errorf("calls = %d, want 1", calls.Load())
	}
}

func TestClient_CircuitBreaker(t *testing.T) {
	t.Run("opens after consecutive failures and fails fast", func(t *testing.T) {
		url, calls := fakeMember(t, 500)
		client := newClient(url, memberclient.WithRetryDelays(), memberclient.WithBreakerSettings(circuitbreaker.Settings{FailureThreshold: 2, OpenTimeout: time.Hour}))
		ctx := context.Background()
		for i := range 2 {
			if _, err := client.ListStudents(ctx, tenant, "", "", ""); !errors.Is(err, memberclient.ErrUnavailable) {
				t.Fatalf("call %d: err = %v", i, err)
			}
		}
		_, err := client.ListStudents(ctx, tenant, "", "", "")
		if !errors.Is(err, memberclient.ErrUnavailable) || !errors.Is(err, circuitbreaker.ErrOpen) {
			t.Errorf("err = %v, want ErrUnavailable from an open breaker", err)
		}
		if calls.Load() != 2 {
			t.Errorf("calls = %d, want 2 (the third call must not reach member-service)", calls.Load())
		}
	})

	t.Run("closes again once member-service recovers", func(t *testing.T) {
		url, calls := fakeMember(t, 500, 200)
		now := time.Now()
		clock := func() time.Time { return now }
		client := newClient(url, memberclient.WithRetryDelays(), memberclient.WithBreakerSettings(circuitbreaker.Settings{FailureThreshold: 1, OpenTimeout: time.Minute, Now: clock}))
		ctx := context.Background()
		_, _ = client.ListStudents(ctx, tenant, "", "", "")
		if _, err := client.ListStudents(ctx, tenant, "", "", ""); !errors.Is(err, circuitbreaker.ErrOpen) {
			t.Fatalf("err = %v, want the breaker open", err)
		}
		now = now.Add(2 * time.Minute)
		if _, err := client.ListStudents(ctx, tenant, "", "", ""); err != nil {
			t.Fatalf("trial call after the open timeout: %v", err)
		}
		if calls.Load() != 2 {
			t.Errorf("calls = %d, want 2", calls.Load())
		}
	})

	t.Run("4xx answers do not trip it", func(t *testing.T) {
		url, calls := fakeMember(t, 404)
		client := newClient(url, memberclient.WithBreakerSettings(circuitbreaker.Settings{FailureThreshold: 1, OpenTimeout: time.Hour}))
		for range 3 {
			_, _ = client.VerifyStudentAccess(context.Background(), tenant, "kc-parent", "std-1")
		}
		if calls.Load() != 3 {
			t.Errorf("calls = %d, want 3", calls.Load())
		}
	})

	t.Run("a cancelled caller does not trip it", func(t *testing.T) {
		// Every call gets a 500, then waits an hour to retry. The caller cancels only once
		// member-service has answered, so each call is attempted and fails before the caller gives
		// up, however slow the machine is.
		var calls atomic.Int32
		answered := make(chan struct{}, 2)
		srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Length", "0")
			w.WriteHeader(http.StatusInternalServerError)
			_ = http.NewResponseController(w).Flush() // the whole answer is on the wire before the caller cancels
			answered <- struct{}{}
		})
		client := newClient(srv.URL, memberclient.WithRetryDelays(time.Hour), memberclient.WithBreakerSettings(circuitbreaker.Settings{FailureThreshold: 1, OpenTimeout: time.Hour}))
		callThenCancel := func() error {
			ctx, cancel := context.WithCancel(context.Background())
			cancelledAt := make(chan time.Time, 1)
			go func() {
				defer close(cancelledAt)
				select {
				case <-answered:
					// Give the client a moment to read the 500 and start its retry wait, so the
					// cancel usually lands there. Where it lands never decides the result.
					time.Sleep(20 * time.Millisecond)
					cancelledAt <- time.Now()
					cancel()
				case <-ctx.Done(): // the call ended without reaching member-service
				}
			}()
			_, err := client.ListStudents(ctx, tenant, "", "", "")
			cancel()
			// The client's own 10 s budget would end the hour-long wait too, so the caller's cancel
			// must end it well before that.
			if at, ok := <-cancelledAt; ok && time.Since(at) > 5*time.Second {
				t.Errorf("call returned %v after the caller cancelled: the retry wait ignored the caller's context", time.Since(at))
			}
			return err
		}

		if err := callThenCancel(); err == nil {
			t.Fatal("want an error")
		}
		if err := callThenCancel(); errors.Is(err, circuitbreaker.ErrOpen) {
			t.Error("breaker opened because the caller gave up")
		}
		if calls.Load() != 2 {
			t.Errorf("calls = %d, want the second call to reach member-service", calls.Load())
		}
	})
}

func TestExistingStaff(t *testing.T) {
	for name, tt := range map[string]struct {
		status int
		body   string
		want   []string
		fails  bool
	}{
		"found":        {status: http.StatusOK, body: `{"success":true,"data":{"existing":["stf-1"]}}`, want: []string{"stf-1"}},
		"none":         {status: http.StatusOK, body: `{"success":true,"data":{"existing":[]}}`},
		"refused":      {status: http.StatusBadRequest, body: `{}`, fails: true},
		"down":         {status: http.StatusInternalServerError, body: `{}`, fails: true},
		"invalid JSON": {status: http.StatusOK, body: `{"success":true,"data":`, fails: true},
		"no data":      {status: http.StatusOK, body: `{"success":true}`, fails: true},
		"null data":    {status: http.StatusOK, body: `{"success":true,"data":null}`, fails: true},
		"no list":      {status: http.StatusOK, body: `{"success":true,"data":{}}`, fails: true},
		"null list":    {status: http.StatusOK, body: `{"success":true,"data":{"existing":null}}`, fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			var request string
			srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				request = r.Method + " " + r.URL.Path + " " + memberclienttest.TenantID(r) + " " + string(raw)
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			got, err := memberclienttest.NewClient(srv.URL).ExistingStaff(context.Background(), "school-1", []string{"stf-1", "stf-2"})
			if (err != nil) != tt.fails || !slices.Equal(got, tt.want) {
				t.Errorf("ExistingStaff = %v, %v, want %v (error %v)", got, err, tt.want, tt.fails)
			}
			if want := `POST /staff/exists school-1 {"staff_ids":["stf-1","stf-2"]}`; request != want {
				t.Errorf("request = %s, want %s", request, want)
			}
		})
	}
	if _, err := memberclienttest.NewClient("http://127.0.0.1:1").ExistingStaff(context.Background(), "", []string{"stf-1"}); err == nil {
		t.Error("expected an error without a school")
	}
}

// An answer without a list must not make the IDs asked for look as if they exist.
func TestExistingStaff_AnswerWithoutAListNamesNobody(t *testing.T) {
	for _, body := range []string{`{"success":true}`, `{"success":true,"data":null}`, `{"success":true,"data":{}}`, `{"success":false,"data":{"existing":["stf-1"]}}`} {
		srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
		got, _ := memberclienttest.NewClient(srv.URL).ExistingStaff(context.Background(), "school-1", []string{"stf-1"})
		if len(got) != 0 {
			t.Errorf("%s: ExistingStaff = %v, want none", body, got)
		}
	}
}

func TestActiveTeachers(t *testing.T) {
	for name, tt := range map[string]struct {
		status int
		body   string
		want   []string
		fails  bool
	}{
		"found":     {status: http.StatusOK, body: `{"success":true,"data":{"active_teachers":["stf-1"]}}`, want: []string{"stf-1"}},
		"none":      {status: http.StatusOK, body: `{"success":true,"data":{"active_teachers":[]}}`},
		"refused":   {status: http.StatusForbidden, body: `{}`, fails: true},
		"down":      {status: http.StatusInternalServerError, body: `{}`, fails: true},
		"no data":   {status: http.StatusOK, body: `{"success":true}`, fails: true},
		"no list":   {status: http.StatusOK, body: `{"success":true,"data":{}}`, fails: true},
		"null list": {status: http.StatusOK, body: `{"success":true,"data":{"active_teachers":null}}`, fails: true},
		"not ok":    {status: http.StatusOK, body: `{"success":false,"data":{"active_teachers":["stf-1"]}}`, fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			var request string
			srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				request = r.Method + " " + r.URL.Path + " " + memberclienttest.TenantID(r) + " " + string(raw)
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			got, err := memberclienttest.NewClient(srv.URL).ActiveTeachers(context.Background(), "school-1", []string{"stf-1", "stf-2"})
			if (err != nil) != tt.fails || !slices.Equal(got, tt.want) {
				t.Errorf("ActiveTeachers = %v, %v, want %v (error %v)", got, err, tt.want, tt.fails)
			}
			if want := `POST /staff/active-teachers school-1 {"staff_ids":["stf-1","stf-2"]}`; request != want {
				t.Errorf("request = %s, want %s", request, want)
			}
		})
	}
	if _, err := memberclienttest.NewClient("http://127.0.0.1:1").ActiveTeachers(context.Background(), "", []string{"stf-1"}); err == nil {
		t.Error("expected an error without a school")
	}
}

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

func TestPayrollStaffByUser(t *testing.T) {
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
		{name: "403 is an error", status: http.StatusForbidden, body: `{}`, wantErr: true},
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
			staffID, err := c.PayrollStaffByUser(context.Background(), "school-1", "usr-1")
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want error %v", err, tt.wantErr)
			}
			if tt.wantUnav && !errors.Is(err, memberclient.ErrUnavailable) {
				t.Errorf("err = %v, want ErrUnavailable", err)
			}
			if staffID != tt.wantStaff {
				t.Errorf("staff = %q, want %q", staffID, tt.wantStaff)
			}
			if gotPath != "/staff/payroll-by-user/usr-1" || gotTenant != "school-1" {
				t.Errorf("request = %q for %q, want /staff/payroll-by-user/usr-1 for school-1", gotPath, gotTenant)
			}
		})
	}
	if _, err := memberclienttest.NewClient("http://127.0.0.1:1").PayrollStaffByUser(context.Background(), "school-1", ""); err == nil {
		t.Error("expected an error without a user")
	}
}

func TestClient_TypesAndStudentGuardianMethods(t *testing.T) {
	auth := memberclient.AuthorizedStudents{StudentIDs: []string{"st-1", "st-2"}}
	if !auth.Contains("st-1") || auth.Contains("st-3") {
		t.Errorf("Contains unexpected: st-1=%v st-3=%v", auth.Contains("st-1"), auth.Contains("st-3"))
	}

	if got := (memberclient.Student{ID: "st-1", FirstName: "Alice", LastName: "Smith"}).FullName(); got != "Alice Smith" {
		t.Errorf("FullName() = %q, want Alice Smith", got)
	}
	if got := (memberclient.Student{ID: "st-2"}).FullName(); got != "st-2" {
		t.Errorf("FullName() fallback = %q, want st-2", got)
	}

	srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/students/st-1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"id": "st-1", "school_id": tenant, "first_name": "Alice", "last_name": "Smith"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/students/missing":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodGet && r.URL.Path == "/students/err":
			w.WriteHeader(http.StatusInternalServerError)
		case r.Method == http.MethodPost && r.URL.Path == "/guardians/verify-claim":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			matched := body["admission_number"] == "ADM-1"
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"matched": matched, "student_id": "st-1"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/guardians/link-user":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["email"] == "fail@example.com" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	client := newClient(srv.URL, memberclient.WithRetryDelays(time.Millisecond))
	ctx := context.Background()

	// GetStudent
	if _, err := client.GetStudent(ctx, "", "st-1"); err == nil {
		t.Error("GetStudent empty school: expected error")
	}
	st, err := client.GetStudent(ctx, tenant, "st-1")
	if err != nil || st.FullName() != "Alice Smith" {
		t.Fatalf("GetStudent(st-1) = (%+v, %v)", st, err)
	}
	if _, err := client.GetStudent(ctx, tenant, "missing"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("GetStudent(missing) = %v, want not found", err)
	}
	if _, err := client.GetStudent(ctx, tenant, "err"); err == nil {
		t.Error("GetStudent(err): expected error")
	}

	// VerifyGuardianClaim
	sid, ok, err := client.VerifyGuardianClaim(ctx, tenant, "ADM-1", "2010-01-01", "p@example.com")
	if err != nil || !ok || sid != "st-1" {
		t.Errorf("VerifyGuardianClaim(match) = (%q, %v, %v)", sid, ok, err)
	}
	if _, ok, err := client.VerifyGuardianClaim(ctx, tenant, "ADM-9", "2010-01-01", "p@example.com"); err != nil || ok {
		t.Errorf("VerifyGuardianClaim(miss) = (%v, %v), want false/nil", ok, err)
	}

	// LinkGuardianUser
	if err := client.LinkGuardianUser(ctx, tenant, "st-1", "p@example.com", "u-1", "Pat", "Lee"); err != nil {
		t.Errorf("LinkGuardianUser(ok) = %v", err)
	}
	if err := client.LinkGuardianUser(ctx, tenant, "st-1", "fail@example.com", "u-1", "Pat", "Lee"); err == nil {
		t.Error("LinkGuardianUser(400): expected error")
	}

	// VerifyStudentAccess validation
	if _, err := client.VerifyStudentAccess(ctx, "", "u-1", "st-1"); err == nil {
		t.Error("VerifyStudentAccess empty school: expected error")
	}
}

func TestStaffProfileByUser(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		status   int
		body     string
		want     memberclient.StaffProfile
		wantErr  bool
		wantUnav bool
	}{
		{name: "staff found", status: http.StatusOK, body: `{"success":true,"data":{"staff_id":"stf-1","role":"TEACHER","name":"Dara Sok"}}`, want: memberclient.StaffProfile{StaffID: "stf-1", Role: "TEACHER", Name: "Dara Sok"}},
		{name: "no staff row", status: http.StatusOK, body: `{"success":true,"data":{"staff_id":"","role":"","name":""}}`},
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
			got, err := memberclienttest.NewClient(srv.URL).StaffProfileByUser(context.Background(), "school-1", "usr-1")
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want error %v", err, tt.wantErr)
			}
			if tt.wantUnav && !errors.Is(err, memberclient.ErrUnavailable) {
				t.Errorf("err = %v, want ErrUnavailable", err)
			}
			if got != tt.want {
				t.Errorf("profile = %+v, want %+v", got, tt.want)
			}
			if gotPath != "/staff/by-user/usr-1" || gotTenant != "school-1" {
				t.Errorf("request = %q for %q, want /staff/by-user/usr-1 for school-1", gotPath, gotTenant)
			}
		})
	}
	if _, err := memberclienttest.NewClient("http://127.0.0.1:1").StaffProfileByUser(context.Background(), "", "usr-1"); err == nil {
		t.Error("expected an error without a school")
	}
}

// The roster sorts by roll number, so ListStudents must read the field member-service sends.
func TestListStudentsReadsTheRollNumber(t *testing.T) {
	srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"data":[{"id":"std-1","roll_number":7,"status":"ACTIVE"},{"id":"std-2"}]}`))
	})
	students, err := newClient(srv.URL).ListStudents(context.Background(), tenant, "c1", "", "")
	if err != nil || len(students) != 2 || students[0].RollNumber != 7 || students[1].RollNumber != 0 {
		t.Fatalf("students = %+v, err = %v", students, err)
	}
}

// A long student list is sent in calls of at most 500 IDs, for the caller's school, and the answers
// are joined; a failed call fails the whole lookup.
func TestGuardianUsersByStudents_SplitsLongLists(t *testing.T) {
	var calls atomic.Int32
	var failOn atomic.Int32
	srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.URL.Path != "/guardians/by-students" || r.Method != http.MethodPost || memberclienttest.TenantID(r) != tenant {
			http.Error(w, "unexpected call", http.StatusBadRequest)
			return
		}
		if failOn.Load() == n {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		var body struct {
			StudentIDs []string `json:"student_ids"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.StudentIDs) == 0 || len(body.StudentIDs) > memberclient.MaxStudentsPerLinkLookup {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		students := []memberclient.StudentUsers{}
		for _, id := range body.StudentIDs {
			students = append(students, memberclient.StudentUsers{StudentID: id, GuardianUserIDs: []string{"g-" + id}})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"students": students}})
	})
	client := memberclienttest.NewClient(srv.URL)
	ids := make([]string, 1201)
	for i := range ids {
		ids[i] = "st-" + strings.Repeat("x", i%3) + string(rune('a'+i%26))
	}

	got, err := client.GuardianUsersByStudents(context.Background(), tenant, ids)
	if err != nil {
		t.Fatalf("GuardianUsersByStudents: %v", err)
	}
	if calls.Load() != 3 || len(got) != len(ids) || got[0].GuardianUserIDs[0] != "g-"+ids[0] {
		t.Fatalf("calls = %d, students = %d; want 3 calls and %d students", calls.Load(), len(got), len(ids))
	}

	calls.Store(0)
	failOn.Store(2)
	if _, err := client.GuardianUsersByStudents(context.Background(), tenant, ids); err == nil {
		t.Error("a failed second call did not fail the lookup")
	}
}

func TestPayrollProfiles_AllActiveOrSplitIDsAndFailClosed(t *testing.T) {
	var calls atomic.Int32
	var failOn atomic.Int32
	srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.URL.Path != "/staff/payroll-profiles" || r.Method != http.MethodPost || memberclienttest.TenantID(r) != tenant {
			http.Error(w, "unexpected call", http.StatusBadRequest)
			return
		}
		if failOn.Load() == n {
			http.Error(w, "boom", http.StatusServiceUnavailable)
			return
		}
		var body struct {
			StaffIDs []string `json:"staff_ids"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.StaffIDs == nil || len(body.StaffIDs) > memberclient.MaxStaffPerPayrollLookup {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		staff := []memberclient.PayrollProfile{}
		for _, id := range body.StaffIDs {
			staff = append(staff, memberclient.PayrollProfile{ID: id, FirstName: "F", BankAccountNumber: "acct-" + id})
		}
		if len(body.StaffIDs) == 0 {
			staff = append(staff, memberclient.PayrollProfile{ID: "active-1", EmployeeCode: "E1", BankName: "Bank"})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"staff": staff}})
	})
	client := memberclienttest.NewClient(srv.URL)

	got, err := client.PayrollProfiles(context.Background(), tenant, nil)
	if err != nil || calls.Load() != 1 || len(got) != 1 || got[0].ID != "active-1" || got[0].BankName != "Bank" {
		t.Fatalf("all active = %+v, %v after %d calls; want one call with an empty list", got, err, calls.Load())
	}

	calls.Store(0)
	ids := make([]string, 1001)
	for i := range ids {
		ids[i] = fmt.Sprintf("stf-%d", i)
	}
	got, err = client.PayrollProfiles(context.Background(), tenant, ids)
	if err != nil || calls.Load() != 3 || len(got) != len(ids) || got[1000].BankAccountNumber != "acct-stf-1000" {
		t.Fatalf("calls = %d, profiles = %d, err %v; want 3 calls and %d profiles", calls.Load(), len(got), err, len(ids))
	}

	calls.Store(0)
	failOn.Store(2)
	if got, err := client.PayrollProfiles(context.Background(), tenant, ids); err == nil || got != nil {
		t.Errorf("a failed second call gave %d profiles, %v; want no profiles and an error", len(got), err)
	}
	if _, err := client.PayrollProfiles(context.Background(), "", ids); err == nil {
		t.Error("a lookup without a school was sent")
	}
}

func TestPayrollProfiles_AnswerWithoutAListFails(t *testing.T) {
	srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"data":{}}`))
	})
	if got, err := memberclienttest.NewClient(srv.URL).PayrollProfiles(context.Background(), tenant, nil); err == nil {
		t.Errorf("PayrollProfiles = %+v, want an error for an answer without a list", got)
	}
}

func TestApprovedLeaves_SendsTheRangeAndParsesDates(t *testing.T) {
	var calls atomic.Int32
	srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body struct {
			StaffIDs  []string `json:"staff_ids"`
			From      string   `json:"from"`
			To        string   `json:"to"`
			LeaveType string   `json:"leave_type"`
		}
		if r.URL.Path != "/staff/approved-leaves" || memberclienttest.TenantID(r) != tenant ||
			json.NewDecoder(r.Body).Decode(&body) != nil || body.From != "2026-11-01" || body.To != "2026-11-30" ||
			body.LeaveType != "UNPAID" || len(body.StaffIDs) == 0 || len(body.StaffIDs) > memberclient.MaxStaffPerPayrollLookup {
			http.Error(w, "unexpected call", http.StatusBadRequest)
			return
		}
		leaves := []map[string]string{}
		if body.StaffIDs[0] == "stf-0" {
			leaves = append(leaves, map[string]string{"staff_id": "stf-0", "leave_type": "UNPAID", "start_date": "2026-11-03", "end_date": "2026-11-04"})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"leaves": leaves}})
	})
	client := memberclienttest.NewClient(srv.URL)
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	ids := make([]string, 501)
	for i := range ids {
		ids[i] = fmt.Sprintf("stf-%d", i)
	}

	got, err := client.ApprovedLeaves(context.Background(), tenant, ids, from, to, "UNPAID")
	if err != nil || calls.Load() != 2 || len(got) != 1 {
		t.Fatalf("ApprovedLeaves = %+v, %v after %d calls; want one leave from 2 calls", got, err, calls.Load())
	}
	want := memberclient.ApprovedLeave{StaffID: "stf-0", LeaveType: "UNPAID", StartDate: time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)}
	if got[0] != want {
		t.Errorf("leave = %+v, want %+v", got[0], want)
	}

	calls.Store(0)
	if got, err := client.ApprovedLeaves(context.Background(), tenant, nil, from, to, ""); err != nil || len(got) != 0 || calls.Load() != 0 {
		t.Errorf("no staff = %+v, %v after %d calls; want nothing and no call", got, err, calls.Load())
	}
}

func TestApprovedLeaves_FailsClosed(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
	}{
		{name: "member refuses the caller", status: http.StatusForbidden, body: `{"success":false}`},
		{name: "member fails", status: http.StatusInternalServerError, body: `{"success":false}`},
		{name: "answer without a list", status: http.StatusOK, body: `{"success":true,"data":{}}`},
		{name: "a leave with a bad date", status: http.StatusOK, body: `{"success":true,"data":{"leaves":[{"staff_id":"s","start_date":"3 Nov","end_date":"2026-11-04"}]}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			day := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
			if got, err := memberclienttest.NewClient(srv.URL).ApprovedLeaves(context.Background(), tenant, []string{"s"}, day, day, ""); err == nil || got != nil {
				t.Errorf("ApprovedLeaves = %+v, %v; want no leaves and an error", got, err)
			}
		})
	}
	if _, err := memberclienttest.NewClient("http://127.0.0.1:1").ApprovedLeaves(context.Background(), "", []string{"s"}, time.Now(), time.Now(), ""); err == nil {
		t.Error("a lookup without a school was sent")
	}
}
