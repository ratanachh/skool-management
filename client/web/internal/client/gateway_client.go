package client

import (
	"bytes"
	"fmt"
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

// MockFallbackAllowed reports whether a failed gateway call may be answered by the mock.
// Only reads may: a write answered by the mock would tell the user it succeeded when
// nothing was saved.
func MockFallbackAllowed(method string) bool {
	return method == http.MethodGet || method == http.MethodHead
}

// GatewayTransport is an http.RoundTripper middleware that intercepts gateway calls
// and forwards them to a local MockHandler when MOCK_API=true, or, for reads only and
// only when MOCK_FALLBACK=true, when the real API Gateway is unreachable/timing out.
type GatewayTransport struct {
	Base         http.RoundTripper
	MockHandler  http.Handler
	MockMode     bool
	MockFallback bool
}

func (t *GatewayTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.roundTrip(req)
	if err == nil {
		recordGatewayNotice(req.Context(), resp)
	}
	return resp, err
}

func (t *GatewayTransport) roundTrip(req *http.Request) (*http.Response, error) {
	if ip := clientIPFrom(req.Context()); ip != "" {
		req = req.Clone(req.Context())
		// A copy, as the transport can still be sending it after the visitor's request has ended.
		req.Header.Set("X-Forwarded-For", strings.Clone(ip))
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
	// A response carrying a notice is the gateway answering on purpose, as during maintenance: mock data
	// would hide that from the user.
	isOfflineOrUnavailable := err != nil || (resp != nil && resp.Header.Get(GatewayNoticeHeader) == "" &&
		(resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable))

	if isOfflineOrUnavailable && t.MockFallback && t.MockHandler != nil && MockFallbackAllowed(req.Method) {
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

// isBinaryContentType returns true if the content-type corresponds to binary or multipart media.
func isBinaryContentType(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if ct == "" {
		return false
	}
	if idx := strings.Index(ct, ";"); idx != -1 {
		ct = strings.TrimSpace(ct[:idx])
	}
	return strings.HasPrefix(ct, "multipart/") ||
		strings.HasPrefix(ct, "image/") ||
		strings.HasPrefix(ct, "video/") ||
		strings.HasPrefix(ct, "audio/") ||
		ct == "application/octet-stream" ||
		ct == "application/pdf" ||
		ct == "application/zip" ||
		ct == "application/gzip" ||
		ct == "application/x-tar"
}

func dumpGatewayRequest(req *http.Request) string {
	if isBinaryContentType(req.Header.Get("Content-Type")) {
		dump, err := httputil.DumpRequestOut(req, false)
		if err != nil {
			return fmt.Sprintf("%s %s (failed to dump request headers: %v)", req.Method, req.URL, err)
		}
		if req.ContentLength > 0 {
			return fmt.Sprintf("%s\r\n[binary content: %d bytes]", strings.TrimRight(string(dump), "\r\n"), req.ContentLength)
		}
		return fmt.Sprintf("%s\r\n[binary content]", strings.TrimRight(string(dump), "\r\n"))
	}
	dump, err := httputil.DumpRequestOut(req, true)
	if err != nil {
		hdrDump, _ := httputil.DumpRequestOut(req, false)
		return string(hdrDump)
	}
	return string(dump)
}

func dumpGatewayResponse(resp *http.Response) string {
	if isBinaryContentType(resp.Header.Get("Content-Type")) {
		dump, err := httputil.DumpResponse(resp, false)
		if err != nil {
			return fmt.Sprintf("HTTP %d (failed to dump response headers: %v)", resp.StatusCode, err)
		}
		if resp.ContentLength > 0 {
			return fmt.Sprintf("%s\r\n[binary content: %d bytes]", strings.TrimRight(string(dump), "\r\n"), resp.ContentLength)
		}
		return fmt.Sprintf("%s\r\n[binary content]", strings.TrimRight(string(dump), "\r\n"))
	}
	dump, err := httputil.DumpResponse(resp, true)
	if err != nil {
		hdrDump, _ := httputil.DumpResponse(resp, false)
		return string(hdrDump)
	}
	return string(dump)
}

// Do executes an HTTP request through the Gateway client with optional debug logging.
func (c *GatewayClient) Do(req *http.Request) (*http.Response, error) {
	if c.cfg != nil && c.cfg.DebugMode {
		log.Printf("\n--- GATEWAY REQUEST ---\n%s\n-----------------------\n", dumpGatewayRequest(req))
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
		log.Printf("\n--- GATEWAY RESPONSE ---\n%s\n------------------------\n", dumpGatewayResponse(resp))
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
