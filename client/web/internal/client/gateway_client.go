package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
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

// redactedMarker replaces every sensitive value in the debug log. It is fixed, so the log tells
// nothing about the value it hides, not even its length.
const redactedMarker = "[REDACTED]"

// isSensitiveHeader reports whether a header carries a credential: Authorization, cookies, and any
// X-*-Token, X-*-Secret or X-*-Key header.
func isSensitiveHeader(name string) bool {
	n := strings.ToLower(name)
	switch n {
	case "authorization", "proxy-authorization", "cookie", "set-cookie":
		return true
	}
	return strings.HasPrefix(n, "x-") &&
		(strings.Contains(n, "token") || strings.Contains(n, "secret") || strings.HasSuffix(n, "-key"))
}

// isSensitiveField reports whether a JSON, form or query field carries a credential: passwords,
// tokens, secrets, one-time codes, and the sign-in "code" and "challenge" of reset and MFA calls.
// Other names ending in code (subject_code, employee_code) are not secrets and stay readable.
func isSensitiveField(name string) bool {
	n := strings.ToLower(name)
	if n == "code" {
		return true
	}
	for _, word := range []string{"password", "token", "secret", "otp", "challenge"} {
		if strings.Contains(n, word) {
			return true
		}
	}
	return false
}

// isSensitiveValue reports whether a string is a credential whatever its field is called: a bearer
// token or an authenticator setup link, which holds the authenticator's secret.
func isSensitiveValue(v string) bool {
	l := strings.ToLower(strings.TrimSpace(v))
	return strings.HasPrefix(l, "bearer ") || strings.HasPrefix(l, "otpauth:")
}

// redactJSON masks sensitive fields at any depth. A sensitive field's number or boolean stays, as
// it cannot hold a credential (min_password_length); anything else under that name is masked.
func redactJSON(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if isSensitiveField(k) {
				switch val.(type) {
				case json.Number, bool, nil:
				default:
					t[k] = redactedMarker
				}
				continue
			}
			t[k] = redactJSON(val)
		}
		return t
	case []any:
		for i := range t {
			t[i] = redactJSON(t[i])
		}
		return t
	case string:
		if isSensitiveValue(t) {
			return redactedMarker
		}
		return t
	default:
		return v
	}
}

// redactForm writes form or query values with the sensitive ones masked, keys in order.
func redactForm(values url.Values) string {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		for _, v := range values[k] {
			if b.Len() > 0 {
				b.WriteByte('&')
			}
			b.WriteString(url.QueryEscape(k))
			b.WriteByte('=')
			if isSensitiveField(k) || isSensitiveValue(v) {
				b.WriteString(redactedMarker)
			} else {
				b.WriteString(url.QueryEscape(v))
			}
		}
	}
	return b.String()
}

// redactBody returns a body as the debug log may show it: JSON objects and arrays and form bodies
// with sensitive fields masked, anything else only by its size.
func redactBody(contentType string, body []byte) string {
	if len(body) == 0 {
		return ""
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err == nil && !dec.More() {
			if out, err := json.Marshal(redactJSON(v)); err == nil {
				return string(out)
			}
		}
	}
	if mediaType, _, err := mime.ParseMediaType(contentType); err == nil && mediaType == "application/x-www-form-urlencoded" {
		if values, err := url.ParseQuery(string(trimmed)); err == nil {
			return redactForm(values)
		}
	}
	return fmt.Sprintf("[body: %d bytes]", len(body))
}

// redactURL returns a URL with the values of sensitive query fields masked.
func redactURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	c := *u
	c.User = nil
	if c.RawQuery != "" {
		values, err := url.ParseQuery(c.RawQuery)
		if err != nil {
			c.RawQuery = redactedMarker
		} else {
			c.RawQuery = redactForm(values)
		}
	}
	return c.String()
}

// redactURLError masks the sensitive query fields in the URL a failed call's error names.
func redactURLError(err error) error {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return err
	}
	shown := redactedMarker
	if u, perr := url.Parse(ue.URL); perr == nil {
		shown = redactURL(u)
	}
	return &url.Error{Op: ue.Op, URL: shown, Err: ue.Err}
}

// writeRedactedHeaders writes headers in order, with the values of sensitive ones masked.
func writeRedactedHeaders(b *strings.Builder, h http.Header) {
	names := make([]string, 0, len(h))
	for name := range h {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		for _, v := range h[name] {
			if isSensitiveHeader(name) {
				v = redactedMarker
			}
			fmt.Fprintf(b, "%s: %s\r\n", name, v)
		}
	}
}

// readBodyForLog reads a body and gives back an unread copy to put in its place.
func readBodyForLog(body io.ReadCloser) ([]byte, io.ReadCloser, error) {
	if body == nil || body == http.NoBody {
		return nil, body, nil
	}
	data, err := io.ReadAll(body)
	_ = body.Close()
	return data, io.NopCloser(bytes.NewReader(data)), err
}

// writeLoggedBody writes a body, or its size for binary content, after the headers.
func writeLoggedBody(b *strings.Builder, contentType string, contentLength int64, data []byte) {
	b.WriteString("\r\n")
	switch {
	case isBinaryContentType(contentType) && contentLength > 0:
		fmt.Fprintf(b, "[binary content: %d bytes]", contentLength)
	case isBinaryContentType(contentType):
		b.WriteString("[binary content]")
	default:
		b.WriteString(redactBody(contentType, data))
	}
}

func dumpGatewayRequest(req *http.Request) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s %s\r\n", req.Method, redactURL(req.URL), req.Proto)
	if req.Host != "" {
		fmt.Fprintf(&b, "Host: %s\r\n", req.Host)
	}
	writeRedactedHeaders(&b, req.Header)
	var data []byte
	if !isBinaryContentType(req.Header.Get("Content-Type")) {
		var err error
		data, req.Body, err = readBodyForLog(req.Body)
		if err != nil {
			return fmt.Sprintf("%s %s (failed to read request body)", req.Method, req.URL.Path)
		}
	}
	writeLoggedBody(&b, req.Header.Get("Content-Type"), req.ContentLength, data)
	return b.String()
}

func dumpGatewayResponse(resp *http.Response) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\r\n", resp.Proto, resp.Status)
	writeRedactedHeaders(&b, resp.Header)
	var data []byte
	if !isBinaryContentType(resp.Header.Get("Content-Type")) {
		var err error
		data, resp.Body, err = readBodyForLog(resp.Body)
		if err != nil {
			return fmt.Sprintf("HTTP %d (failed to read response body)", resp.StatusCode)
		}
	}
	writeLoggedBody(&b, resp.Header.Get("Content-Type"), resp.ContentLength, data)
	return b.String()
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
			log.Printf("\n--- GATEWAY ERROR ---\n%v\n---------------------\n", redactURLError(err))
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
