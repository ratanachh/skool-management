package academicclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

// TestQA_Subj_Client_NoCacheReflectsRename verifies C-03 / ADR-001: repeated SubjectNames calls
// never serve stale cached names and hit academic-service every time.
func TestQA_Subj_Client_NoCacheReflectsRename(t *testing.T) {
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

// TestQA_Subj_Client_ServiceUnavailable verifies 503 responses surface ErrUnavailable after retries.
func TestQA_Subj_Client_ServiceUnavailable(t *testing.T) {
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
