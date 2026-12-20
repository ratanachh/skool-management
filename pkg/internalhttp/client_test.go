package internalhttp_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/circuitbreaker"
	"github.com/ratanachh/skool-management/pkg/internalhttp"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

const (
	secret   = "internalhttp-test-secret-0123456789abcdef"
	audience = "member-service"
	tenant   = "tenant-1"
)

func newClient(t *testing.T, baseURL string, opts ...internalhttp.Option) *internalhttp.Client {
	t.Helper()
	opts = append([]internalhttp.Option{internalhttp.WithRetryDelays(time.Millisecond, time.Millisecond)}, opts...)
	return internalhttp.New(audience, baseURL, servicetokentest.ServiceSigner("test-service"), opts...)
}

// server answers each call with the next status in statuses, repeating the last one.
func server(t *testing.T, statuses ...int) (string, *atomic.Int32) {
	t.Helper()
	calls := &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := int(calls.Add(1))
		w.WriteHeader(statuses[min(n, len(statuses))-1])
		_, _ = w.Write([]byte(`{"success":true,"data":"ok"}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, calls
}

func TestRequestShape(t *testing.T) {
	verifier := servicetokentest.ServiceVerifier(audience, "test-service")
	var gotMethod, gotURI, gotContentType, gotBody string
	var gotTenant string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotURI, gotContentType = r.Method, r.URL.RequestURI(), r.Header.Get("Content-Type")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		claims, err := verifier.Verify(r.Header.Get(servicetoken.Header))
		if err != nil {
			t.Errorf("service token: %v", err)
			return
		}
		gotTenant = claims.TenantID
	}))
	defer srv.Close()

	// A trailing slash on the configured URL must not produce a double slash.
	client := newClient(t, srv.URL+"/")

	if _, err := client.Get(context.Background(), tenant, "/students", url.Values{"status": {"ACTIVE"}}); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodGet || gotURI != "/api/v1/internal/students?status=ACTIVE" || gotTenant != tenant || gotBody != "" {
		t.Errorf("GET: %s %s tenant %q body %q", gotMethod, gotURI, gotTenant, gotBody)
	}

	if _, err := client.Post(context.Background(), tenant, "/link", map[string]string{"a": "b"}); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPost || gotURI != "/api/v1/internal/link" || gotContentType != "application/json" || gotBody != `{"a":"b"}` {
		t.Errorf("POST: %s %s content type %q body %q", gotMethod, gotURI, gotContentType, gotBody)
	}
}

func TestUnauthenticatedCallsNeverGoOut(t *testing.T) {
	tests := []struct {
		name   string
		signer *servicetoken.Signer
		tenant string
	}{
		{name: "nil signer", tenant: tenant},
		{name: "unconfigured secret", signer: servicetoken.NewSigner(nil, "test-service"), tenant: tenant},
		{name: "no tenant", signer: servicetokentest.ServiceSigner("test-service")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			baseURL, calls := server(t, 200)
			client := internalhttp.New(audience, baseURL, tt.signer)
			if _, err := client.Get(context.Background(), tt.tenant, "/x", nil); err == nil {
				t.Error("GET: expected an error")
			}
			if _, err := client.Post(context.Background(), tt.tenant, "/x", nil); err == nil {
				t.Error("POST: expected an error")
			}
			if calls.Load() != 0 {
				t.Errorf("calls = %d, want none", calls.Load())
			}
		})
	}
}

func TestGet_Retries(t *testing.T) {
	tests := []struct {
		name       string
		statuses   []int
		wantStatus int
		wantErr    error
		wantCalls  int32
	}{
		{name: "succeeds first time", statuses: []int{200}, wantStatus: 200, wantCalls: 1},
		{name: "retries a 503 then succeeds", statuses: []int{503, 503, 200}, wantStatus: 200, wantCalls: 3},
		{name: "retries a 429", statuses: []int{429, 200}, wantStatus: 200, wantCalls: 2},
		{name: "gives up after two retries", statuses: []int{500}, wantErr: internalhttp.ErrUnavailable, wantCalls: 3},
		{name: "doesn't retry a 404, it's an answer", statuses: []int{404}, wantStatus: 404, wantCalls: 1},
		{name: "doesn't retry a 401, it's an answer", statuses: []int{401}, wantStatus: 401, wantCalls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			baseURL, calls := server(t, tt.statuses...)
			resp, err := newClient(t, baseURL).Get(context.Background(), tenant, "/x", nil)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == nil && resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			if calls.Load() != tt.wantCalls {
				t.Errorf("calls = %d, want %d", calls.Load(), tt.wantCalls)
			}
		})
	}
}

func TestPost_IsNeverRetried(t *testing.T) {
	baseURL, calls := server(t, 503, 200)
	resp, err := newClient(t, baseURL).Post(context.Background(), tenant, "/x", map[string]string{})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if resp.StatusCode != 503 || calls.Load() != 1 {
		t.Errorf("status = %d, calls = %d, want the 503 and one call", resp.StatusCode, calls.Load())
	}
}

func TestUnreachableIsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	client := newClient(t, srv.URL)

	if _, err := client.Get(context.Background(), tenant, "/x", nil); !errors.Is(err, internalhttp.ErrUnavailable) {
		t.Errorf("GET: err = %v", err)
	}
	if _, err := client.Post(context.Background(), tenant, "/x", nil); !errors.Is(err, internalhttp.ErrUnavailable) {
		t.Errorf("POST: err = %v", err)
	}
}

// Network detail stays in the logs: only the sentinel's message may reach an API client.
func TestErrUnavailable_ShowsClientsNoInternalDetail(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	internalURL := srv.URL
	srv.Close()

	_, err := newClient(t, internalURL).Get(context.Background(), tenant, "/students", nil)
	message, ok := apperr.Message(err)
	if !ok {
		t.Fatalf("err = %v, want a client-safe message", err)
	}
	hostPort := strings.TrimPrefix(internalURL, "http://")
	for _, leak := range []string{hostPort, "member-service", "/students", "refused"} {
		if strings.Contains(message, leak) {
			t.Errorf("message %q leaks %q", message, leak)
		}
	}
	if !strings.Contains(err.Error(), hostPort) {
		t.Errorf("err = %v, want the detail kept for the logs", err)
	}
}

func TestTimeouts(t *testing.T) {
	// hangs on every call until the test ends.
	hanging := func(t *testing.T) (string, *atomic.Int32) {
		t.Helper()
		calls := &atomic.Int32{}
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		t.Cleanup(func() {
			close(release)
			srv.Close()
		})
		return srv.URL, calls
	}

	t.Run("a stalled attempt is retried", func(t *testing.T) {
		t.Parallel()
		// The first request to arrive stalls until the client gives up on it; the next one answers.
		var calls atomic.Int32
		cutOff, release := make(chan struct{}), make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				select {
				case <-r.Context().Done():
					close(cutOff)
				case <-release:
				}
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"data":"ok"}`))
		}))
		t.Cleanup(func() {
			close(release)
			srv.Close()
		})

		client := newClient(t, srv.URL, internalhttp.WithTimeouts(reach, time.Hour))
		var resp *internalhttp.Response
		err := within(t, func() (err error) {
			resp, err = client.Get(context.Background(), tenant, "/x", nil)
			return err
		})
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("err = %v, want the retry's answer", err)
		}
		select {
		case <-cutOff:
		case <-time.After(watchdog):
			t.Fatal("the stalled attempt was never cut off")
		}
		if calls.Load() != 2 {
			t.Errorf("calls = %d, want the stalled one and its retry", calls.Load())
		}
	})
	t.Run("the whole call is bounded, including retries", func(t *testing.T) {
		t.Parallel()
		tests := []struct {
			name     string
			statuses []int
			opts     []internalhttp.Option
		}{
			// Each attempt alone could run for an hour: only the call's total can end it.
			{name: "an attempt in flight", opts: []internalhttp.Option{internalhttp.WithTimeouts(time.Hour, 50*time.Millisecond)}},
			// The 503 comes straight back and the retry waits an hour: only the total can end the wait.
			{name: "a wait between attempts", statuses: []int{503}, opts: []internalhttp.Option{
				internalhttp.WithRetryDelays(time.Hour, time.Hour), internalhttp.WithTimeouts(time.Hour, 200*time.Millisecond),
			}},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				var baseURL string
				if tt.statuses != nil {
					baseURL, _ = server(t, tt.statuses...)
				} else {
					baseURL, _ = hanging(t)
				}
				client := newClient(t, baseURL, tt.opts...)
				err := within(t, func() error {
					_, err := client.Get(context.Background(), tenant, "/x", nil)
					return err
				})
				if !errors.Is(err, internalhttp.ErrUnavailable) {
					t.Errorf("err = %v", err)
				}
			})
		}
	})
	t.Run("a POST is bounded too, and not retried", func(t *testing.T) {
		t.Parallel()
		baseURL, calls := hanging(t)
		client := newClient(t, baseURL, internalhttp.WithTimeouts(reach, time.Hour))
		err := within(t, func() error {
			_, err := client.Post(context.Background(), tenant, "/x", nil)
			return err
		})
		if !errors.Is(err, internalhttp.ErrUnavailable) || calls.Load() != 1 {
			t.Errorf("err = %v, calls = %d, want unavailable after one call", err, calls.Load())
		}
	})
	t.Run("a body that stalls counts against the deadline", func(t *testing.T) {
		t.Parallel()
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(200)
			_, _ = w.Write([]byte(`{"success":`))
			w.(http.Flusher).Flush()
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		t.Cleanup(func() {
			close(release)
			srv.Close()
		})
		client := newClient(t, srv.URL, internalhttp.WithRetryDelays(), internalhttp.WithTimeouts(reach, time.Hour))
		err := within(t, func() error {
			_, err := client.Get(context.Background(), tenant, "/x", nil)
			return err
		})
		// The headers arrived in time: the deadline has to have cut the body read.
		if !errors.Is(err, internalhttp.ErrUnavailable) || !strings.Contains(err.Error(), "failed to read response") {
			t.Errorf("err = %v, want unavailable while reading the body", err)
		}
	})
	t.Run("a caller cancelling stops waiting for a retry", func(t *testing.T) {
		t.Parallel()
		var calls atomic.Int32
		answered := make(chan struct{}, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = http.NewResponseController(w).Flush() // the whole answer is on the wire before the caller cancels
			select {
			case answered <- struct{}{}:
			default:
			}
		}))
		t.Cleanup(srv.Close)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			select {
			case <-answered:
				// Give the client a moment to read the 503 and start its retry wait, so the cancel
				// usually lands there. Where it lands never decides the result.
				time.Sleep(20 * time.Millisecond)
				cancel()
			case <-ctx.Done():
			}
		}()
		// Only the caller's cancel can end the hour-long wait: the call's own total is an hour too.
		client := newClient(t, srv.URL, internalhttp.WithRetryDelays(time.Hour), internalhttp.WithTimeouts(time.Hour, time.Hour))
		err := within(t, func() error {
			_, err := client.Get(ctx, tenant, "/x", nil)
			return err
		})
		if err == nil {
			t.Error("expected an error")
		}
		if calls.Load() != 1 {
			t.Errorf("calls = %d, want 1", calls.Load())
		}
	})
}

const (
	// reach bounds an attempt that must not run out before its request reaches the fake server,
	// however loaded the machine is.
	reach = time.Second
	// watchdog only catches a call that nothing bounds, so it sits far above every deadline a
	// test sets.
	watchdog = 10 * time.Second
)

// within runs call and fails the test if it is still running after the watchdog.
func within(t *testing.T, call func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case err := <-done:
		return err
	case <-time.After(watchdog):
		t.Fatalf("call still running after %s: nothing bounds it", watchdog)
		return nil
	}
}

func TestCircuitBreaker(t *testing.T) {
	settings := circuitbreaker.Settings{FailureThreshold: 2, OpenTimeout: time.Hour}
	noRetries := internalhttp.WithRetryDelays()

	t.Run("opens after consecutive failures and fails fast", func(t *testing.T) {
		baseURL, calls := server(t, 500)
		client := newClient(t, baseURL, noRetries, internalhttp.WithBreakerSettings(settings))
		for range 2 {
			if _, err := client.Get(context.Background(), tenant, "/x", nil); !errors.Is(err, internalhttp.ErrUnavailable) {
				t.Fatalf("err = %v", err)
			}
		}
		_, err := client.Get(context.Background(), tenant, "/x", nil)
		if !errors.Is(err, internalhttp.ErrUnavailable) || !errors.Is(err, circuitbreaker.ErrOpen) {
			t.Errorf("err = %v, want open and unavailable", err)
		}
		if _, err := client.Post(context.Background(), tenant, "/x", nil); !errors.Is(err, circuitbreaker.ErrOpen) {
			t.Errorf("POST: err = %v, want open", err)
		}
		if calls.Load() != 2 {
			t.Errorf("calls = %d, want 2", calls.Load())
		}
	})
	t.Run("4xx answers don't trip it", func(t *testing.T) {
		baseURL, calls := server(t, 404)
		client := newClient(t, baseURL, noRetries, internalhttp.WithBreakerSettings(settings))
		for range 5 {
			if _, err := client.Get(context.Background(), tenant, "/x", nil); err != nil {
				t.Fatalf("err = %v", err)
			}
		}
		if calls.Load() != 5 {
			t.Errorf("calls = %d, want 5", calls.Load())
		}
	})
	t.Run("a POST's 5xx counts against it", func(t *testing.T) {
		baseURL, _ := server(t, 500)
		client := newClient(t, baseURL, internalhttp.WithBreakerSettings(settings))
		for range 2 {
			if _, err := client.Post(context.Background(), tenant, "/x", nil); err != nil {
				t.Fatalf("err = %v", err)
			}
		}
		if _, err := client.Post(context.Background(), tenant, "/x", nil); !errors.Is(err, circuitbreaker.ErrOpen) {
			t.Errorf("err = %v, want open", err)
		}
	})
	t.Run("a cancelled caller doesn't trip it", func(t *testing.T) {
		baseURL, calls := server(t, 200)
		client := newClient(t, baseURL, noRetries, internalhttp.WithBreakerSettings(settings))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		for range 3 {
			if _, err := client.Get(ctx, tenant, "/x", nil); err == nil {
				t.Fatal("expected an error")
			}
		}
		if _, err := client.Get(context.Background(), tenant, "/x", nil); err != nil {
			t.Errorf("err = %v, want the breaker still closed", err)
		}
		if calls.Load() != 1 {
			t.Errorf("calls = %d, want 1", calls.Load())
		}
	})
	t.Run("running out of this client's own time does trip it", func(t *testing.T) {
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
		client := newClient(t, srv.URL, noRetries, internalhttp.WithBreakerSettings(settings), internalhttp.WithTimeouts(10*time.Millisecond, 10*time.Millisecond))
		for range 2 {
			if _, err := client.Get(context.Background(), tenant, "/x", nil); !errors.Is(err, internalhttp.ErrUnavailable) {
				t.Fatalf("err = %v", err)
			}
		}
		if _, err := client.Get(context.Background(), tenant, "/x", nil); !errors.Is(err, circuitbreaker.ErrOpen) {
			t.Errorf("err = %v, want open", err)
		}
	})
}

func TestResponse_DecodeData(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		body    string
		want    string
		wantErr bool
	}{
		{name: "data", body: `{"success":true,"data":"ok"}`, want: "ok"},
		{name: "no data is fine", body: `{"success":true}`},
		{name: "a reported failure", body: `{"success":false,"error":"nope"}`, wantErr: true},
		{name: "not the envelope", body: `{"data":"ok"}`, wantErr: true},
		{name: "malformed", body: `not json`, wantErr: true},
		{name: "wrong data type", body: `{"success":true,"data":{"a":1}}`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var got string
			err := (&internalhttp.Response{StatusCode: 200, Body: []byte(tt.body)}).DecodeData(&got)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
	t.Run("nil out only checks success", func(t *testing.T) {
		t.Parallel()
		if err := (&internalhttp.Response{Body: []byte(`{"success":true,"data":"x"}`)}).DecodeData(nil); err != nil {
			t.Error(err)
		}
	})
}

func TestResponseTooLargeIsRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(strings.Repeat("x", 65<<20))
	}))
	defer srv.Close()
	_, err := newClient(t, srv.URL, internalhttp.WithRetryDelays()).Get(context.Background(), tenant, "/x", nil)
	if !errors.Is(err, internalhttp.ErrUnavailable) {
		t.Errorf("err = %v, want unavailable", err)
	}
}
