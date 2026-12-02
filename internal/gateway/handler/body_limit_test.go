package handler_test

import (
	"context"
	"errors"
	"fmt"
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
			limit := handler.NewBodyLimit(service.NewAuthService(tokenCheck(func(ctx context.Context, _ string) (*iamclaims.TokenClaims, error) {
				if fault.Load() {
					return outcome(ctx)
				}
				return &iamclaims.TokenClaims{UserID: "u", Roles: []string{"TEACHER"}}, nil
			})), 0)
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
			if took := time.Since(start); took > 4*time.Second {
				t.Errorf("a verification took %v, want at most 3 s", took)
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
	for size, want := range map[int]int{64<<10 + 1: http.StatusInternalServerError, 10: http.StatusOK} {
		req, _ := http.NewRequest(http.MethodPost, "http://"+ln.Addr().String()+"/", strings.NewReader(strings.Repeat("x", size)))
		req.Header.Set("Authorization", "Bearer t")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("a body of %d bytes: %d, want %d", size, resp.StatusCode, want)
		}
	}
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
