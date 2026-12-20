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
	"unicode"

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

		log.Printf("[MOCK FALLBACK] Gateway call to %s %s failed (err: %s); forwarding to MockHandler",
			req.Method, redactURL(&url.URL{Path: req.URL.Path}), redactErrorText(err, req.URL))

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
			MockMode:     cfg.ServesMockData(),
			MockFallback: cfg.FallsBackToMockData(),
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

// normalizeName lower-cases a header or field name and drops "_", "-" and spaces, so refreshToken,
// refresh_token and Refresh-Token match alike.
func normalizeName(name string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '_', '-', ' ':
			return -1
		}
		return unicode.ToLower(r)
	}, name)
}

// sensitiveNameParts are the parts of a normalised name that mark it as holding a credential.
var sensitiveNameParts = []string{
	"password", "passwd", "pwd", "token", "secret", "otp", "challenge",
	"apikey", "privatekey", "accesskey", "authorization", "cookie", "session",
}

// hasSensitiveNamePart reports whether normalised text holds one of sensitiveNameParts.
func hasSensitiveNamePart(normalized string) bool {
	for _, part := range sensitiveNameParts {
		if strings.Contains(normalized, part) {
			return true
		}
	}
	return false
}

// isSensitiveHeader reports whether a header carries a credential: Authorization, cookies, and any
// X- header whose name is a sensitive field name or ends in -key.
func isSensitiveHeader(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	switch n {
	case "authorization", "proxy-authorization", "cookie", "set-cookie":
		return true
	}
	return strings.HasPrefix(n, "x-") && (isSensitiveField(n[2:]) || strings.HasSuffix(n, "-key"))
}

// isURLHeader reports whether a header holds a URL, which is logged with its sensitive parts masked.
func isURLHeader(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return n == "location" || n == "content-location"
}

// isSensitiveField reports whether a JSON, form or query field carries a credential: passwords,
// tokens, secrets, keys, sessions, one-time codes, the sign-in "code" and "challenge" of reset
// and MFA calls, and a push subscription's endpoint and keys. Other names ending in code (subject_code, employee_code) are not secrets.
func isSensitiveField(name string) bool {
	n := normalizeName(name)
	return n == "code" || pushSubscriptionFields[n] || hasSensitiveNamePart(n)
}

// pushSubscriptionFields are the parts of a Web Push subscription: its endpoint is a capability URL
// anyone could push to, and its keys encrypt the messages.
var pushSubscriptionFields = map[string]bool{"endpoint": true, "p256dh": true, "auth": true}

// isSensitiveValue reports whether a string is a credential whatever its field is called: a bearer
// token, an authenticator setup link, which holds the authenticator's secret, or a signed token.
func isSensitiveValue(v string) bool {
	t := strings.TrimSpace(v)
	l := strings.ToLower(t)
	return strings.HasPrefix(l, "bearer ") || strings.HasPrefix(l, "otpauth:") || looksLikeSignedToken(t)
}

// Token shapes. A JWT or a signed link token is base64url parts joined by dots; an opaque token is
// one long base64url run. An id or a file name (a UUID, "logo.png", "v1.2.3") has a short or
// non-base64url part, or lacks the mix of upper case, lower case and digits a random token has.
const (
	// signedTokenPartMin: dotted base64url text whose every part is this long is a signed token.
	signedTokenPartMin = 16
	// shortSignedTokenPartMin and shortSignedTokenMin: dotted text with shorter parts is a signed
	// token when every part is at least shortSignedTokenPartMin long, the whole at least
	// shortSignedTokenMin, and it mixes upper case, lower case and digits.
	shortSignedTokenPartMin = 8
	shortSignedTokenMin     = 24
	// opaqueTokenMin: a dotless path segment this long that mixes upper case, lower case and digits
	// is an opaque token.
	opaqueTokenMin = 32
)

// isBase64URL reports whether s is non-empty and only base64url characters.
func isBase64URL(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// mixesCaseAndDigits reports whether s holds an upper-case letter, a lower-case letter and a digit,
// as random base64url text of some length does and words, slugs and hex or UUID ids do not.
func mixesCaseAndDigits(s string) bool {
	var upper, lower, digit bool
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			upper = true
		case r >= 'a' && r <= 'z':
			lower = true
		case r >= '0' && r <= '9':
			digit = true
		}
	}
	return upper && lower && digit
}

// looksLikeSignedToken reports whether s is two or more base64url parts joined by dots, as a JWT
// or a signed link token is: every part at least signedTokenPartMin long; or a JWT (three parts,
// the first an encoded JSON object, "eyJ"); or shorter parts that read as random (see the limits).
func looksLikeSignedToken(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) < 2 {
		return false
	}
	shortest := len(s)
	for _, part := range parts {
		if !isBase64URL(part) {
			return false
		}
		shortest = min(shortest, len(part))
	}
	switch {
	case shortest >= signedTokenPartMin:
		return true
	case len(parts) == 3 && strings.HasPrefix(s, "eyJ"):
		return true
	default:
		return shortest >= shortSignedTokenPartMin && len(s) >= shortSignedTokenMin && mixesCaseAndDigits(s)
	}
}

// looksLikeOpaqueToken reports whether s is a dotless random token: at least opaqueTokenMin
// base64url characters mixing upper case, lower case and digits.
func looksLikeOpaqueToken(s string) bool {
	return len(s) >= opaqueTokenMin && isBase64URL(s) && mixesCaseAndDigits(s)
}

// isTokenPathSegment reports whether an unescaped URL path segment is a signed or opaque token.
func isTokenPathSegment(seg string) bool {
	return looksLikeSignedToken(seg) || looksLikeOpaqueToken(seg)
}

// containsSensitiveValue reports whether text holds a bearer token, an authenticator setup link or
// a signed token anywhere in it, such as in JSON text that is not parsed.
func containsSensitiveValue(text string) bool {
	l := strings.ToLower(text)
	if strings.Contains(l, "bearer ") || strings.Contains(l, "otpauth:") {
		return true
	}
	words := strings.FieldsFunc(text, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.')
	})
	for _, w := range words {
		if looksLikeSignedToken(strings.Trim(w, ".")) {
			return true
		}
	}
	return false
}

// Limits for JSON held inside a JSON string: deeper or bigger, the string is not parsed.
const (
	maxEmbeddedJSONDepth = 3
	maxEmbeddedJSONBytes = 64 << 10
)

// redactJSON masks sensitive fields at any depth. A sensitive field's number or boolean stays, as
// it cannot hold a credential (min_password_length); anything else under that name is masked.
// depth counts the JSON strings this value sits inside.
func redactJSON(v any, depth int) any {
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
			t[k] = redactJSON(val, depth)
		}
		return t
	case []any:
		for i := range t {
			t[i] = redactJSON(t[i], depth)
		}
		return t
	case string:
		if isSensitiveValue(t) {
			return redactedMarker
		}
		return redactEmbeddedJSON(t, depth)
	default:
		return v
	}
}

// redactEmbeddedJSON redacts a JSON object or array held in a string. One it cannot parse within
// the limits is masked whole if it names a sensitive field or holds a sensitive value, else kept.
func redactEmbeddedJSON(s string, depth int) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return s
	}
	if depth < maxEmbeddedJSONDepth && len(trimmed) <= maxEmbeddedJSONBytes {
		if v, ok := decodeJSON([]byte(trimmed)); ok {
			if out, err := json.Marshal(redactJSON(v, depth+1)); err == nil {
				return string(out)
			}
		}
	}
	if hasSensitiveNamePart(normalizeName(trimmed)) || strings.Contains(strings.ToLower(trimmed), `"code"`) ||
		containsSensitiveValue(trimmed) {
		return redactedMarker
	}
	return s
}

// decodeJSON decodes exactly one JSON value, keeping numbers as written.
func decodeJSON(data []byte) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil || dec.More() {
		return nil, false
	}
	return v, true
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
		if v, ok := decodeJSON(trimmed); ok {
			if out, err := json.Marshal(redactJSON(v, 0)); err == nil {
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

// redactURL returns a URL with the values of sensitive query fields and any path segment that is a
// signed or opaque token masked. No gateway route carries a credential in its path today; a token in
// a path is masked all the same.
func redactURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	if u.Opaque != "" {
		return u.Scheme + ":" + redactedMarker
	}
	var b strings.Builder
	if u.Scheme != "" {
		b.WriteString(u.Scheme)
		b.WriteString("://")
	}
	b.WriteString(u.Host)
	b.WriteString(redactPath(u))
	if u.RawQuery != "" {
		b.WriteByte('?')
		if values, err := url.ParseQuery(u.RawQuery); err != nil {
			b.WriteString(redactedMarker)
		} else {
			b.WriteString(redactForm(values))
		}
	}
	return b.String()
}

// redactPath returns a URL's escaped path with every segment that is a token masked.
func redactPath(u *url.URL) string {
	segments := strings.Split(u.EscapedPath(), "/")
	for i, seg := range segments {
		if unescaped, err := url.PathUnescape(seg); err != nil || isTokenPathSegment(unescaped) {
			segments[i] = redactedMarker
		}
	}
	return strings.Join(segments, "/")
}

// redactRawURL masks the sensitive parts of a URL given as text; text that is not a URL is masked.
func redactRawURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return redactedMarker
	}
	return redactURL(u)
}

// redactErrorText returns an error's text for a log, with the sensitive parts of the request URL
// masked wherever the error names it, wrapped or not.
func redactErrorText(err error, u *url.URL) string {
	if err == nil {
		return "<nil>"
	}
	text := redactURLError(err).Error()
	if u != nil {
		masked := redactURL(u)
		for _, shown := range []string{u.String(), u.Redacted()} {
			text = strings.ReplaceAll(text, shown, masked)
		}
		if u.RawQuery != "" {
			text = strings.ReplaceAll(text, u.RawQuery, redactedMarker)
		}
		for _, seg := range strings.Split(u.EscapedPath(), "/") {
			if unescaped, perr := url.PathUnescape(seg); perr == nil && isTokenPathSegment(unescaped) {
				text = strings.ReplaceAll(text, seg, redactedMarker)
				text = strings.ReplaceAll(text, unescaped, redactedMarker)
			}
		}
	}
	return text
}

// redactURLError masks the sensitive query fields in the URL a failed call's error names.
func redactURLError(err error) error {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return err
	}
	return &url.Error{Op: ue.Op, URL: redactRawURL(ue.URL), Err: ue.Err}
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
			switch {
			case isSensitiveHeader(name):
				v = redactedMarker
			case isURLHeader(name):
				v = redactRawURL(v)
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
			return fmt.Sprintf("%s %s (failed to read request body)", req.Method, redactPath(req.URL))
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
			log.Printf("\n--- GATEWAY ERROR ---\n%s\n---------------------\n", redactErrorText(err, req.URL))
		}
		// A failed call's error names its URL; callers may log it.
		return nil, redactURLError(err)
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
