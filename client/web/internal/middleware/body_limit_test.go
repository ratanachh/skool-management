package middleware_test

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
	"github.com/valyala/fasthttp"
)

type profileFunc func(ctx context.Context, token string) (*domain.UserAccount, error)

func (f profileFunc) FetchProfile(ctx context.Context, token string) (*domain.UserAccount, error) {
	return f(ctx, token)
}

func accepted(context.Context, string) (*domain.UserAccount, error) {
	return &domain.UserAccount{}, nil
}

func refused(context.Context, string) (*domain.UserAccount, error) {
	return nil, errors.New("refused")
}

func tokenOf(role string) string {
	encode := base64.RawURLEncoding.EncodeToString
	return encode([]byte(`{"alg":"RS256"}`)) + "." + encode(fmt.Appendf(nil, `{"sub":"u","role":%q,"exp":%d}`, role, time.Now().Add(time.Hour).Unix())) + ".x"
}

// headersOf builds the headers of a request with a body of length bytes, or a chunked one for -1.
func headersOf(method string, uri string, length int, token string) *fasthttp.RequestHeader {
	h := &fasthttp.RequestHeader{}
	h.SetMethod(method)
	h.SetRequestURI(uri)
	h.SetContentLength(length)
	if token != "" {
		h.Set("Cookie", "skool_lang=km; access_token="+token)
	}
	return h
}

func TestBodyLimit_GrantsWhatTheGatewayAccepted(t *testing.T) {
	const logo = "/admin/settings/logo"
	const logoLimit = 2<<20 + 64<<10
	admin := tokenOf("SCHOOL_ADMIN")
	tests := []struct {
		name    string
		gateway profileFunc
		mocked  bool
		method  string
		uri     string
		length  int
		token   string
		want    int
		timeout time.Duration
	}{
		{"small form", accepted, false, "POST", logo, 96 << 10, admin, 96 << 10, 0},
		{"no session", accepted, false, "POST", logo, 1 << 20, "", 96 << 10, 0},
		{"refused session", refused, false, "POST", logo, 1 << 20, admin, 96 << 10, 0},
		{"refused session, chunked", refused, false, "POST", logo, -1, admin, 96 << 10, 0},
		{"accepted session", accepted, false, "POST", "/teacher/lessons", 200 << 10, tokenOf("TEACHER"), 256 << 10, 0},
		{"accepted session, chunked", accepted, false, "POST", "/teacher/lessons", -1, tokenOf("TEACHER"), 256 << 10, 0},
		{"logo", accepted, false, "POST", logo, 1 << 20, admin, logoLimit, time.Minute},
		{"logo with a query", accepted, false, "POST", logo + "?x=1", -1, admin, logoLimit, time.Minute},
		{"logo, other spelling of the role", accepted, false, "POST", logo, 1 << 20, tokenOf("admin"), logoLimit, time.Minute},
		{"logo, student", accepted, false, "POST", logo, 1 << 20, tokenOf("STUDENT"), 256 << 10, 0},
		{"logo, teacher", accepted, false, "POST", logo, 1 << 20, tokenOf("TEACHER"), 256 << 10, 0},
		{"logo, super admin", accepted, false, "POST", logo, 1 << 20, tokenOf("SUPER_ADMIN"), 256 << 10, 0},
		{"logo, no role", accepted, false, "POST", logo, 1 << 20, tokenOf(""), 256 << 10, 0},
		{"logo, unreadable session", accepted, false, "POST", logo, 1 << 20, "x", 256 << 10, 0},
		{"logo, other method", accepted, false, "PUT", logo, 1 << 20, admin, 256 << 10, 0},
		{"page before sign-in", accepted, false, "POST", "/login", 9 << 10, admin, 8 << 10, 0},
		{"page before sign-in, chunked", accepted, false, "POST", "/register/parent", -1, admin, 8 << 10, 0},
		{"name of a group only", accepted, false, "POST", "/admin", 9 << 10, admin, 8 << 10, 0},
		{"longer name than a group", accepted, false, "POST", "/administration/x", 9 << 10, admin, 8 << 10, 0},
		{"group in another case", accepted, false, "POST", "/Admin/x", 9 << 10, admin, 8 << 10, 0},
		{"dots", accepted, false, "POST", "/admin/../login", 9 << 10, admin, 8 << 10, 0},
		{"double slash", accepted, false, "POST", "//login", 9 << 10, admin, 8 << 10, 0},
		{"double slash inside", accepted, false, "POST", "/admin//x", 9 << 10, admin, 8 << 10, 0},
		{"backslash", accepted, false, "POST", "/admin/\\x", 9 << 10, admin, 8 << 10, 0},
		{"encoded dots", accepted, false, "POST", "/admin/%2e%2e/login", 9 << 10, admin, 8 << 10, 0},
		{"query naming a group", accepted, false, "POST", "/login?/admin/x", 9 << 10, admin, 8 << 10, 0},
		{"group, no session", accepted, false, "POST", "/superadmin/x", 2 << 20, "", 96 << 10, 0},
		{"proxy, no session", accepted, false, "POST", "/api/v1/x", 2 << 20, "", 96 << 10, 0},
		{"proxy, accepted session", accepted, false, "POST", "/api/v1/x", 2 << 20, admin, 256 << 10, 0},
		{"proxy, other version", accepted, false, "POST", "/api/v2/x", 9 << 10, admin, 8 << 10, 0},
		{"logo, trailing slash", accepted, false, "POST", logo + "/", 1 << 20, admin, 256 << 10, 0},
		{"logo, other case", accepted, false, "POST", "/admin/settings/Logo", 1 << 20, admin, 256 << 10, 0},
		{"logo, encoded", accepted, false, "POST", "/admin/settings/%6cogo", 1 << 20, admin, 8 << 10, 0},
		{"logo, absolute", accepted, false, "POST", "http://a" + logo, 1 << 20, admin, 8 << 10, 0},
		{"logo, mock data", accepted, true, "POST", logo, 1 << 20, admin, 256 << 10, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := middleware.NewBodyLimit(tt.gateway, tt.mocked)(headersOf(tt.method, tt.uri, tt.length, tt.token))
			if got.MaxRequestBodySize != tt.want || got.ReadTimeout != tt.timeout || got.WriteTimeout != 0 {
				t.Errorf("granted %+v, want %d and %v", got, tt.want, tt.timeout)
			}
		})
	}
}

func TestBodyLimit_NeverWaitsForAVerificationSlot(t *testing.T) {
	release := make(chan struct{})
	var inside atomic.Int32
	limit := middleware.NewBodyLimit(profileFunc(func(context.Context, string) (*domain.UserAccount, error) {
		if inside.Add(1) <= 16 {
			<-release
		}
		return &domain.UserAccount{}, nil
	}), false)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() { limit(headersOf("POST", "/admin/x", 1<<20, "t")) })
	}
	for deadline := time.Now().Add(10 * time.Second); inside.Load() < 16; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("not every slot was taken")
		}
	}
	start := time.Now()
	for range 200 {
		if got := limit(headersOf("POST", "/admin/x", 1<<20, "t")); got.MaxRequestBodySize != 96<<10 {
			t.Fatalf("granted %d with every slot taken", got.MaxRequestBodySize)
		}
		limit(headersOf("POST", "/admin/x", 10, "t"))
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("400 requests waited %v with every slot taken", took)
	}
	close(release)
	wg.Wait()
	if got := limit(headersOf("POST", "/admin/x", 1<<20, "t")); got.MaxRequestBodySize != 256<<10 {
		t.Errorf("granted %d after the slots came back", got.MaxRequestBodySize)
	}
}

func TestBodyLimit_SlotsComeBack(t *testing.T) {
	for name, outcome := range map[string]profileFunc{
		"success": accepted,
		"refusal": refused,
		"timeout": func(context.Context, string) (*domain.UserAccount, error) {
			time.Sleep(50 * time.Millisecond)
			return nil, context.DeadlineExceeded
		},
		"panic": func(context.Context, string) (*domain.UserAccount, error) { panic("fault") },
	} {
		t.Run(name, func(t *testing.T) {
			var fault atomic.Bool
			fault.Store(true)
			limit := middleware.NewBodyLimit(profileFunc(func(ctx context.Context, token string) (*domain.UserAccount, error) {
				if fault.Load() {
					return outcome(ctx, token)
				}
				return &domain.UserAccount{}, nil
			}), false)
			var wg sync.WaitGroup
			for range 16 {
				wg.Go(func() {
					if got := limit(headersOf("POST", "/admin/x", 1<<20, "t")); name != "success" && got.MaxRequestBodySize != 96<<10 {
						t.Errorf("granted %d", got.MaxRequestBodySize)
					}
				})
			}
			wg.Wait()
			fault.Store(false)
			if got := limit(headersOf("POST", "/admin/x", 1<<20, "t")); got.MaxRequestBodySize != 256<<10 {
				t.Errorf("granted %d afterwards, so a slot was lost", got.MaxRequestBodySize)
			}
		})
	}
}

// A panic in the hook, and one while answering an error, end neither the process nor the next request.
func TestBodyLimit_PanicsDoNotEndTheProcess(t *testing.T) {
	encoder := func(v any) ([]byte, error) { panic("fault") }
	app := fiber.New(fiber.Config{DisableStartupMessage: true, BodyLimit: 96 << 10, ErrorHandler: middleware.ErrorHandler, JSONEncoder: encoder})
	app.Server().HeaderReceived = middleware.NewBodyLimit(profileFunc(func(context.Context, string) (*domain.UserAccount, error) { panic("fault") }), false)
	app.Post("/admin/x", func(c *fiber.Ctx) error { return c.SendString("ok") })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	defer func() { _ = app.Shutdown() }()
	for _, tt := range []struct{ size, want int }{{96<<10 + 1, http.StatusInternalServerError}, {10, http.StatusOK}} {
		if got := postStatus(t, ln.Addr().String(), "/admin/x", "Cookie: access_token=t", tt.size, tt.size <= 96<<10); got != tt.want {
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

// Every Content-Encoding header counts: the one that decodes the body is not the one shown first.
func TestRefuseContentEncoding(t *testing.T) {
	for _, tt := range []struct {
		headers []string
		refused bool
	}{
		{nil, false}, {[]string{""}, false}, {[]string{"identity"}, false}, {[]string{"", "identity"}, false},
		{[]string{"gzip"}, true}, {[]string{"x-gzip"}, true}, {[]string{"deflate"}, true}, {[]string{"br"}, true},
		{[]string{"brotli"}, true}, {[]string{"zstd"}, true}, {[]string{"unknown"}, true}, {[]string{"GZIP"}, true},
		{[]string{"Identity"}, true}, {[]string{"identity, gzip"}, true}, {[]string{"gzip, identity"}, true}, {[]string{"\tgzip"}, true},
		{[]string{"identity", "gzip"}, true}, {[]string{"gzip", "identity"}, true}, {[]string{"", "gzip"}, true}, {[]string{"gzip", ""}, true},
		{[]string{"", "br"}, true}, {[]string{"identity", "deflate"}, true}, {[]string{"identity", "", "gzip"}, true},
	} {
		for _, name := range []string{"Content-Encoding", "content-encoding", "CONTENT-ENCODING"} {
			t.Run(fmt.Sprintf("%s %q", name, tt.headers), func(t *testing.T) {
				reached := false
				app := fiber.New()
				app.Use(middleware.RefuseContentEncoding)
				app.Post("/", func(c *fiber.Ctx) error { reached = true; return c.Send(c.Body()) })
				raw := "POST / HTTP/1.1\r\nHost: a\r\nContent-Length: 2\r\n"
				for _, value := range tt.headers {
					raw += name + ":" + value + "\r\n"
				}
				var ctx fasthttp.RequestCtx
				if err := ctx.Request.Read(bufio.NewReader(strings.NewReader(raw + "\r\nhi"))); err != nil {
					t.Fatal(err)
				}
				app.Handler()(&ctx)
				if status := ctx.Response.StatusCode(); (status == http.StatusUnsupportedMediaType) != tt.refused || reached == tt.refused {
					t.Errorf("%d, handler reached: %v", status, reached)
				}
			})
		}
	}
}

// A refusal is a fixed translated text with nothing from the request in it. Only a page's htmx form
// gets the headers that show it beside the form; an API caller gets JSON.
func TestErrorHandler_AnswersInTheCallersForm(t *testing.T) {
	const en, km = "too large to send", "ធំពេក"
	tests := []struct {
		name   string
		path   string
		header map[string]string
		want   string
		htmx   bool
		json   bool
	}{
		{"browser", "/login", nil, en, false, false},
		{"browser, km", "/login", map[string]string{"Cookie": "skool_lang=km"}, km, false, false},
		{"htmx", "/login", map[string]string{"HX-Request": "true"}, en, true, false},
		{"htmx, km", "/login", map[string]string{"HX-Request": "true", "Cookie": "skool_lang=km"}, km, true, false},
		{"api", "/api/v1/auth/login", map[string]string{"HX-Request": "true"}, `{"error":"Request is too large","success":false}`, false, true},
		{"json", "/login", map[string]string{"HX-Request": "true", "Accept": "application/json"}, `{"error":"Request is too large","success":false}`, false, true},
		{"unknown language", "/login?<marker>", map[string]string{"HX-Request": "true", "Cookie": "skool_lang=<marker>", "Referer": "<marker>"}, en, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			var fctx fasthttp.RequestCtx
			fctx.Request.SetRequestURI(tt.path)
			for k, v := range tt.header {
				fctx.Request.Header.Set(k, v)
			}
			ctx := app.AcquireCtx(&fctx)
			defer app.ReleaseCtx(ctx)
			if err := middleware.ErrorHandler(ctx, fiber.ErrRequestEntityTooLarge); err != nil {
				t.Fatal(err)
			}
			body := string(fctx.Response.Body())
			retarget, reswap := string(fctx.Response.Header.Peek("HX-Retarget")), string(fctx.Response.Header.Peek("HX-Reswap"))
			if fctx.Response.StatusCode() != http.StatusRequestEntityTooLarge || !strings.Contains(body, tt.want) || strings.Contains(body, "marker") {
				t.Errorf("%d %s", fctx.Response.StatusCode(), body)
			}
			if tt.htmx != (retarget == "body" && reswap == "beforeend") || !tt.htmx && retarget+reswap != "" {
				t.Errorf("htmx headers %q %q", retarget, reswap)
			}
			if contentType := string(fctx.Response.Header.ContentType()); strings.HasPrefix(contentType, "application/json") != tt.json {
				t.Errorf("content type %s", contentType)
			}
			if strings.Contains(body, "MB") || strings.Contains(body, "KB") {
				t.Errorf("the message names a size: %s", body)
			}
		})
	}
}

func TestErrorHandler_LeavesOtherErrorsAsTheyAre(t *testing.T) {
	app := fiber.New()
	var fctx fasthttp.RequestCtx
	ctx := app.AcquireCtx(&fctx)
	defer app.ReleaseCtx(ctx)
	if err := middleware.ErrorHandler(ctx, fiber.NewError(http.StatusTeapot, "short")); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%d %s", fctx.Response.StatusCode(), fctx.Response.Body()); got != "418 short" {
		t.Errorf("answered %s", got)
	}
}

// askForm sends a raw request to an app with CheckForm in front, and reports the status and whether the
// handler was reached. The handler answers every path.
func askForm(t *testing.T, mockMode bool, raw string) (int, bool) {
	t.Helper()
	reached := false
	app := fiber.New(fiber.Config{DisablePreParseMultipartForm: true})
	app.Use(middleware.CheckForm(mockMode))
	app.All("/*", func(c *fiber.Ctx) error { reached = true; return nil })
	var ctx fasthttp.RequestCtx
	r := bufio.NewReader(strings.NewReader(raw))
	if err := ctx.Request.Header.Read(r); err != nil {
		t.Fatal(err)
	}
	if err := ctx.Request.ContinueReadBody(r, 0, false); err != nil {
		t.Fatal(err)
	}
	app.Handler()(&ctx)
	return ctx.Response.StatusCode(), reached
}

func formRequest(method string, path string, contentType string, body string) string {
	return fmt.Sprintf("%s %s HTTP/1.1\r\nHost: a\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n%s", method, path, contentType, len(body), body)
}

func TestCheckForm_ByContentType(t *testing.T) {
	const form, multipart, logo = "application/x-www-form-urlencoded", "multipart/form-data; boundary=x", "/admin/settings/logo"
	for _, tt := range []struct {
		method      string
		path        string
		contentType string
		mock        bool
		want        int
	}{
		{"POST", "/login", form, false, 200},
		{"POST", "/login", form + "; charset=utf-8", false, 200},
		{"POST", "/login", "  " + form + " ", false, 200},
		{"POST", "/login", form + "x", false, 415},
		{"POST", "/login", "Application/x-www-form-urlencoded", false, 415},
		{"POST", "/login", "APPLICATION/X-WWW-FORM-URLENCODED", false, 415},
		{"POST", "/login", "", false, 415},
		{"POST", "/login", "; " + form, false, 415},
		{"POST", "/login", "text/plain", false, 415},
		{"POST", "/login", "application/json", false, 415},
		{"POST", "/login", "application/xml", false, 415},
		{"POST", "/login", "text/xml", false, 415},
		{"POST", "/login", multipart, false, 415},
		{"GET", "/login", multipart, false, 415},
		{"GET", "/login", "text/plain", false, 415},
		{"DELETE", "/admin/x", "application/json", false, 415},
		{"PUT", "/superadmin/settings", "application/json", false, 415},
		{"POST", logo, multipart, false, 200},
		{"POST", logo + "/", multipart, false, 200},
		{"POST", "/Admin/Settings/LOGO", multipart, false, 200},
		{"POST", logo, "Multipart/form-data; boundary=x", false, 415},
		{"POST", logo, "multipart/form-datax; boundary=x", false, 415},
		{"POST", logo, form, false, 200},
		{"POST", logo, "application/json", false, 415},
		{"PUT", logo, multipart, false, 415},
		{"GET", logo, multipart, false, 415},
		{"POST", logo + "/x", multipart, false, 415},
		{"POST", logo + "x", multipart, false, 415},
		{"POST", "/admin/settings", multipart, false, 415},
		{"POST", "/admin/settings/%6cogo", multipart, false, 415},
		{"POST", "/api/v1/students", "application/json", false, 200},
		{"POST", "/api/v1/assets/upload", multipart, false, 200},
		{"POST", "/api/v1", "application/json", false, 415},
		{"POST", "/API/v1/students", "application/json", false, 415},
		{"POST", "/api/v1x/students", "application/json", false, 415},
		{"POST", "/api/v1/students", "application/json", true, 415},
	} {
		status, reached := askForm(t, tt.mock, formRequest(tt.method, tt.path, tt.contentType, "a=b"))
		if status != tt.want || reached != (tt.want == 200) {
			t.Errorf("%s %s %q mock %v: %d, reached %v, want %d", tt.method, tt.path, tt.contentType, tt.mock, status, reached, tt.want)
		}
	}
	for _, raw := range []string{"GET /login HTTP/1.1\r\nHost: a\r\n\r\n", "POST /logout HTTP/1.1\r\nHost: a\r\nContent-Length: 0\r\n\r\n"} {
		if status, reached := askForm(t, false, raw); status != 200 || !reached {
			t.Errorf("without a body: %d", status)
		}
	}
	// fasthttp keeps the last of two types, and so does everything that reads it.
	two := "POST /login HTTP/1.1\r\nHost: a\r\nContent-Type: %s\r\nContent-Type: %s\r\nContent-Length: 1\r\n\r\na"
	if status, _ := askForm(t, false, fmt.Sprintf(two, multipart, form)); status != 200 {
		t.Errorf("form last: %d", status)
	}
	if status, _ := askForm(t, false, fmt.Sprintf(two, form, multipart)); status != 415 {
		t.Errorf("multipart last: %d", status)
	}
}

// The larger count needs the path the router uses and the path as sent to say "behind sign-in".
func TestCheckForm_BoundsTheNumberOfFields(t *testing.T) {
	for path, limit := range map[string]int{
		"/login": 100, "/register/parent": 100, "/reset-password": 100, "/": 100, "/admin": 100, "/Admin/x": 100, "/admin//x": 100,
		"/admin/../login": 100, "/admin/%2e%2e/login": 100, "//admin/x": 100, "/admin/\\x": 100, "/login?/admin/x": 100, "http://a/admin/x": 100,
		"/admin/settings": 1000, "/admin/settings?x=%2F..": 1000, "/teacher/x": 1000, "/student/x": 1000, "/parent/x": 1000, "/superadmin/x": 1000,
		"/admin/settings/logo": 1000, "/api/v1": 100,
	} {
		for _, chunked := range []bool{false, true} {
			for n, want := range map[int]int{limit: 200, limit + 1: 413} {
				body := strings.Repeat("a&", n-1) + "a"
				raw := formRequest("POST", path, "application/x-www-form-urlencoded", body)
				if chunked {
					raw = fmt.Sprintf("POST %s HTTP/1.1\r\nHost: a\r\nContent-Type: application/x-www-form-urlencoded\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\n0\r\n\r\n", path, len(body), body)
				}
				if status, reached := askForm(t, false, raw); status != want || reached != (want == 200) {
					t.Errorf("%s with %d fields, chunked %v: %d, want %d", path, n, chunked, status, want)
				}
			}
		}
	}
}

// A form of many small fields is refused before it is parsed, measured by what the request allocates.
func TestCheckForm_AllocatesNothingForFields(t *testing.T) {
	app := fiber.New(fiber.Config{DisablePreParseMultipartForm: true})
	app.Use(middleware.CheckForm(false))
	app.Post("/*", func(c *fiber.Ctx) error { _ = c.FormValue("z"); return nil })
	for _, path := range []string{"/login", "/admin/x"} {
		for _, contentType := range []string{"application/x-www-form-urlencoded", "application/x-www-form-urlencodedx"} {
			var ctx fasthttp.RequestCtx
			ctx.Request.Header.SetMethod("POST")
			ctx.Request.SetRequestURI(path)
			ctx.Request.Header.SetContentType(contentType)
			ctx.Request.SetBodyString(strings.Repeat("a&", 48<<10))
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			app.Handler()(&ctx)
			runtime.ReadMemStats(&after)
			if used := after.TotalAlloc - before.TotalAlloc; ctx.Response.StatusCode() < 400 || used > 256<<10 {
				t.Errorf("%s %s: %d, %d bytes allocated", path, contentType, ctx.Response.StatusCode(), used)
			}
		}
	}
}

// publicFields are all the fields of the forms before sign-in, with how many bytes each may have.
var publicFields = map[string]int{
	"password": 1024, "new_password": 1024, "confirm_password": 1024, "token": 2048, "subdomain": 253, "tenant": 253,
	"email": 320, "username": 320, "first_name": 320, "last_name": 320, "admission_number": 320, "date_of_birth": 320,
	"user_id": 320, "code": 320, "unknown": 320, "Password": 320, "": 320,
}

// A field too long to be real is refused before sign-in wherever it is sent, before anything looks it up
// or writes it again.
func TestCheckForm_BoundsFieldsBeforeSignIn(t *testing.T) {
	const form = "application/x-www-form-urlencoded"
	withQuery := func(method string, query string) string {
		return method + " /login?" + query + " HTTP/1.1\r\nHost: a\r\n\r\n"
	}
	for name, limit := range publicFields {
		for size, want := range map[int]int{limit: 200, limit + 1: 413} {
			khmer := strings.Repeat("ក", size/3) + strings.Repeat("a", size%3)
			for _, value := range []string{strings.Repeat("a", size), strings.Repeat("<", size), strings.Repeat("%27", size), strings.Repeat("%01", size), url.QueryEscape(khmer)} {
				pair := name + "=" + value
				requests := map[string]string{
					"body":            formRequest("POST", "/login", form, pair),
					"second of two":   formRequest("POST", "/login", form, name+"=a&x=y&"+pair),
					"put":             formRequest("PUT", "/login", form, pair),
					"patch":           formRequest("PATCH", "/login", form, pair),
					"delete":          formRequest("DELETE", "/login", form, pair),
					"get with a body": formRequest("GET", "/login", form, pair),
					"query, no body":  "POST /login?" + pair + " HTTP/1.1\r\nHost: a\r\n\r\n",
					"query, empty":    "POST /login?" + pair + " HTTP/1.1\r\nHost: a\r\nContent-Length: 0\r\n\r\n",
					"query, chunked":  "POST /login?" + pair + " HTTP/1.1\r\nHost: a\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n",
					"query and body":  formRequest("POST", "/login?"+pair, form, "a=b"),
					"second in query": withQuery("POST", name+"=a&"+pair),
					"query, put":      withQuery("PUT", pair),
					"query, patch":    withQuery("PATCH", pair),
					"query, delete":   withQuery("DELETE", pair),
					"query, get body": formRequest("GET", "/login?"+pair, form, "a=b"),
					"unusual path":    formRequest("POST", "/admin/../login", form, pair),
					"mixed case":      formRequest("POST", "/LOGIN", form, pair),
				}
				for where, raw := range requests {
					if head, body, _ := strings.Cut(raw, "\r\n\r\n"); len(head) > 3900 || len(body) > 8<<10 {
						continue // more than the header or body a visitor may send
					}
					if status, reached := askForm(t, false, raw); status != want || reached != (want == 200) {
						t.Errorf("%q of %d bytes, %s: %d, reached %v, want %d", name, size, where, status, reached, want)
					}
				}
			}
		}
	}
	encodedName := "pass%77ord=" + strings.Repeat("a", 1024)
	if status, _ := askForm(t, false, formRequest("POST", "/login", form, encodedName)); status != 200 {
		t.Errorf("a password under an encoded name: %d", status)
	}
	encodedName += "a"
	if status, _ := askForm(t, false, formRequest("POST", "/login?"+encodedName, form, "a=b")); status != 413 {
		t.Errorf("one byte over under an encoded name: %d", status)
	}
	for size, want := range map[int]int{64: 200, 65: 413} {
		name := strings.Repeat("n", size) + "=1"
		for _, raw := range []string{formRequest("POST", "/login", form, name), withQuery("POST", name)} {
			if status, _ := askForm(t, false, raw); status != want {
				t.Errorf("a name of %d bytes: %d, want %d", size, status, want)
			}
		}
	}
	long := strings.Repeat("a", 3000)
	for what, raw := range map[string]string{
		"a page with a long address":  withQuery("GET", "token="+long),
		"head":                        withQuery("HEAD", "hint="+long),
		"behind sign-in":              formRequest("POST", "/admin/settings", form, "text="+long),
		"query behind sign-in":        formRequest("POST", "/admin/settings?text="+long, form, "a=b"),
		"the proxy":                   formRequest("POST", "/api/v1/auth/login", "application/json", long),
		"query of the proxy":          formRequest("POST", "/api/v1/auth/login?a="+long, "application/json", "{}"),
		"many pairs, the proxy":       formRequest("GET", "/api/v1/x?"+strings.Repeat("a&", 900), "application/json", ""),
		"largest registration, Khmer": formRequest("POST", "/register/parent/confirm", form, "subdomain=a&token="+strings.Repeat("a", 1640)+"&first_name="+url.QueryEscape(strings.Repeat("ស", 100))+"&last_name="+url.QueryEscape(strings.Repeat("ក", 100))+"&password="+url.QueryEscape(strings.Repeat("ម", 341))),
		"longest real address":        formRequest("POST", "/forgot-password", form, "email="+strings.Repeat("a", 254)),
		"renewal, empty body":         "POST /api/auth/refresh HTTP/1.1\r\nHost: a\r\n\r\n",
		"a hundred fields":            formRequest("POST", "/register/parent/confirm", form, strings.Repeat("a=&", 99)),
	} {
		if status, reached := askForm(t, false, raw); status != 200 || !reached {
			t.Errorf("%s: %d", what, status)
		}
	}
	if status, _ := askForm(t, true, formRequest("POST", "/api/v1/auth/login", form, "email="+long)); status != 413 {
		t.Errorf("mock data answers in the gateway's place: %d", status)
	}
}

func TestCheckForm_BoundsTheQueryBeforeSignIn(t *testing.T) {
	for pairs, want := range map[int]int{100: 200, 101: 413, 1500: 413} {
		query := strings.Repeat("&", pairs-1)
		for _, method := range []string{"GET", "HEAD", "POST", "PUT"} {
			for path, wanted := range map[string]int{"/login": want, "/": want, "/set-lang": want, "/admin/../login": want, "/admin/settings": 200, "/api/v1/x": 200} {
				if status, reached := askForm(t, false, method+" "+path+"?"+query+" HTTP/1.1\r\nHost: a\r\n\r\n"); status != wanted || reached != (wanted == 200) {
					t.Errorf("%s %s with %d pairs: %d, want %d", method, path, pairs, status, wanted)
				}
			}
		}
	}
}

// The school a visitor last used is kept in a cookie, and used like the field of the same meaning.
func TestCheckForm_IgnoresASchoolCookieThatIsNoName(t *testing.T) {
	for _, tt := range []struct {
		method, path string
		size, want   int
	}{
		{"POST", "/login", 253, 253}, {"POST", "/login", 254, 0}, {"GET", "/login", 253, 253}, {"GET", "/login", 3000, 0}, {"GET", "/", 254, 0},
		{"GET", "/admin/settings", 254, 254},
	} {
		got := -1
		app := fiber.New()
		app.Use(middleware.CheckForm(false))
		app.All("/*", func(c *fiber.Ctx) error { got = len(c.Cookies("tenant_subdomain")); return nil })
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(tt.method)
		ctx.Request.SetRequestURI(tt.path)
		ctx.Request.Header.SetCookie("skool_lang", "km")
		ctx.Request.Header.SetCookie("tenant_subdomain", strings.Repeat("<", tt.size))
		app.Handler()(&ctx)
		if got != tt.want || string(ctx.Request.Header.Cookie("skool_lang")) != "km" {
			t.Errorf("%s %s with %d bytes: the handler read %d, want %d", tt.method, tt.path, tt.size, got, tt.want)
		}
	}
}

// The refusal of a long field shows nothing of the request.
func TestCheckForm_ShowsNothingOfALongField(t *testing.T) {
	app := fiber.New()
	app.Use(middleware.CheckForm(false))
	for _, raw := range []string{"/login", "/login?username=" + strings.Repeat("secretvalue", 40)} {
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod("POST")
		ctx.Request.SetRequestURI(raw)
		ctx.Request.Header.SetContentType("application/x-www-form-urlencoded")
		ctx.Request.SetBodyString("username=" + strings.Repeat("secretvalue", 40))
		app.Handler()(&ctx)
		if body := string(ctx.Response.Body()); ctx.Response.StatusCode() != 413 || strings.Contains(body, "secretvalue") || strings.Contains(body, "username") {
			t.Errorf("%d %s", ctx.Response.StatusCode(), body)
		}
	}
}

// Every way of writing a stored file's path is one, as the router and the gateway match it in any
// case; nothing else is, the event stream included.
func TestAssetDownload(t *testing.T) {
	tests := []struct {
		name   string
		method string
		uri    string
		want   middleware.AssetKind
	}{
		{name: "public", method: "GET", uri: "/api/v1/assets/public/school-1/branding/logo.png", want: middleware.PublicAsset},
		{name: "shared root", method: "GET", uri: "/api/v1/assets/public/school-logo.png", want: middleware.PublicAsset},
		{name: "private", method: "GET", uri: "/api/v1/assets/private/school-1/docs/a.pdf", want: middleware.PrivateAsset},
		{name: "HEAD", method: "HEAD", uri: "/api/v1/assets/private/x", want: middleware.PrivateAsset},
		{name: "another case", method: "GET", uri: "/API/V1/Assets/Public/x", want: middleware.PublicAsset},
		{name: "encoded letter", method: "GET", uri: "/api/v1/%61ssets/private/x", want: middleware.PrivateAsset},
		{name: "encoded slash", method: "GET", uri: "/api/v1/assets%2Fpublic/x", want: middleware.PublicAsset},
		{name: "doubled slashes", method: "GET", uri: "//api/v1//assets/public/x", want: middleware.PublicAsset},
		{name: "dot segments", method: "GET", uri: "/api/v1/x/../assets/private/x", want: middleware.PrivateAsset},
		{name: "absolute form", method: "GET", uri: "http://web/api/v1/assets/public/x", want: middleware.PublicAsset},
		{name: "with a query", method: "GET", uri: "/api/v1/assets/public/x?v=1", want: middleware.PublicAsset},
		{name: "upload", method: "POST", uri: "/api/v1/assets/upload", want: middleware.NotAsset},
		{name: "presign download", method: "POST", uri: "/api/v1/assets/private/presign-download", want: middleware.NotAsset},
		{name: "delete", method: "DELETE", uri: "/api/v1/assets/private/x", want: middleware.NotAsset},
		{name: "prefix only", method: "GET", uri: "/api/v1/assets/publicity", want: middleware.NotAsset},
		{name: "event stream", method: "GET", uri: "/superadmin/events", want: middleware.NotAsset},
		{name: "JSON route", method: "GET", uri: "/api/v1/students", want: middleware.NotAsset},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := middleware.AssetDownload(tt.method, tt.uri); got != tt.want {
				t.Errorf("AssetDownload = %d, want %d", got, tt.want)
			}
		})
	}
}

// A stored file may take AssetWriteTimeout to send, also when deciding its body limit panics; nothing
// else gets a write limit, so the event stream is never cut.
func TestBodyLimit_FileAnswersGetAWriteLimit(t *testing.T) {
	panicking := profileFunc(func(context.Context, string) (*domain.UserAccount, error) { panic("fault") })
	tests := []struct {
		name     string
		profiles profileFunc
		method   string
		uri      string
		length   int
		token    string
		want     time.Duration
	}{
		{name: "public file", profiles: accepted, method: "GET", uri: "/api/v1/assets/public/x", want: middleware.AssetWriteTimeout},
		{name: "private file", profiles: accepted, method: "GET", uri: "/api/v1/assets/private/x", want: middleware.AssetWriteTimeout},
		{name: "unusual path", profiles: accepted, method: "GET", uri: "/API/v1/%61ssets/public/x", want: middleware.AssetWriteTimeout},
		{name: "signed in", profiles: accepted, method: "GET", uri: "/api/v1/assets/private/x", length: 1 << 20, token: tokenOf("admin"), want: middleware.AssetWriteTimeout},
		{name: "panic while verifying", profiles: panicking, method: "GET", uri: "/api/v1/assets/private/x", length: 1 << 20, token: tokenOf("admin"), want: middleware.AssetWriteTimeout},
		{name: "event stream", profiles: accepted, method: "GET", uri: "/superadmin/events", want: 0},
		{name: "page", profiles: accepted, method: "GET", uri: "/admin/dashboard", want: 0},
		{name: "upload", profiles: accepted, method: "POST", uri: "/api/v1/assets/upload", want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := middleware.NewBodyLimit(tt.profiles, false)(headersOf(tt.method, tt.uri, tt.length, tt.token))
			if got.WriteTimeout != tt.want {
				t.Errorf("WriteTimeout = %v, want %v", got.WriteTimeout, tt.want)
			}
		})
	}
}
