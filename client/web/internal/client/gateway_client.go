package client

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"strings"
	"sync"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/config"
)

// GatewayTransport is an http.RoundTripper middleware that intercepts gateway calls
// and automatically forwards them to a local MockHandler when MOCK_API=true or
// when the real API Gateway is unreachable/timing out.
type GatewayTransport struct {
	Base         http.RoundTripper
	MockHandler  http.Handler
	MockMode     bool
	MockFallback bool
}

func (t *GatewayTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if ip := clientIPFrom(req.Context()); ip != "" {
		req = req.Clone(req.Context())
		req.Header.Set("X-Forwarded-For", ip)
	}

	// 1. Forced Mock Mode: immediately serve through MockHandler
	if t.MockMode && t.MockHandler != nil {
		rec := httptest.NewRecorder()
		t.MockHandler.ServeHTTP(rec, req)
		return rec.Result(), nil
	}

	// Buffer request body so it can be safely re-read if fallback is triggered
	var bodyBytes []byte
	if req.Body != nil {
		var err error
		bodyBytes, err = io.ReadAll(req.Body)
		if err == nil {
			req.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		}
	}

	// 2. Real API Request execution
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}

	resp, err := base.RoundTrip(req)

	// 3. Fallback to MockHandler if request failed, timed out, or returned 502/503
	isOfflineOrUnavailable := err != nil || (resp != nil && (resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable))

	if isOfflineOrUnavailable && t.MockFallback && t.MockHandler != nil {
		if resp != nil {
			_ = resp.Body.Close()
		}

		log.Printf("[MOCK FALLBACK] Gateway call to %s %s failed (err: %v); forwarding to MockHandler", req.Method, req.URL.Path, err)

		// Recreate body stream for the mock handler
		if len(bodyBytes) > 0 {
			req.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		}

		rec := httptest.NewRecorder()
		t.MockHandler.ServeHTTP(rec, req)
		return rec.Result(), nil
	}

	return resp, err
}

// GatewayClient is the single, unified API client for communicating with the Skool Gateway API.
type GatewayClient struct {
	cfg         *config.Config
	httpClient  *http.Client
	tenantCache sync.Map // string (subdomain) -> tenantCacheEntry
	schoolCache sync.Map // string (tenant ID) -> schoolCacheEntry
	profiles    profileCache
}

// NewGatewayClient constructs the unified GatewayClient equipped with GatewayTransport middleware.
func NewGatewayClient(cfg *config.Config, mockHandler http.Handler) *GatewayClient {
	httpClient := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &GatewayTransport{
			Base:         http.DefaultTransport,
			MockHandler:  mockHandler,
			MockMode:     cfg.MockMode,
			MockFallback: cfg.MockFallback,
		},
	}
	return &GatewayClient{
		cfg:        cfg,
		httpClient: httpClient,
	}
}

// NewGatewayClientWithHTTP constructs a GatewayClient wrapping a custom *http.Client (useful for unit testing).
func NewGatewayClientWithHTTP(cfg *config.Config, httpClient *http.Client) *GatewayClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &GatewayClient{
		cfg:        cfg,
		httpClient: httpClient,
	}
}

// HTTPClient returns the underlying *http.Client.
func (c *GatewayClient) HTTPClient() *http.Client {
	if c.httpClient != nil {
		return c.httpClient
	}
	return http.DefaultClient
}

// Do executes an HTTP request through the Gateway client with optional debug logging.
func (c *GatewayClient) Do(req *http.Request) (*http.Response, error) {
	if c.cfg != nil && c.cfg.DebugMode {
		reqDump, _ := httputil.DumpRequestOut(req, true)
		log.Printf("\n--- GATEWAY REQUEST ---\n%s\n-----------------------\n", string(reqDump))
	}

	cli := c.HTTPClient()
	resp, err := cli.Do(req)
	if err != nil {
		if c.cfg != nil && c.cfg.DebugMode {
			log.Printf("\n--- GATEWAY ERROR ---\n%v\n---------------------\n", err)
		}
		return nil, err
	}

	if c.cfg != nil && c.cfg.DebugMode {
		respDump, _ := httputil.DumpResponse(resp, true)
		log.Printf("\n--- GATEWAY RESPONSE ---\n%s\n------------------------\n", string(respDump))
	}

	return resp, nil
}

// gatewayBaseURL returns the configured Gateway base URL or default http://localhost:8000.
func (c *GatewayClient) gatewayBaseURL() string {
	if c.cfg != nil && c.cfg.GatewayURL != "" {
		return strings.TrimRight(c.cfg.GatewayURL, "/")
	}
	return "http://localhost:8000"
}
