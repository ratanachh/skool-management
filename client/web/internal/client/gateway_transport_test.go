package client_test

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/client"
)

// failingBase answers every call with the given status, or with a network error when status is 0.
type failingBase struct {
	status int
	calls  int
}

func (b *failingBase) RoundTrip(req *http.Request) (*http.Response, error) {
	b.calls++
	if b.status == 0 {
		return nil, errors.New("dial tcp: connection refused")
	}
	return &http.Response{
		StatusCode: b.status,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(`{"success":false}`)),
		Request:    req,
	}, nil
}

const mockBody = `{"success":true,"data":"from-mock"}`

func newMock(served *int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		*served++
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, mockBody)
	})
}

func TestMockFallbackAllowed(t *testing.T) {
	tests := []struct {
		method string
		want   bool
	}{
		{http.MethodGet, true},
		{http.MethodHead, true},
		{http.MethodPost, false},
		{http.MethodPut, false},
		{http.MethodPatch, false},
		{http.MethodDelete, false},
		{http.MethodOptions, false},
	}
	for _, tt := range tests {
		if got := client.MockFallbackAllowed(tt.method); got != tt.want {
			t.Errorf("MockFallbackAllowed(%s) = %v, want %v", tt.method, got, tt.want)
		}
	}
}

func TestGatewayTransport_MockFallbackPerMethod(t *testing.T) {
	failures := []struct {
		name   string
		status int // 0 = network error
	}{
		{"network error", 0},
		{"502", http.StatusBadGateway},
		{"503", http.StatusServiceUnavailable},
	}
	methods := []struct {
		method   string
		fallback bool // MOCK_FALLBACK=true
		wantMock bool
	}{
		{http.MethodGet, true, true},
		{http.MethodHead, true, true},
		{http.MethodPost, true, false},
		{http.MethodPut, true, false},
		{http.MethodPatch, true, false},
		{http.MethodDelete, true, false},
		// Default (MOCK_FALLBACK unset): no method ever gets mock data.
		{http.MethodGet, false, false},
		{http.MethodHead, false, false},
		{http.MethodPost, false, false},
		{http.MethodPut, false, false},
		{http.MethodPatch, false, false},
		{http.MethodDelete, false, false},
	}

	for _, f := range failures {
		for _, m := range methods {
			name := f.name + "/" + m.method
			if m.fallback {
				name += "/fallback-on"
			} else {
				name += "/fallback-off"
			}
			t.Run(name, func(t *testing.T) {
				base := &failingBase{status: f.status}
				served := 0
				tr := &client.GatewayTransport{Base: base, MockHandler: newMock(&served), MockFallback: m.fallback}

				var body io.Reader
				if m.method != http.MethodGet && m.method != http.MethodHead {
					body = strings.NewReader(`{"plan_id":"p1"}`)
				}
				req, err := http.NewRequest(m.method, "http://gateway.invalid/api/v1/tenants/t1/subscription", body)
				if err != nil {
					t.Fatal(err)
				}

				resp, err := tr.RoundTrip(req)
				if base.calls != 1 {
					t.Fatalf("gateway called %d times, want 1", base.calls)
				}

				if m.wantMock {
					if err != nil || served != 1 || resp == nil || resp.StatusCode != http.StatusOK {
						t.Fatalf("want mock answer, got resp=%v err=%v served=%d", resp, err, served)
					}
					_ = resp.Body.Close()
					return
				}

				if served != 0 {
					t.Fatalf("mock served a %s request; writes and default config must never get mock data", m.method)
				}
				if f.status == 0 {
					if err == nil {
						t.Fatalf("want the network error, got resp status %d", resp.StatusCode)
					}
					return
				}
				if err != nil {
					t.Fatalf("want the gateway's %d, got error %v", f.status, err)
				}
				defer func() { _ = resp.Body.Close() }()
				if resp.StatusCode != f.status {
					t.Fatalf("status = %d, want %d", resp.StatusCode, f.status)
				}
				b, _ := io.ReadAll(resp.Body)
				if strings.Contains(string(b), "from-mock") {
					t.Fatalf("body came from the mock: %s", b)
				}
			})
		}
	}
}
