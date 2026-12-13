package handler_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/valyala/fasthttp"
)

// tokenCheck stands in for the token validator.
type tokenCheck func(ctx context.Context, token string) (*iamclaims.TokenClaims, error)

func (f tokenCheck) ValidateToken(ctx context.Context, token string) (*iamclaims.TokenClaims, error) {
	return f(ctx, token)
}

func acceptAs(role string) tokenCheck {
	return func(context.Context, string) (*iamclaims.TokenClaims, error) {
		return &iamclaims.TokenClaims{UserID: "u", Roles: []string{role}}, nil
	}
}

// headersOf builds the headers of a request with a body of length bytes, or a chunked one for -1.
func headersOf(method string, uri string, length int, authorization string) *fasthttp.RequestHeader {
	h := &fasthttp.RequestHeader{}
	h.SetMethod(method)
	h.SetRequestURI(uri)
	h.SetContentLength(length)
	if authorization != "" {
		h.Set("Authorization", authorization)
	}
	return h
}

func TestBodyLimit_GrantsByTokenRoleAndPath(t *testing.T) {
	refuse := tokenCheck(func(context.Context, string) (*iamclaims.TokenClaims, error) { return nil, errors.New("refused") })
	const upload = "/api/v1/assets/upload"
	tests := []struct {
		name    string
		check   tokenCheck
		method  string
		uri     string
		length  int
		token   string
		want    int
		timeout time.Duration
	}{
		{"small body", refuse, "POST", upload, 64 << 10, "Bearer t", 64 << 10, 0},
		{"no token", acceptAs("TEACHER"), "POST", upload, 64<<10 + 1, "", 64 << 10, 0},
		{"refused token", refuse, "POST", upload, 64<<10 + 1, "Bearer t", 64 << 10, 0},
		{"chunked, refused", refuse, "POST", upload, -1, "Bearer t", 64 << 10, 0},
		{"chunked, accepted", acceptAs("STUDENT"), "POST", "/api/v1/x", -1, "Bearer t", 1 << 20, 0},
		{"accepted without a role", acceptAs(""), "POST", upload, 1 << 20, "Bearer t", 64 << 10, 0},
		{"teacher upload", acceptAs("TEACHER"), "POST", upload, 1 << 20, "Bearer t", 5 << 20, time.Minute},
		{"super admin upload, chunked", acceptAs("SUPER_ADMIN"), "POST", upload + "?a=b", -1, "Bearer t", 5 << 20, time.Minute},
		{"student upload", acceptAs("STUDENT"), "POST", upload, 1 << 20, "Bearer t", 1 << 20, 0},
		{"parent upload", acceptAs("PARENT"), "POST", upload, 1 << 20, "Bearer t", 1 << 20, 0},
		{"other method", acceptAs("TEACHER"), "PUT", upload, 1 << 20, "Bearer t", 1 << 20, 0},
		{"other path", acceptAs("TEACHER"), "POST", upload + "/", 1 << 20, "Bearer t", 1 << 20, 0},
		{"other case", acceptAs("TEACHER"), "POST", "/API/v1/assets/upload", 1 << 20, "Bearer t", 1 << 20, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := handler.NewBodyLimit(service.NewAuthService(tt.check), 5<<20)(headersOf(tt.method, tt.uri, tt.length, tt.token))
			if got.MaxRequestBodySize != tt.want || got.ReadTimeout != tt.timeout || got.WriteTimeout != 0 {
				t.Errorf("granted %+v, want %d and %v", got, tt.want, tt.timeout)
			}
		})
	}
}

// The hook keeps the ceiling by itself, whatever the gateway passes to it.
func TestBodyLimit_UploadCeilingHoldsForEverySetting(t *testing.T) {
	for setting, want := range map[int64]int{32 << 20: 10 << 20, 10<<20 + 1: 10 << 20, 10 << 20: 10 << 20, 1: 1, 0: 10 << 20, -1: 10 << 20, 1 << 62: 10 << 20} {
		got := handler.NewBodyLimit(service.NewAuthService(acceptAs("TEACHER")), setting)(headersOf("POST", "/api/v1/assets/upload", 1<<20, "Bearer t"))
		if got.MaxRequestBodySize != want {
			t.Errorf("setting %d grants %d, want %d", setting, got.MaxRequestBodySize, want)
		}
	}
}

// What the hook passes on is a copy: the header's memory is reused by the requests that follow.
func TestBodyLimit_KeepsNothingOfTheRequest(t *testing.T) {
	var kept string
	limit := handler.NewBodyLimit(service.NewAuthService(tokenCheck(func(_ context.Context, token string) (*iamclaims.TokenClaims, error) {
		kept = token
		return nil, errors.New("refused")
	})), 0)
	h := headersOf("POST", "/", 1<<20, "Bearer first")
	limit(h)
	h.Set("Authorization", "Bearer other")
	if kept != "Bearer first" {
		t.Errorf("the token became %q", kept)
	}
}

func TestBodyLimit_NeverWaitsForAVerificationSlot(t *testing.T) {
	release := make(chan struct{})
	var inside atomic.Int32
	limit := handler.NewBodyLimit(service.NewAuthService(tokenCheck(func(context.Context, string) (*iamclaims.TokenClaims, error) {
		if inside.Add(1) <= 16 {
			<-release // outside the context, as a key fetch under the verifier's lock is
		}
		return &iamclaims.TokenClaims{UserID: "u", Roles: []string{"TEACHER"}}, nil
	})), 0)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() { limit(headersOf("POST", "/x", 1<<20, "Bearer t")) })
	}
	for deadline := time.Now().Add(10 * time.Second); inside.Load() < 16; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("not every slot was taken")
		}
	}
	start := time.Now()
	for range 200 {
		if got := limit(headersOf("POST", "/x", 1<<20, "Bearer t")); got.MaxRequestBodySize != 64<<10 {
			t.Fatalf("granted %d with every slot taken", got.MaxRequestBodySize)
		}
		limit(headersOf("POST", "/x", 10, "Bearer t"))
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("400 requests waited %v with every slot taken", took)
	}
	close(release)
	wg.Wait()
	if got := limit(headersOf("POST", "/x", 1<<20, "Bearer t")); got.MaxRequestBodySize != 1<<20 {
		t.Errorf("granted %d after the slots came back", got.MaxRequestBodySize)
	}
}

func TestBodyLimit_SlotsComeBack(t *testing.T) {
	outcomes := map[string]func(ctx context.Context) (*iamclaims.TokenClaims, error){
		"success": func(context.Context) (*iamclaims.TokenClaims, error) {
			return &iamclaims.TokenClaims{UserID: "u", Roles: []string{"TEACHER"}}, nil
		},
		"refusal": func(context.Context) (*iamclaims.TokenClaims, error) { return nil, errors.New("refused") },
		"timeout": func(ctx context.Context) (*iamclaims.TokenClaims, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
		"panic": func(context.Context) (*iamclaims.TokenClaims, error) { panic("fault") },
	}
	for name, outcome := range outcomes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var fault atomic.Bool
			fault.Store(true)
			limit := handler.NewBodyLimitWithTimeout(service.NewAuthService(tokenCheck(func(ctx context.Context, _ string) (*iamclaims.TokenClaims, error) {
				if fault.Load() {
					return outcome(ctx)
				}
				return &iamclaims.TokenClaims{UserID: "u", Roles: []string{"TEACHER"}}, nil
			})), 0, 25*time.Millisecond)
			start := time.Now()
			var wg sync.WaitGroup
			for range 16 {
				wg.Go(func() {
					if got := limit(headersOf("POST", "/x", 1<<20, "Bearer t")); name != "success" && got.MaxRequestBodySize != 64<<10 {
						t.Errorf("granted %d", got.MaxRequestBodySize)
					}
				})
			}
			wg.Wait()
			if took := time.Since(start); took > time.Second {
				t.Errorf("a verification took %v, want at most 1s", took)
			}
			fault.Store(false)
			if got := limit(headersOf("POST", "/x", 1<<20, "Bearer t")); got.MaxRequestBodySize != 1<<20 {
				t.Errorf("granted %d afterwards, so a slot was lost", got.MaxRequestBodySize)
			}
		})
	}
}

// A panic in the hook, and one while answering an error, end neither the process nor the next request.
func TestBodyLimit_PanicsDoNotEndTheProcess(t *testing.T) {
	encoder := func(v any) ([]byte, error) { panic("fault") }
	app := fiber.New(fiber.Config{DisableStartupMessage: true, BodyLimit: 64 << 10, ErrorHandler: handler.ErrorHandler, JSONEncoder: encoder})
	app.Server().HeaderReceived = handler.NewBodyLimit(service.NewAuthService(tokenCheck(func(context.Context, string) (*iamclaims.TokenClaims, error) { panic("fault") })), 0)
	app.Post("/", func(c *fiber.Ctx) error { return c.SendString("ok") })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	defer func() { _ = app.Shutdown() }()
	for _, tt := range []struct{ size, want int }{{64<<10 + 1, http.StatusInternalServerError}, {10, http.StatusOK}} {
		if got := postStatus(t, ln.Addr().String(), "/", "Authorization: Bearer t", tt.size, tt.size <= 64<<10); got != tt.want {
			t.Errorf("a body of %d bytes: %d, want %d", tt.size, got, tt.want)
		}
	}
}

// postStatus posts a body of size bytes on a new connection and returns the status the server
// answered. With sendBody false only the headers go out: a server that refuses the declared
// Content-Length answers and closes without reading the body, so a client still writing it races
// that close and fails with "broken pipe" or "connection reset by peer" before it reads the answer.
func postStatus(t *testing.T, addr string, path string, header string, size int, sendBody bool) int {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	head := fmt.Sprintf("POST %s HTTP/1.1\r\nHost: %s\r\n%s\r\nAccept: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", path, addr, header, size)
	if sendBody {
		head += strings.Repeat("x", size)
	}
	if _, err := conn.Write([]byte(head)); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestErrorHandler_ChangesOnlyTooLarge(t *testing.T) {
	for err, want := range map[error]string{
		fiber.ErrRequestEntityTooLarge: `413 {"success":false,"error":"Request is too large"}`,
		fiber.ErrRequestTimeout:        "408 Request Timeout",
		errors.New("plain"):            "500 plain",
	} {
		app := fiber.New()
		ctx := app.AcquireCtx(&fasthttp.RequestCtx{})
		if e := handler.ErrorHandler(ctx, err); e != nil {
			t.Fatal(e)
		}
		if got := fmt.Sprintf("%d %s", ctx.Response().StatusCode(), ctx.Response().Body()); got != want {
			t.Errorf("%v: %s, want %s", err, got, want)
		}
		app.ReleaseCtx(ctx)
	}
}

// A file answer may take AssetWriteTimeout to send, however its path is written, and keeps it when
// deciding the body limit panics; every other request keeps the server's own limit.
func TestBodyLimit_FileAnswersGetTheirOwnWriteLimit(t *testing.T) {
	panicking := tokenCheck(func(context.Context, string) (*iamclaims.TokenClaims, error) { panic("fault") })
	tests := []struct {
		name   string
		method string
		uri    string
		check  tokenCheck
		token  string
		length int
		want   time.Duration
	}{
		{name: "public file", method: "GET", uri: "/api/v1/assets/public/school-1/branding/logo.png", want: handler.AssetWriteTimeout},
		{name: "private file", method: "GET", uri: "/api/v1/assets/private/school-1/docs/a.pdf", want: handler.AssetWriteTimeout},
		{name: "HEAD of a file", method: "HEAD", uri: "/api/v1/assets/public/logo.png", want: handler.AssetWriteTimeout},
		{name: "path in another case", method: "GET", uri: "/API/V1/Assets/Public/logo.png", want: handler.AssetWriteTimeout},
		{name: "encoded path", method: "GET", uri: "/api/v1/%61ssets/private/x", want: handler.AssetWriteTimeout},
		{name: "doubled slashes", method: "GET", uri: "//api//v1/assets//public/x", want: handler.AssetWriteTimeout},
		{name: "dot segments", method: "GET", uri: "/api/v1/x/../assets/public/x", want: handler.AssetWriteTimeout},
		{name: "absolute form", method: "GET", uri: "http://gateway/api/v1/assets/public/x", want: handler.AssetWriteTimeout},
		{name: "with a query", method: "GET", uri: "/api/v1/assets/public/x?v=1", want: handler.AssetWriteTimeout},
		{name: "verified caller", method: "GET", uri: "/api/v1/assets/private/x", check: acceptAs("TEACHER"), token: "Bearer t", length: 1 << 20, want: handler.AssetWriteTimeout},
		{name: "panic while verifying", method: "GET", uri: "/api/v1/assets/private/x", check: panicking, token: "Bearer t", length: 1 << 20, want: handler.AssetWriteTimeout},
		{name: "upload", method: "POST", uri: "/api/v1/assets/upload", want: 0},
		{name: "presign download", method: "POST", uri: "/api/v1/assets/private/presign-download", want: 0},
		{name: "delete", method: "DELETE", uri: "/api/v1/assets/private/x", want: 0},
		{name: "asset prefix only", method: "GET", uri: "/api/v1/assets/publicity", want: 0},
		{name: "other route", method: "GET", uri: "/api/v1/students", want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check := tt.check
			if check == nil {
				check = acceptAs("TEACHER")
			}
			got := handler.NewBodyLimit(service.NewAuthService(check), 0)(headersOf(tt.method, tt.uri, tt.length, tt.token))
			if got.WriteTimeout != tt.want {
				t.Errorf("WriteTimeout = %v, want %v", got.WriteTimeout, tt.want)
			}
		})
	}
}

// endlessBody is a file that never ends; it records when the server gave up on it.
type endlessBody struct {
	closed chan time.Time
}

func (b *endlessBody) Read(p []byte) (int, error) { return len(p), nil }

func (b *endlessBody) Close() error {
	select {
	case b.closed <- time.Now():
	default:
	}
	return nil
}

// A client that reads nothing is cut when its answer's write limit ends: a file at the file limit,
// anything else at the server's. The file limit ends with its request: the next one on the same
// connection has the server's limit again.
func TestBodyLimit_WriteLimitCutsAStalledReaderAndEndsWithItsRequest(t *testing.T) {
	const serverLimit, fileLimit = 300 * time.Millisecond, 1500 * time.Millisecond
	defer handler.SetAssetWriteTimeout(fileLimit)()
	app := fiber.New(fiber.Config{DisableStartupMessage: true, WriteTimeout: serverLimit})
	app.Server().HeaderReceived = handler.NewBodyLimit(service.NewAuthService(acceptAs("TEACHER")), 0)
	bodies := make(chan *endlessBody, 4)
	endless := func(c *fiber.Ctx) error {
		if c.Query("small") != "" {
			return c.SendString("small")
		}
		body := &endlessBody{closed: make(chan time.Time, 1)}
		bodies <- body
		c.Response().SetBodyStream(body, -1)
		return nil
	}
	app.Get("/api/v1/assets/public/*", endless)
	app.Get("/api/v1/other", endless)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	defer func() { _ = app.Shutdown() }()

	// stall asks for path on conn, reads nothing and returns how long the server wrote.
	stall := func(conn net.Conn, path string) time.Duration {
		t.Helper()
		start := time.Now()
		if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: x\r\n\r\n", path); err != nil {
			t.Fatal(err)
		}
		body := <-bodies
		select {
		case closed := <-body.closed:
			return closed.Sub(start)
		case <-time.After(10 * time.Second):
			t.Fatal("the stalled answer was never cut")
			return 0
		}
	}
	dial := func() net.Conn {
		conn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}

	if took := stall(dial(), "/api/v1/assets/public/x"); took < fileLimit-100*time.Millisecond {
		t.Errorf("a stalled file was cut after %v, want about %v", took, fileLimit)
	}
	if took := stall(dial(), "/api/v1/other"); took >= fileLimit-100*time.Millisecond {
		t.Errorf("a stalled other answer was cut after %v, want about %v", took, serverLimit)
	}

	conn := dial()
	if _, err := io.WriteString(conn, "GET /api/v1/assets/public/x?small=1 HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if took := stall(conn, "/api/v1/other"); took >= fileLimit-100*time.Millisecond {
		t.Errorf("after a file on the same connection, a stalled answer was cut after %v, want about %v", took, serverLimit)
	}
}
