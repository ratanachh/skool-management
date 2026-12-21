package academicclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

const (
	caller = "test-service"
	tenant = "tenant-1"
)

// fakeAcademic is academic-service's internal subjects route: it checks the service token like
// the real one, records each request's ids and answers with status.
type fakeAcademic struct {
	mu       sync.Mutex
	requests []string // the ids query of each request that reached the handler
	tenants  []string
	status   int
}

func (f *fakeAcademic) start(t *testing.T) string {
	t.Helper()
	verifier := servicetokentest.ServiceVerifier("academic-service", caller)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/internal/subjects" {
			http.NotFound(w, r)
			return
		}
		claims, err := verifier.Verify(r.Header.Get(servicetoken.Header))
		if err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.mu.Lock()
		f.requests = append(f.requests, r.URL.Query().Get("ids"))
		f.tenants = append(f.tenants, claims.TenantID)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(f.status)
		if f.status != http.StatusOK {
			return
		}
		var data []map[string]any
		for _, id := range strings.Split(r.URL.Query().Get("ids"), ",") {
			switch id {
			case "sub-math":
				data = append(data, map[string]any{"id": id, "code": "MATH-101", "name": "Mathematics", "name_km": "គណិតវិទ្យា"})
			case "sub-old":
				data = append(data, map[string]any{"id": id, "code": "OLD-101", "name": "Old subject", "archived": true})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func newClient(url string, signer *servicetoken.Signer) *academicclient.Client {
	return academicclient.NewClient(url, signer, academicclient.WithRetryDelays(time.Millisecond, time.Millisecond))
}

func TestClient_SubjectNames(t *testing.T) {
	tests := []struct {
		name         string
		ids          []string
		status       int
		signer       *servicetoken.Signer
		want         map[string]academicclient.Subject
		wantErr      bool
		wantRequests []string // the ids query of each request the server saw
	}{
		{
			name:         "decodes a 200 with the Khmer name and leaves unknown ids out",
			ids:          []string{"sub-math", "sub-unknown"},
			status:       200,
			want:         map[string]academicclient.Subject{"sub-math": {Code: "MATH-101", Name: "Mathematics", NameKm: "គណិតវិទ្យា"}},
			wantRequests: []string{"sub-math,sub-unknown"},
		},
		{
			name:   "an archived subject is resolved and marked archived",
			ids:    []string{"sub-old", "sub-math"},
			status: 200,
			want: map[string]academicclient.Subject{
				"sub-old":  {Code: "OLD-101", Name: "Old subject", Archived: true},
				"sub-math": {Code: "MATH-101", Name: "Mathematics", NameKm: "គណិតវិទ្យា"},
			},
			wantRequests: []string{"sub-old,sub-math"},
		},
		{
			name:         "deduplicates ids and drops blanks",
			ids:          []string{"sub-math", "", "sub-math", " sub-x ", "sub-x"},
			status:       200,
			want:         map[string]academicclient.Subject{"sub-math": {Code: "MATH-101", Name: "Mathematics", NameKm: "គណិតវិទ្យា"}},
			wantRequests: []string{"sub-math,sub-x"},
		},
		{name: "no ids makes no request", ids: nil, status: 200, want: map[string]academicclient.Subject{}},
		{name: "only blank ids make no request", ids: []string{"", " "}, status: 200, want: map[string]academicclient.Subject{}},
		{name: "a 404 is an error", ids: []string{"sub-math"}, status: 404, wantErr: true, wantRequests: []string{"sub-math"}},
		{name: "a 500 is an error after retries", ids: []string{"sub-math"}, status: 500, wantErr: true, wantRequests: []string{"sub-math", "sub-math", "sub-math"}},
		{name: "a 400 is an error", ids: []string{"sub-math"}, status: 400, wantErr: true, wantRequests: []string{"sub-math"}},
		{name: "a caller the server does not trust is refused", ids: []string{"sub-math"}, status: 200, signer: servicetokentest.ServiceSigner("finance-service"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeAcademic{status: tt.status}
			url := fake.start(t)
			signer := tt.signer
			if signer == nil {
				signer = servicetokentest.ServiceSigner(caller)
			}
			got, err := newClient(url, signer).SubjectNames(context.Background(), tenant, tt.ids)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr {
				if len(got) != len(tt.want) {
					t.Fatalf("got %v, want %v", got, tt.want)
				}
				for id, want := range tt.want {
					if got[id] != want {
						t.Errorf("got[%s] = %+v, want %+v", id, got[id], want)
					}
				}
			}
			if strings.Join(fake.requests, "|") != strings.Join(tt.wantRequests, "|") {
				t.Errorf("requests = %q, want %q", fake.requests, tt.wantRequests)
			}
			for _, got := range fake.tenants {
				if got != tenant {
					t.Errorf("token tenant = %q, want %q", got, tenant)
				}
			}
		})
	}
}

func TestClient_SubjectNames_Unreachable(t *testing.T) {
	client := newClient("http://127.0.0.1:1", servicetokentest.ServiceSigner(caller))
	if _, err := client.SubjectNames(context.Background(), tenant, []string{"sub-math"}); !errors.Is(err, academicclient.ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
}

func TestClient_SubjectNames_TooManyIDs(t *testing.T) {
	fake := &fakeAcademic{status: 200}
	url := fake.start(t)
	ids := make([]string, academicclient.MaxIDsPerCall+1)
	for i := range ids {
		ids[i] = "sub-" + strings.Repeat("x", i+1)
	}
	if _, err := newClient(url, servicetokentest.ServiceSigner(caller)).SubjectNames(context.Background(), tenant, ids); err == nil {
		t.Error("err = nil, want an error above the per-call cap")
	}
	if len(fake.requests) != 0 {
		t.Errorf("requests = %d, want none", len(fake.requests))
	}
}

// Without a configured signer the client never sends an unauthenticated call.
func TestClient_SubjectNames_NoSigner(t *testing.T) {
	fake := &fakeAcademic{status: 200}
	url := fake.start(t)
	if _, err := newClient(url, nil).SubjectNames(context.Background(), tenant, []string{"sub-math"}); err == nil {
		t.Error("err = nil, want an error without a signer")
	}
	if len(fake.requests) != 0 {
		t.Errorf("requests = %d, want none", len(fake.requests))
	}
}

// TestClient_SubjectNames_NoCacheReflectsRename verifies ADR-001: repeated SubjectNames calls
// never serve stale cached names and hit academic-service every time.
func TestClient_SubjectNames_NoCacheReflectsRename(t *testing.T) {
	var hits atomic.Int32
	var renamed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		name := "Mathematics"
		if renamed.Load() {
			name = "Applied Mathematics"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": []map[string]string{
				{"id": "sub-math", "code": "MATH-101", "name": name},
			},
		})
	}))
	t.Cleanup(srv.Close)

	client := academicclient.NewClient(srv.URL, servicetokentest.ServiceSigner(caller),
		academicclient.WithRetryDelays(time.Millisecond))

	first, err := client.SubjectNames(context.Background(), tenant, []string{"sub-math"})
	if err != nil {
		t.Fatalf("first SubjectNames: %v", err)
	}
	if first["sub-math"].Name != "Mathematics" {
		t.Fatalf("first name = %q, want Mathematics", first["sub-math"].Name)
	}

	renamed.Store(true)
	second, err := client.SubjectNames(context.Background(), tenant, []string{"sub-math"})
	if err != nil {
		t.Fatalf("second SubjectNames: %v", err)
	}
	if second["sub-math"].Name != "Applied Mathematics" {
		t.Fatalf("second name = %q, want Applied Mathematics", second["sub-math"].Name)
	}
	if hits.Load() != 2 {
		t.Errorf("server hits = %d, want 2 (no caching)", hits.Load())
	}
}

// TestClient_SubjectNames_ServiceUnavailable verifies 503 responses surface ErrUnavailable after retries.
func TestClient_SubjectNames_ServiceUnavailable(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)

	client := academicclient.NewClient(srv.URL, servicetokentest.ServiceSigner(caller),
		academicclient.WithRetryDelays(time.Millisecond, time.Millisecond))

	_, err := client.SubjectNames(context.Background(), tenant, []string{"sub-math"})
	if !errors.Is(err, academicclient.ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
	if hits.Load() != 3 {
		t.Errorf("hits = %d, want 3 (initial + 2 retries)", hits.Load())
	}
}
