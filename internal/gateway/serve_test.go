package gateway_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/ratanachh/skool-management/internal/gateway"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
	"github.com/ratanachh/skool-management/pkg/storage"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().String()
}

// waitFor polls cond until it holds, failing the test after a generous deadline. It waits on a state the
// test can observe; it never assumes how long the scheduler takes.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		<-tick.C
	}
}

func accepting(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func TestServe_FinishesInFlightRequestsBeforeReturning(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Get("/slow", func(c *fiber.Ctx) error {
		close(entered)
		<-release
		defer close(finished)
		return c.SendString("done")
	})
	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- gateway.Serve(ctx, app, addr) }()
	waitFor(t, "the gateway accepts connections", func() bool { return accepting(addr) })

	body := make(chan string, 1)
	go func() {
		resp, err := http.Get(fmt.Sprintf("http://%s/slow", addr))
		if err != nil {
			body <- "error: " + err.Error()
			return
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		body <- string(raw)
	}()
	<-entered

	// Stop the gateway while the request is held in its handler, and wait until shutdown has really
	// begun: the listener is closed and new connections are refused.
	cancel()
	waitFor(t, "the gateway stops accepting connections", func() bool { return !accepting(addr) })
	select {
	case err := <-served:
		t.Fatalf("Serve returned (%v) while a request was still in its handler", err)
	default:
	}

	close(release)
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("Serve: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Serve didn't return")
	}
	select {
	case <-finished:
	default:
		t.Error("Serve returned before the in-flight request's handler finished")
	}
	select {
	case got := <-body:
		if got != "done" {
			t.Errorf("in-flight request got %q", got)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the in-flight request got no response")
	}
}

func TestServe_ReportsAListenerFailure(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	if err := gateway.Serve(context.Background(), app, listener.Addr().String()); err == nil {
		t.Error("expected an error for a port already in use")
	}
}

// countingListener counts every byte the server reads from its connections.
type countingListener struct {
	net.Listener
	read atomic.Int64
}

type countingConn struct {
	net.Conn
	read *atomic.Int64
}

func (l *countingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &countingConn{Conn: conn, read: &l.read}, nil
}

func (c *countingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.read.Add(int64(n))
	return n, err
}

// keptFiles stands in for object storage and counts what is stored.
type keptFiles struct {
	storage.Client
	stored atomic.Int64
	bytes  atomic.Int64
	// File bodies opened and closed.
	opened atomic.Int64
	closed atomic.Int64
}

func (k *keptFiles) UploadStream(_ context.Context, bucket string, key string, r io.Reader, _ int64, contentType string) (storage.ObjectInfo, error) {
	n, err := io.Copy(io.Discard, r)
	k.stored.Add(1)
	k.bytes.Add(n)
	return storage.ObjectInfo{Bucket: bucket, Key: key, Size: n, ContentType: contentType}, err
}

// File keys keptFiles serves: generated bodies of a given size, where byte i is byte(i % 251).
const (
	smallFileKey  = "school-1/branding/small.png"
	largeFileKey  = "school-1/branding/large.png"
	brokenFileKey = "school-1/branding/broken.png"
	fileSize      = 10 << 20
)

func (k *keptFiles) StatObject(_ context.Context, bucket string, key string) (storage.ObjectInfo, error) {
	switch key {
	case smallFileKey:
		return storage.ObjectInfo{Bucket: bucket, Key: key, Size: 4096, ContentType: "image/png", ETag: "e1"}, nil
	case largeFileKey, brokenFileKey:
		return storage.ObjectInfo{Bucket: bucket, Key: key, Size: fileSize, ContentType: "image/png", ETag: "e1"}, nil
	}
	return storage.ObjectInfo{}, storage.ErrObjectNotFound
}

func (k *keptFiles) GetObject(_ context.Context, _ string, key string, _ int64, _ int64, _ string) (io.ReadCloser, error) {
	k.opened.Add(1)
	size := int64(fileSize)
	if key == smallFileKey {
		size = 4096
	}
	var body io.Reader = io.LimitReader(&generated{}, size)
	if key == brokenFileKey {
		body = io.MultiReader(io.LimitReader(&generated{}, 1<<20), errorReader{})
	}
	return &closeCounter{Reader: body, closed: &k.closed}, nil
}

// generated is an endless body where byte i is byte(i % 251).
type generated struct{ at int64 }

func (g *generated) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte((g.at + int64(i)) % 251)
	}
	g.at += int64(len(p))
	return len(p), nil
}

type errorReader struct{}

func (errorReader) Read([]byte) (int, error) { return 0, errors.New("storage connection reset") }

type closeCounter struct {
	io.Reader
	closed *atomic.Int64
}

func (c *closeCounter) Close() error {
	c.closed.Add(1)
	return nil
}

// limitedGateway is the real gateway on a real listener, behind a stand-in identity provider.
type limitedGateway struct {
	addr      string
	listener  *countingListener
	files     *keptFiles
	forwarded atomic.Int64
	// lastBody is the length of the last forwarded body.
	lastBody atomic.Int64
	app      *fiber.App
	key      *rsa.PrivateKey
	issuer   string
}

// token is an access token for a user whose name is their role.
func (g *limitedGateway) token(t testing.TB, key *rsa.PrivateKey, role string, life time.Duration) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": g.issuer, "aud": "project", "sub": role, "exp": time.Now().Add(life).Unix()})
	token.Header["kid"] = "kid-1"
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func startLimitedGateway(t testing.TB, uploadSetting int64) *limitedGateway {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	g := &limitedGateway{files: &keptFiles{}, key: key}
	encode := func(v string) string { return base64.StdEncoding.EncodeToString([]byte(v)) }
	identity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/oauth/v2/keys":
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{"use": "sig", "kty": "RSA", "kid": "kid-1", "alg": "RS256",
				"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
		case strings.HasPrefix(r.URL.Path, "/v2/users/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"metadata": []map[string]string{
				{"key": "role", "value": encode(strings.Split(r.URL.Path, "/")[3])}, {"key": "tenant_id", "value": encode("school-1")}}})
		default:
			_, _ = io.WriteString(w, `{"access_token":"test","expires_in":3600}`)
		}
	}))
	t.Cleanup(identity.Close)
	g.issuer = identity.URL
	downstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		if r.Method == http.MethodPost {
			g.forwarded.Add(1)
			g.lastBody.Store(n)
		}
		_, _ = io.WriteString(w, `{"success":true}`)
	}))
	t.Cleanup(downstream.Close)

	machineKey, _ := json.Marshal(map[string]string{"type": "serviceaccount", "keyId": "kid-1", "userId": "gateway",
		"key": string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))})
	keyFile := filepath.Join(t.TempDir(), "key.json")
	if err := os.WriteFile(keyFile, machineKey, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Zitadel.URL = identity.URL
	cfg.Zitadel.ProjectID = "project"
	cfg.Zitadel.MachineKeyPath = keyFile
	cfg.Services.TenantService.URL = downstream.URL
	cfg.Services.AuthService.URL = downstream.URL
	cfg.Services.MemberService.URL = downstream.URL
	cfg.Internal.GatewayIdentityPrivateKey = servicetokentest.PrivateKey
	cfg.Storage.MaxSmallUploadSize = uploadSetting
	g.app = gateway.NewGatewayServerWithStorage(cfg, g.files).SetupRoutes()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g.listener = &countingListener{Listener: ln}
	g.addr = ln.Addr().String()
	go func() { _ = g.app.Listener(g.listener) }()
	t.Cleanup(func() { _ = g.app.ShutdownWithTimeout(time.Second) })
	return g
}

// send writes a request as given, reads one response, and returns it with the bytes the server read.
func (g *limitedGateway) send(t testing.TB, head string, body func(io.Writer)) (*http.Response, string, int64) {
	t.Helper()
	conn, err := net.Dial("tcp", g.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	before := g.listener.read.Load()
	_, _ = io.WriteString(conn, strings.ReplaceAll(head, "\n", "\r\n")+"\r\n\r\n")
	written := make(chan struct{})
	go func() { defer close(written); body(conn) }()
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, nil)
	for err == nil && resp.StatusCode == http.StatusContinue {
		resp, err = http.ReadResponse(reader, nil)
	}
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.Close {
		if _, err := reader.ReadByte(); err == nil {
			t.Error("the connection went on after an answer that closes it")
		}
	}
	_ = conn.Close()
	<-written
	return resp, string(raw), g.listener.read.Load() - before
}

func zeros(n int) func(io.Writer) {
	return func(w io.Writer) { _, _ = w.Write(make([]byte, n)) }
}

// chunks sends count chunks of size bytes each.
func chunks(count int, size int) func(io.Writer) {
	return func(w io.Writer) {
		for range count {
			if _, err := fmt.Fprintf(w, "%x\r\n%s\r\n", size, make([]byte, size)); err != nil {
				return
			}
		}
		_, _ = io.WriteString(w, "0\r\n\r\n")
	}
}

// oneHugeChunk announces more than it sends.
func oneHugeChunk(w io.Writer) {
	_, _ = fmt.Fprintf(w, "%x\r\n%s", 1<<40, make([]byte, 1<<20))
}

const tooLarge = `{"success":false,"error":"Request is too large"}`

func TestServe_ReadsAtMostASmallBodyFromAnUnverifiedCaller(t *testing.T) {
	g := startLimitedGateway(t, 0)
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const big = 2 << 20
	const length = "\nContent-Length: 2097152"
	const chunked = "\nTransfer-Encoding: chunked"
	tests := []struct {
		name string
		head string
		body func(io.Writer)
	}{
		{"public route, declared length", "POST /api/v1/auth/login HTTP/1.1\nHost: a\nContent-Type: application/json" + length, zeros(big)},
		{"refresh, declared length", "POST /api/v1/auth/refresh HTTP/1.1\nHost: a\nContent-Type: application/json" + length, zeros(big)},
		{"protected route, declared length", "POST /api/v1/students HTTP/1.1\nHost: a\nContent-Type: application/json" + length, zeros(big)},
		{"unknown path, no content type", "POST /nowhere HTTP/1.1\nHost: a" + length, zeros(big)},
		{"health probe", "GET /health HTTP/1.1\nHost: a" + length, zeros(big)},
		{"GET with a body", "GET /api/v1/students HTTP/1.1\nHost: a" + length, zeros(big)},
		{"HEAD with a body", "HEAD /api/v1/students HTTP/1.1\nHost: a" + length, zeros(big)},
		{"upload without a token", "POST /api/v1/assets/upload HTTP/1.1\nHost: a\nContent-Type: multipart/form-data; boundary=x" + length, zeros(big)},
		{"multipart, declared length", "POST /api/v1/auth/login HTTP/1.1\nHost: a\nContent-Type: multipart/form-data; boundary=x" + length, zeros(big)},
		{"multipart, chunked", "POST /api/v1/assets/upload HTTP/1.1\nHost: a\nContent-Type: multipart/form-data; boundary=x" + chunked, chunks(512, 4096)},
		{"many small chunks", "POST /api/v1/auth/login HTTP/1.1\nHost: a" + chunked, chunks(200000, 10)},
		{"one huge chunk", "POST /api/v1/auth/login HTTP/1.1\nHost: a" + chunked, oneHugeChunk},
		{"one chunk just over", "POST /api/v1/auth/login HTTP/1.1\nHost: a" + chunked, chunks(1, 64*1024+1)},
		{"one byte over", "POST /api/v1/auth/login HTTP/1.1\nHost: a\nContent-Length: 65537", zeros(65537)},
		{"a length and chunks", "POST /api/v1/auth/login HTTP/1.1\nHost: a" + length + chunked, chunks(512, 4096)},
		{"chunks and a small length", "POST /api/v1/auth/login HTTP/1.1\nHost: a" + chunked + "\nContent-Length: 10", chunks(512, 4096)},
		{"100-continue, declared length", "POST /api/v1/auth/login HTTP/1.1\nHost: a\nExpect: 100-continue" + length, zeros(big)},
		{"100-continue, chunked", "POST /api/v1/auth/login HTTP/1.1\nHost: a\nExpect: 100-continue" + chunked, chunks(512, 4096)},
		{"forged token", "POST /api/v1/assets/upload HTTP/1.1\nHost: a\nAuthorization: Bearer " + g.token(t, otherKey, "SUPER_ADMIN", time.Hour) + length, zeros(big)},
		{"expired token", "POST /api/v1/assets/upload HTTP/1.1\nHost: a\nAuthorization: Bearer " + g.token(t, g.key, "TEACHER", -time.Hour) + length, zeros(big)},
		{"token of a user without a role", "POST /api/v1/assets/upload HTTP/1.1\nHost: a\nAuthorization: Bearer " + g.token(t, g.key, "NOBODY", time.Hour) + length, zeros(big)},
		{"no bearer token", "POST /api/v1/assets/upload HTTP/1.1\nHost: a\nAuthorization: Basic YTpi" + length, zeros(big)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, body, read := g.send(t, tt.head, tt.body)
			// A length together with chunks may be refused as malformed instead.
			if resp.StatusCode != http.StatusRequestEntityTooLarge && !(strings.HasPrefix(tt.name, "a length and") && resp.StatusCode == http.StatusBadRequest) &&
				!(strings.HasPrefix(tt.name, "chunks and") && resp.StatusCode == http.StatusBadRequest) {
				t.Errorf("status %d, want 413", resp.StatusCode)
			}
			if resp.StatusCode == http.StatusRequestEntityTooLarge && !strings.HasPrefix(tt.head, "HEAD") && body != tooLarge {
				t.Errorf("answered %q", body)
			}
			if !resp.Close {
				t.Error("the connection stays open")
			}
			most := int64(64*1024 + 8*1024) // the headers and one read buffer
			if tt.name == "many small chunks" {
				most += 64 * 1024 // five bytes around each ten, which are read but not kept
			}
			if read > most {
				t.Errorf("read %d bytes of the request", read)
			}
		})
	}
	if g.forwarded.Load() != 0 || g.files.stored.Load() != 0 {
		t.Errorf("forwarded %d and stored %d of the refused requests", g.forwarded.Load(), g.files.stored.Load())
	}
	// The next connection works, up to the limit.
	for _, n := range []int{10, 16 * 1024} {
		resp, body, _ := g.send(t, fmt.Sprintf("POST /api/v1/auth/login HTTP/1.1\nHost: a\nContent-Type: application/json\nConnection: close\nContent-Length: %d", n), zeros(n))
		if resp.StatusCode != http.StatusOK || g.lastBody.Load() != int64(n) {
			t.Errorf("a body of %d bytes: %d %s, %d forwarded", n, resp.StatusCode, body, g.lastBody.Load())
		}
	}
}

func TestServe_LimitOfAVerifiedCallerDependsOnThePathAndRole(t *testing.T) {
	const setting = 3 << 20
	g := startLimitedGateway(t, setting)
	const form = "--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.png\"\r\n\r\n\x89PNG\r\n\x1a\n"
	const end = "\r\n--x--\r\n"
	tests := []struct {
		name  string
		line  string
		role  string
		bytes int
		ok    bool
	}{
		{"json at the limit", "POST /api/v1/students", "STUDENT", 1 << 20, true},
		{"json over the limit", "POST /api/v1/students", "SCHOOL_ADMIN", 1<<20 + 1, false},
		{"upload at the setting, teacher", "POST /api/v1/assets/upload", "TEACHER", setting, true},
		{"upload at the setting, school admin", "POST /api/v1/assets/upload", "SCHOOL_ADMIN", setting, true},
		{"upload with a query", "POST /api/v1/assets/upload?x=1", "SCHOOL_ADMIN", setting, true},
		{"upload one byte over", "POST /api/v1/assets/upload", "TEACHER", setting + 1, false},
		{"upload, student", "POST /api/v1/assets/upload", "STUDENT", setting, false},
		{"upload, parent", "POST /api/v1/assets/upload", "PARENT", setting, false},
		{"other method", "PUT /api/v1/assets/upload", "TEACHER", setting, false},
		{"other case", "POST /api/v1/Assets/upload", "TEACHER", setting, false},
		{"trailing slash", "POST /api/v1/assets/upload/", "TEACHER", setting, false},
		{"encoded path", "POST /api/v1/assets/%75pload", "TEACHER", setting, false},
		{"absolute form", "POST http://a/api/v1/assets/upload", "TEACHER", setting, false},
		{"double slash", "POST //api/v1/assets/upload", "TEACHER", setting, false},
		{"dot segment", "POST /api/v1/assets/./upload", "TEACHER", setting, false},
		{"longer path", "POST /api/v1/assets/upload/presign", "TEACHER", setting, false},
		{"query naming the upload", "POST /api/v1/students?/api/v1/assets/upload", "TEACHER", setting, false},
	}
	for _, tt := range tests {
		for _, transfer := range []string{"length", "chunked"} {
			t.Run(tt.name+", "+transfer, func(t *testing.T) {
				token := g.token(t, g.key, tt.role, time.Hour)
				payload := make([]byte, tt.bytes)
				copy(payload, form)
				copy(payload[len(payload)-len(end):], end)
				forwarded, stored := g.forwarded.Load(), g.files.stored.Load()
				contentType := "multipart/form-data; boundary=x"
				if strings.Contains(tt.name, "json") {
					contentType = "application/json"
				}
				head := tt.line + " HTTP/1.1\nHost: a\nConnection: close\nContent-Type: " + contentType + "\nAuthorization: Bearer " + token
				var resp *http.Response
				var body string
				var read int64
				if transfer == "length" {
					resp, body, read = g.send(t, fmt.Sprintf("%s\nContent-Length: %d", head, len(payload)), func(w io.Writer) { _, _ = w.Write(payload) })
				} else {
					resp, body, read = g.send(t, head+"\nTransfer-Encoding: chunked", func(w io.Writer) {
						for rest := payload; len(rest) > 0; {
							n := min(4096, len(rest))
							if _, err := fmt.Fprintf(w, "%x\r\n%s\r\n", n, rest[:n]); err != nil {
								return
							}
							rest = rest[n:]
						}
						_, _ = io.WriteString(w, "0\r\n\r\n")
					})
				}
				done := g.forwarded.Load() > forwarded || g.files.stored.Load() > stored
				if tt.ok {
					if !done || resp.StatusCode >= 300 {
						t.Errorf("%d %s, handled %v", resp.StatusCode, body, done)
					}
					return
				}
				if resp.StatusCode != http.StatusRequestEntityTooLarge || body != tooLarge || done {
					t.Errorf("%d %s, handled %v, want 413", resp.StatusCode, body, done)
				}
				limit := int64(1<<20 + 16*1024)
				if tt.name == "upload one byte over" {
					limit = setting + 16*1024
				}
				// Chunk sizes and line ends are read as well.
				if read > limit+limit/256 {
					t.Errorf("read %d bytes", read)
				}
			})
		}
	}
}

// The limit is decided for each request, not for its connection.
func TestServe_ALargerLimitEndsWithItsRequest(t *testing.T) {
	g := startLimitedGateway(t, 0)
	conn, err := net.Dial("tcp", g.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	var form bytes.Buffer
	w := multipart.NewWriter(&form)
	part, _ := w.CreateFormFile("file", "a.png")
	_, _ = part.Write(append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 5<<20)...))
	_ = w.Close()
	_, _ = fmt.Fprintf(conn, "POST /api/v1/assets/upload HTTP/1.1\r\nHost: a\r\nAuthorization: Bearer %s\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n", g.token(t, g.key, "TEACHER", time.Hour), w.FormDataContentType(), form.Len())
	// The next request is pipelined behind the upload.
	go func() {
		_, _ = conn.Write(form.Bytes())
		_, _ = fmt.Fprintf(conn, "POST /api/v1/auth/login HTTP/1.1\r\nHost: a\r\nContent-Length: 2097152\r\n\r\n%s", make([]byte, 2<<20))
	}()
	reader := bufio.NewReader(conn)
	first, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, first.Body)
	second, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.StatusCode != http.StatusCreated || second.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("answered %d then %d, want 201 then 413", first.StatusCode, second.StatusCode)
	}
	if read := g.listener.read.Load(); read > int64(form.Len())+80*1024 {
		t.Errorf("read %d bytes of the two requests", read)
	}
}

// slowly sends the body a byte at a time until it is all sent or the server ends the connection.
func slowly(conn net.Conn, body []byte, over time.Duration) {
	const steps = 40
	for i := range steps {
		if _, err := conn.Write(body[len(body)*i/steps : len(body)*(i+1)/steps]); err != nil {
			return
		}
		time.Sleep(over / steps)
	}
}

func TestServe_SlowRequestsEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the read timeouts")
	}
	g := startLimitedGateway(t, 0)
	ended := func(t *testing.T, request string) {
		t.Helper()
		conn, err := net.Dial("tcp", g.addr)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		start := time.Now()
		_, _ = io.WriteString(conn, request)
		_ = conn.SetReadDeadline(start.Add(30 * time.Second))
		_, err = io.Copy(io.Discard, conn)
		if took := time.Since(start); err != nil && strings.Contains(err.Error(), "i/o timeout") || took < 14*time.Second || took > 22*time.Second {
			t.Errorf("ended after %v: %v, want about 15 s", took, err)
		}
	}
	t.Run("group", func(t *testing.T) {
		t.Run("headers", func(t *testing.T) { t.Parallel(); ended(t, "POST /api/v1/auth/login HTTP/1.1\r\nHost: a\r\n") })
		t.Run("body", func(t *testing.T) {
			t.Parallel()
			ended(t, "POST /api/v1/auth/login HTTP/1.1\r\nHost: a\r\nContent-Length: 1000\r\n\r\nx")
		})
		t.Run("verified body that is no upload", func(t *testing.T) {
			t.Parallel()
			ended(t, "POST /api/v1/students HTTP/1.1\r\nHost: a\r\nAuthorization: Bearer "+g.token(t, g.key, "TEACHER", time.Hour)+"\r\nContent-Length: 900000\r\n\r\nx")
		})
		t.Run("an upload gets longer, and the request after it does not", func(t *testing.T) {
			t.Parallel()
			conn, err := net.Dial("tcp", g.addr)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			body := append([]byte("--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.png\"\r\n\r\n\x89PNG\r\n\x1a\n"), make([]byte, 100*1024)...)
			body = append(body, "\r\n--x--\r\n"...)
			_, _ = fmt.Fprintf(conn, "POST /api/v1/assets/upload HTTP/1.1\r\nHost: a\r\nAuthorization: Bearer %s\r\nContent-Type: multipart/form-data; boundary=x\r\nContent-Length: %d\r\n\r\n", g.token(t, g.key, "TEACHER", time.Hour), len(body))
			slowly(conn, body, 18*time.Second)
			reader := bufio.NewReader(conn)
			resp, err := http.ReadResponse(reader, nil)
			if err != nil || resp.StatusCode != http.StatusCreated {
				t.Fatalf("a slow upload: %v %v", resp, err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			start := time.Now()
			_, _ = io.WriteString(conn, "POST /api/v1/auth/login HTTP/1.1\r\nHost: a\r\nContent-Length: 1000\r\n\r\nx")
			_ = conn.SetReadDeadline(start.Add(30 * time.Second))
			_, _ = io.Copy(io.Discard, reader)
			if took := time.Since(start); took > 22*time.Second {
				t.Errorf("the next request ended after %v, want about 15 s", took)
			}
		})
	})
}

func TestServe_RefusesConnectionsOverTheLimitAndRecovers(t *testing.T) {
	g := startLimitedGateway(t, 0)
	want := g.app.Config().Concurrency
	if want != 2048 {
		t.Fatalf("the gateway serves %d connections at once, want 2048", want)
	}
	var open []net.Conn
	defer func() {
		for _, conn := range open {
			_ = conn.Close()
		}
	}()
	for range want {
		conn, err := net.Dial("tcp", g.addr)
		if err != nil {
			t.Skipf("this machine does not allow %d connections: %v", want, err)
		}
		open = append(open, conn)
	}
	waitFor(t, "every connection is served", func() bool { return g.app.Server().GetOpenConnectionsCount() >= int32(want) })
	ask := func() int {
		conn, err := net.Dial("tcp", g.addr)
		if err != nil {
			return 0
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.WriteString(conn, "GET /health HTTP/1.1\r\nHost: a\r\nConnection: close\r\n\r\n")
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			return 0
		}
		return resp.StatusCode
	}
	if got := ask(); got == http.StatusOK {
		t.Errorf("a connection over the limit was served")
	}
	for _, conn := range open[:10] {
		_ = conn.Close()
	}
	waitFor(t, "a free connection is served", func() bool { return ask() == http.StatusOK })
}

// Many verifications at once, next to ordinary requests, share no state.
func TestServe_ConcurrentLargeRequestsGetTheirOwnLimit(t *testing.T) {
	g := startLimitedGateway(t, 0)
	token := g.token(t, g.key, "STUDENT", time.Hour)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 10 {
				body := make([]byte, 500*1024)
				for _, authorization := range []string{"Bearer " + token, "Bearer forged"} {
					req, _ := http.NewRequest(http.MethodPost, "http://"+g.addr+"/api/v1/students", bytes.NewReader(body))
					req.Header.Set("Authorization", authorization)
					req.Header.Set("Content-Type", "application/json")
					resp, err := http.DefaultClient.Do(req)
					if err != nil {
						if authorization == "Bearer forged" {
							continue // the answer may be lost when the server closes while the body is sent
						}
						t.Error(err)
						return
					}
					resp.Body.Close()
					if want := authorization != "Bearer forged"; (resp.StatusCode == http.StatusOK) != want {
						t.Errorf("%s: %d", authorization[:8], resp.StatusCode)
					}
				}
			}
		})
	}
	wg.Wait()
}

// fileURL is the address of a public file on the gateway.
func (g *limitedGateway) fileURL(key string) string {
	return "http://" + g.addr + "/api/v1/assets/public/" + key
}

// waitClosed waits until every opened file body was closed.
func (g *limitedGateway) waitClosed(t *testing.T) {
	t.Helper()
	waitFor(t, "every file body closed", func() bool { return g.files.opened.Load() == g.files.closed.Load() })
}

// heapInUse is the live heap after a collection.
func heapInUse() uint64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapInuse
}

// Clients that read nothing of a 10 MB file hold no copy of it: the gateway's heap stays within a
// small bound of idle, the clients over an address's share are told to come back, and when they go
// every body is closed and their slots serve the next clients.
func TestServe_FileAnswersAreStreamedToClientsThatReadNothing(t *testing.T) {
	g := startLimitedGateway(t, 0)
	const readers = 32 // one address's share
	idle := heapInUse()

	conns := make([]net.Conn, 0, readers)
	for range readers {
		conn, err := net.Dial("tcp", g.addr)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, conn)
		if _, err := io.WriteString(conn, "GET /api/v1/assets/public/"+largeFileKey+" HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "every file opened", func() bool { return g.files.opened.Load() == readers })
	time.Sleep(200 * time.Millisecond) // let the writes fill the socket buffers
	if grown := int64(heapInUse()) - int64(idle); grown > 32<<20 {
		t.Errorf("heap grew by %d MB with %d readers of a 10 MB file, want at most 32 MB", grown>>20, readers)
	}

	resp, err := http.Get(g.fileURL(smallFileKey))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") != "5" {
		t.Errorf("a reader over the share: %d, Retry-After %q; want 503 and 5", resp.StatusCode, resp.Header.Get("Retry-After"))
	}

	for _, conn := range conns {
		_ = conn.Close()
	}
	g.waitClosed(t)
	waitFor(t, "slots given back", func() bool {
		resp, err := http.Get(g.fileURL(smallFileKey))
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode == http.StatusOK
	})
}

// A 10 MB file arrives whole and byte-identical over a real connection, long after its handler
// returned.
func TestServe_AFileArrivesWhole(t *testing.T) {
	g := startLimitedGateway(t, 0)
	resp, err := http.Get(g.fileURL(largeFileKey))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := io.ReadAll(io.LimitReader(&generated{}, fileSize))
	if resp.StatusCode != http.StatusOK || !bytes.Equal(got, want) {
		t.Fatalf("status %d, %d bytes; want 200 and the %d stored bytes", resp.StatusCode, len(got), fileSize)
	}
	g.waitClosed(t)
}

// Storage failing after the headers cuts the connection: the client sees an error, never a short
// file that looks complete.
func TestServe_AFileCutByStorageIsNeverComplete(t *testing.T) {
	g := startLimitedGateway(t, 0)
	resp, err := http.Get(g.fileURL(brokenFileKey))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	n, err := io.Copy(io.Discard, resp.Body)
	if err == nil {
		t.Fatalf("a cut file read as complete: %d of %d bytes", n, fileSize)
	}
	g.waitClosed(t)
}
