package serviceapp_test

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"embed"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5/pgxpool"
	academicMigrations "github.com/ratanachh/skool-management/migrations/academic"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/database"
	"github.com/ratanachh/skool-management/pkg/serviceapp"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
	"github.com/ratanachh/skool-management/pkg/testutil"
	"github.com/testcontainers/testcontainers-go"
	tcnats "github.com/testcontainers/testcontainers-go/modules/nats"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/valyala/fasthttp"
)

//go:embed testdata/broken
var brokenFiles embed.FS

// containerStartup bounds starting a container. A -race run of the whole repository starts containers
// from many packages at once, and a busy Docker then takes far longer than 30 s to start PostgreSQL.
const containerStartup = 3 * time.Minute

type infra struct {
	databaseURL string
	natsURL     string
}

func startInfra(t *testing.T) infra {
	t.Helper()
	if testing.Short() {
		t.Skip("needs Docker")
	}
	ctx := context.Background()
	pg, err := tcpostgres.Run(ctx, "postgres:16-alpine",
		tcpostgres.WithDatabase("app"), tcpostgres.WithUsername("u"), tcpostgres.WithPassword("p"),
		testcontainers.WithWaitStrategy(testutil.PostgresReady()),
	)
	if err != nil {
		testutil.DockerUnavailable(t, testutil.PostgresStartError(err))
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })
	databaseURL, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	broker, err := tcnats.Run(ctx, "nats:2.10-alpine", testcontainers.WithWaitStrategy(
		wait.ForListeningPort("4222/tcp").WithStartupTimeout(containerStartup)))
	if err != nil {
		testutil.DockerUnavailable(t, err)
	}
	t.Cleanup(func() { _ = broker.Terminate(context.Background()) })
	natsURL, err := broker.ConnectionString(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return infra{databaseURL: databaseURL, natsURL: natsURL}
}

// useEnv points config at in, on a free port, from a directory with no .env. It returns the port.
func useEnv(t *testing.T, in infra) int {
	t.Helper()
	for _, key := range []string{"APP_ENV", "ACADEMIC_DATABASE_URL", "ZITADEL_ISSUER", "ZITADEL_HOST_HEADER"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATABASE_URL", in.databaseURL)
	t.Setenv("NATS_URL", in.natsURL)
	t.Setenv("ACADEMIC_SERVICE_PORT", fmt.Sprint(port))
	t.Setenv("ZITADEL_URL", "http://127.0.0.1:1")
	t.Setenv("GATEWAY_IDENTITY_PUBLIC_KEY", servicetokentest.PublicKey)
	t.Setenv("SERVICE_TOKEN_PUBLIC_KEYS", servicetokentest.ServicePublicKeys("assessment-service", "member-service", "notification-service"))
	// academic-service calls member-service (teacher scope, ADR-004), so it needs its own key.
	t.Setenv(servicetoken.PrivateKeyEnv("academic-service"), servicetokentest.ServiceKey("academic-service"))
	t.Chdir(t.TempDir())
	return port
}

func options() serviceapp.Options {
	return serviceapp.Options{
		Name: "academic-service", Title: "Test Service", Migrations: academicMigrations.MigrationFiles,
		Streams: []serviceapp.Stream{{Name: "ACADEMIC_EVENTS", Subjects: []string{"skool.academic.>"}}},
	}
}

func TestRuntime_ServesAndStopsInOrder(t *testing.T) {
	port := useEnv(t, startInfra(t))
	base := fmt.Sprintf("http://127.0.0.1:%d", port)

	rt, err := serviceapp.Start(options())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	// A background worker needing the database right up to the end, as the outbox relay does.
	var dbUsableAfterStop atomic.Bool
	var workerFinished atomic.Bool
	rt.Go(func(ctx context.Context) {
		<-ctx.Done()
		time.Sleep(time.Second) // Longer than the in-flight request below takes to drain.
		pingCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		dbUsableAfterStop.Store(rt.DB.Pool.Ping(pingCtx) == nil)
		workerFinished.Store(true)
	})

	slowStarted := make(chan struct{})
	var slowDBErr atomic.Value
	server := rt.NewServer(fiber.Config{AppName: "test"})
	server.Get("/slow", func(c *fiber.Ctx) error {
		close(slowStarted)
		time.Sleep(300 * time.Millisecond)
		pingCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := rt.DB.Pool.Ping(pingCtx); err != nil {
			slowDBErr.Store(err.Error())
		}
		return c.SendString("done")
	})

	served := make(chan error, 1)
	go func() { served <- rt.Serve(server) }()

	waitUntilReady(t, base)

	t.Run("migrations ran and the outbox table exists", func(t *testing.T) {
		var exists bool
		if err := rt.DB.Pool.QueryRow(context.Background(), `SELECT to_regclass('public.outbox_events') IS NOT NULL`).Scan(&exists); err != nil || !exists {
			t.Errorf("exists = %v, err = %v", exists, err)
		}
	})
	t.Run("probes are mounted and check real dependencies", func(t *testing.T) {
		if status, body := get(t, base+"/ready", nil); status != 200 || !strings.Contains(body, "postgres") || !strings.Contains(body, "nats") {
			t.Errorf("status = %d, body = %s", status, body)
		}
		if status, _ := get(t, base+"/health", nil); status != 200 {
			t.Errorf("/health = %d", status)
		}
	})
	t.Run("identity is enforced before any route", func(t *testing.T) {
		status, _ := get(t, base+"/api/v1/anything", map[string]string{"X-User-ID": "someone"})
		if status != http.StatusUnauthorized {
			t.Errorf("a claimed user without a token = %d, want 401", status)
		}
	})
	t.Run("no other origin may read a response", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodGet, base+"/health", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", "https://evil.example")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("Access-Control-Allow-Origin = %q, want none", got)
		}
	})
	t.Run("setup context ends once serving", func(t *testing.T) {
		if rt.SetupCtx.Err() == nil {
			t.Error("SetupCtx should have ended")
		}
	})

	// A request in flight when the signal arrives must finish, with its database still open.
	slowDone := make(chan string, 1)
	go func() {
		_, body := get(t, base+"/slow", nil)
		slowDone <- body
	}()
	<-slowStarted
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-served:
		if err != nil {
			t.Errorf("Serve: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Serve didn't return after SIGTERM")
	}
	if body := <-slowDone; body != "done" {
		t.Errorf("in-flight request got %q, want it finished", body)
	}
	if got := slowDBErr.Load(); got != nil {
		t.Errorf("in-flight request lost the database: %v", got)
	}
	if !workerFinished.Load() {
		t.Error("Serve returned before background work finished")
	}
	if !dbUsableAfterStop.Load() {
		t.Error("the database closed underneath background work")
	}
	pingCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := rt.DB.Pool.Ping(pingCtx); err == nil {
		t.Error("the database should be closed once Serve returns")
	}
}

func TestStart_RefusesToRun(t *testing.T) {
	in := startInfra(t)
	tests := []struct {
		name        string
		change      func(t *testing.T, opts *serviceapp.Options)
		errContains string
	}{
		{
			name: "a migration fails",
			change: func(_ *testing.T, opts *serviceapp.Options) {
				opts.Migrations = brokenFiles
			},
			errContains: "failed to apply database migrations",
		},
		{
			name:        "NATS is down",
			change:      func(t *testing.T, _ *serviceapp.Options) { t.Setenv("NATS_URL", "nats://127.0.0.1:1") },
			errContains: "failed to connect to NATS",
		},
		{
			name: "a stateless service declares streams",
			change: func(_ *testing.T, opts *serviceapp.Options) {
				opts.Migrations = embed.FS{}
				opts.Stateless = true
			},
			errContains: "is stateless but declares migrations or streams",
		},
		{
			name:        "required config is missing",
			change:      func(t *testing.T, _ *serviceapp.Options) { t.Setenv("GATEWAY_IDENTITY_PUBLIC_KEY", "short") },
			errContains: "config",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useEnv(t, in)
			opts := options()
			tt.change(t, &opts)
			rt, err := serviceapp.Start(opts)
			if err == nil {
				t.Fatalf("expected an error, got a runtime: %+v", rt)
			}
			if !strings.Contains(err.Error(), tt.errContains) {
				t.Errorf("err = %v, want it to contain %q", err, tt.errContains)
			}
		})
	}
}

func waitUntilReady(t *testing.T, base string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(base + "/health")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("server never became ready")
}

func get(t *testing.T, url string, headers map[string]string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Error(err)
		return 0, ""
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		return 0, ""
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Error(err)
	}
	return resp.StatusCode, string(body)
}

// What a handler reads from a request is unchanged by the requests that follow on the connection.
func TestNewServer_RequestStringsOutliveTheirRequest(t *testing.T) {
	rt := &serviceapp.Runtime{Config: &config.Config{}, DB: &database.DB{}}
	app := rt.NewServer(fiber.Config{DisableStartupMessage: true})
	kept := make(chan []string, 8)
	app.Post("/kept/:param", func(c *fiber.Ctx) error {
		kept <- []string{c.Params("param"), c.Query("query"), c.Get("X-Value"), c.Cookies("cookie"), c.Hostname(), c.Path(), string(c.Body())}
		return nil
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	defer func() { _ = app.Shutdown() }()
	client := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}, Timeout: 10 * time.Second}
	defer client.CloseIdleConnections()
	var first []string
	for _, value := range []string{"alpha", "bravo", "gamma", "delta"} {
		req, _ := http.NewRequest(http.MethodPost, "http://"+ln.Addr().String()+"/kept/"+value+"?query="+value, strings.NewReader(`"`+value+`"`))
		req.Host = value + ".example.com"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Value", value)
		req.Header.Set("Cookie", "cookie="+value)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		got := <-kept
		if first == nil {
			first = got
		}
	}
	want := []string{"alpha", "alpha", "alpha", "alpha", "alpha.example.com", "/kept/alpha", `"alpha"`}
	if strings.Join(first, "|") != strings.Join(want, "|") {
		t.Errorf("later requests changed what the first one read: %q, want %q", first, want)
	}
}

// startBareServer runs a service's HTTP server without its database, with an echoing route.
func startBareServer(t *testing.T, fiberConfig fiber.Config) (*fiber.App, string) {
	t.Helper()
	rt := &serviceapp.Runtime{Config: &config.Config{}, DB: &database.DB{}}
	fiberConfig.DisableStartupMessage = true
	app := rt.NewServer(fiberConfig)
	app.Post("/size", func(c *fiber.Ctx) error { return c.SendString(fmt.Sprint(len(c.Body()), len(c.FormValue("a")))) })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	t.Cleanup(func() { _ = app.ShutdownWithTimeout(time.Second) })
	return app, ln.Addr().String()
}

// rawRequest writes a request as given and returns the first answer's status.
func rawRequest(t *testing.T, addr string, head string, body []byte) int {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	_, _ = io.WriteString(conn, strings.ReplaceAll(head, "\n", "\r\n")+"\r\n\r\n")
	written := make(chan struct{})
	go func() { defer close(written); _, _ = conn.Write(body) }()
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	_ = conn.Close()
	<-written
	return resp.StatusCode
}

// No service can set its own larger limits.
func TestNewServer_LimitsAreTheSameForEveryService(t *testing.T) {
	for _, given := range []fiber.Config{{}, {BodyLimit: 50 << 20, Concurrency: 100000, StreamRequestBody: true}} {
		app, addr := startBareServer(t, given)
		got, server := app.Config(), app.Server()
		if got.BodyLimit != 1<<20 || server.MaxRequestBodySize != 1<<20 {
			t.Errorf("body limit = %d, server %d, want 1 MB", got.BodyLimit, server.MaxRequestBodySize)
		}
		if got.Concurrency != 1024 || server.Concurrency != 1024 {
			t.Errorf("concurrency = %d, server %d, want 1024", got.Concurrency, server.Concurrency)
		}
		if got.StreamRequestBody || server.StreamRequestBody {
			t.Error("bodies are streamed, so a body over the limit is not refused")
		}
		if !got.DisablePreParseMultipartForm || !server.DisablePreParseMultipartForm || got.ReadBufferSize != 4096 || server.ReadBufferSize != 4096 {
			t.Errorf("multipart parsed early: %v, read buffer %d", !got.DisablePreParseMultipartForm, got.ReadBufferSize)
		}
		for size, want := range map[int]int{1 << 20: http.StatusOK, 1<<20 + 1: http.StatusRequestEntityTooLarge} {
			if status := rawRequest(t, addr, fmt.Sprintf("POST /size HTTP/1.1\nHost: a\nContent-Type: application/json\nContent-Length: %d", size), make([]byte, size)); status != want {
				t.Errorf("a body of %d bytes: %d, want %d", size, status, want)
			}
			chunked := append(fmt.Appendf(nil, "%x\r\n", size), append(make([]byte, size), "\r\n0\r\n\r\n"...)...)
			if status := rawRequest(t, addr, "POST /size HTTP/1.1\nHost: a\nContent-Type: application/json\nTransfer-Encoding: chunked", chunked); status != want {
				t.Errorf("a chunked body of %d bytes: %d, want %d", size, status, want)
			}
		}
	}
}

// An encoded body is refused before it is unpacked.
func TestNewServer_EncodedBodiesAreRefusedUnread(t *testing.T) {
	_, addr := startBareServer(t, fiber.Config{})
	var packed bytes.Buffer
	zw := gzip.NewWriter(&packed)
	_, _ = zw.Write(make([]byte, 16<<20))
	_ = zw.Close()
	for _, encoding := range []string{"gzip", "deflate", "br", "identity\nContent-Encoding: gzip", "gzip\nContent-Encoding: identity", "\nContent-Encoding: gzip", "identity, gzip"} {
		for _, contentType := range []string{"application/json", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x"} {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			body := append(fmt.Appendf(nil, "%x\r\n", packed.Len()), append(packed.Bytes(), "\r\n0\r\n\r\n"...)...)
			status := rawRequest(t, addr, "POST /size HTTP/1.1\nHost: a\nContent-Type: "+contentType+"\nContent-Encoding: "+encoding+"\nTransfer-Encoding: chunked", body)
			runtime.ReadMemStats(&after)
			if used := after.TotalAlloc - before.TotalAlloc; status != http.StatusUnsupportedMediaType || used > 4<<20 {
				t.Errorf("%q %s: %d, %d bytes allocated", encoding, contentType, status, used)
			}
		}
	}
	if status := rawRequest(t, addr, "POST /size HTTP/1.1\nHost: a\nContent-Type: application/json\nContent-Encoding: identity\nContent-Length: 2", []byte("hi")); status != http.StatusOK {
		t.Errorf("identity: %d", status)
	}
}

func TestNewServer_RefusesConnectionsOverTheLimitAndRecovers(t *testing.T) {
	app, addr := startBareServer(t, fiber.Config{})
	var open []net.Conn
	defer func() {
		for _, conn := range open {
			_ = conn.Close()
		}
	}()
	for range 1024 {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Skipf("this machine does not allow 1024 connections: %v", err)
		}
		open = append(open, conn)
	}
	until := func(what string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting until %s", what)
			}
		}
	}
	until("every connection is served", func() bool { return app.Server().GetOpenConnectionsCount() >= 1024 })
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	ask := func() bool {
		resp, err := client.Post("http://"+addr+"/size", "application/json", strings.NewReader("hi"))
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}
	if ask() {
		t.Error("a connection over the limit was served")
	}
	for _, conn := range open[:10] {
		_ = conn.Close()
	}
	until("a free connection is served", ask)
}

// Only JSON reaches a service's routes, and not too many values of it. The checks come first.
func TestNewServer_OnlyJSONReachesARoute(t *testing.T) {
	app, addr := startBareServer(t, fiber.Config{})
	var names []string
	for _, h := range app.Stack()[0][0].Handlers {
		name := runtime.FuncForPC(reflect.ValueOf(h).Pointer()).Name()
		names = append(names, name[strings.LastIndex(name, "/")+1:])
	}
	for i, want := range []string{"New.func", "RefuseContentEncoding", "requireJSON", "logger"} {
		if i >= len(names) || !strings.Contains(names[i], want) {
			t.Fatalf("middleware = %v: %s is not number %d", names, want, i+1)
		}
	}
	for _, contentType := range []string{"", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x", "application/xml", "text/plain", "application/problem+json"} {
		if status := rawRequest(t, addr, "POST /size HTTP/1.1\nHost: a\nContent-Type: "+contentType+"\nContent-Length: 2", []byte("a&")); status != http.StatusUnsupportedMediaType {
			t.Errorf("%q: %d, want 415", contentType, status)
		}
	}
	for n, want := range map[int]int{20000: http.StatusOK, 20001: http.StatusRequestEntityTooLarge} {
		if status := rawRequest(t, addr, fmt.Sprintf("POST /size HTTP/1.1\nHost: a\nContent-Type: application/json\nContent-Length: %d", n), bytes.Repeat([]byte(","), n)); status != want {
			t.Errorf("%d values: %d, want %d", n, status, want)
		}
	}
	// A malformed form is refused by its type, so nothing has tried to read it.
	if status := rawRequest(t, addr, "POST /size HTTP/1.1\nHost: a\nContent-Type: multipart/form-data; boundary=x\nContent-Length: 5", []byte("wrong")); status != http.StatusUnsupportedMediaType {
		t.Errorf("a malformed form: %d, want 415", status)
	}
}

// startServerWithOptions runs a server built with opts, with the same echoing route as startBareServer.
func startServerWithOptions(t *testing.T, opts serviceapp.Options, options ...serviceapp.ServerOption) string {
	t.Helper()
	app := serviceapp.Unstarted(&config.Config{}, opts).NewServer(fiber.Config{DisableStartupMessage: true}, options...)
	app.Post("/size", func(c *fiber.Ctx) error { return c.SendString(fmt.Sprint(len(c.Body()), len(c.FormValue("a")))) })
	app.Post("/upload", func(c *fiber.Ctx) error { return c.SendString(fmt.Sprint(len(c.Body()))) })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	t.Cleanup(func() { _ = app.ShutdownWithTimeout(time.Second) })
	return ln.Addr().String()
}

// A service may grant a larger body to the requests it names, and only to them.
func TestNewServer_RequestLimitsGrantALargerBodyOnlyWhereAsked(t *testing.T) {
	addr := startServerWithOptions(t, serviceapp.Options{Stateless: true},
		serviceapp.WithMultipart(func(c *fiber.Ctx) bool { return c.Path() == "/upload" }),
		serviceapp.WithRequestLimits(func(header *fasthttp.RequestHeader) fasthttp.RequestConfig {
			if string(header.RequestURI()) == "/upload" {
				return fasthttp.RequestConfig{MaxRequestBodySize: 2 << 20}
			}
			return fasthttp.RequestConfig{}
		}),
	)
	tests := []struct {
		name string
		path string
		size int
		want int
	}{
		{name: "named request within its limit", path: "/upload", size: 2 << 20, want: http.StatusOK},
		{name: "named request over its limit", path: "/upload", size: 2<<20 + 1, want: http.StatusRequestEntityTooLarge},
		{name: "other request keeps the default limit", path: "/size", size: 1<<20 + 1, want: http.StatusRequestEntityTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			contentType := "application/json"
			if tt.path == "/upload" {
				contentType = "multipart/form-data; boundary=x"
			}
			head := fmt.Sprintf("POST %s HTTP/1.1\nHost: a\nContent-Type: %s\nContent-Length: %d", tt.path, contentType, tt.size)
			if status := rawRequest(t, addr, head, make([]byte, tt.size)); status != tt.want {
				t.Errorf("status = %d, want %d", status, tt.want)
			}
		})
	}
}

// Only the requests a service names may carry a multipart body; they may carry nothing else.
func TestNewServer_MultipartReachesOnlyTheNamedRequests(t *testing.T) {
	addr := startServerWithOptions(t, serviceapp.Options{Stateless: true},
		serviceapp.WithMultipart(func(c *fiber.Ctx) bool { return c.Path() == "/upload" }))
	tests := []struct {
		name        string
		path        string
		contentType string
		want        int
	}{
		{name: "multipart to the named route", path: "/upload", contentType: "multipart/form-data; boundary=x", want: http.StatusOK},
		{name: "json to the named route", path: "/upload", contentType: "application/json", want: http.StatusUnsupportedMediaType},
		{name: "multipart elsewhere", path: "/size", contentType: "multipart/form-data; boundary=x", want: http.StatusUnsupportedMediaType},
		{name: "json elsewhere", path: "/size", contentType: "application/json", want: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			head := fmt.Sprintf("POST %s HTTP/1.1\nHost: a\nContent-Type: %s\nContent-Length: 2", tt.path, tt.contentType)
			if status := rawRequest(t, addr, head, []byte("{}")); status != tt.want {
				t.Errorf("status = %d, want %d", status, tt.want)
			}
		})
	}
}

// A stateless service has no database or bus to wait for: it is ready as soon as it serves.
func TestNewServer_StatelessServiceIsReadyWithoutDatabaseOrBus(t *testing.T) {
	addr := startServerWithOptions(t, serviceapp.Options{Name: "asset-service", Stateless: true})
	waitUntilReady(t, "http://"+addr)
}

// An ordinary start applies the academic one-current migration (000006) to a database that already
// has two current years and two current terms in one year. It keeps one of each and records the IDs
// it cleared, so the flags can be restored by hand after a start nobody watched.
func TestStart_AppliesTheOneCurrentRuleAndKeepsTheClearedIDs(t *testing.T) {
	in := startInfra(t)
	port := useEnv(t, in)
	ctx := context.Background()

	source, err := iofs.New(academicMigrations.MigrationFiles, ".")
	if err != nil {
		t.Fatal(err)
	}
	m, err := migrate.NewWithSourceInstance("iofs", source, in.databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(5); err != nil {
		t.Fatalf("migrate to 5: %v", err)
	}
	if srcErr, dbErr := m.Close(); srcErr != nil || dbErr != nil {
		t.Fatal(srcErr, dbErr)
	}
	pool, err := pgxpool.New(ctx, in.databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `
		INSERT INTO academic_years (id, school_id, name, start_date, end_date, is_current, created_at, updated_at) VALUES
			('chosen', 's', 'Chosen', '2026-09-01', '2027-08-31', TRUE, '2026-01-01', '2026-06-01'),
			('stale', 's', 'Stale', '2025-09-01', '2026-08-31', TRUE, '2026-02-01', '2026-02-01');
		INSERT INTO academic_terms (id, school_id, academic_year_id, name, start_date, end_date, is_current, created_at, updated_at) VALUES
			('older', 's', 'chosen', 'T1', '2026-09-01', '2026-12-31', TRUE, '2026-01-01', '2027-01-01'),
			('newer', 's', 'chosen', 'T2', '2027-01-01', '2027-05-31', TRUE, '2026-03-01', '2026-03-01');`); err != nil {
		t.Fatal(err)
	}

	rt, err := serviceapp.Start(options())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	server := rt.NewServer(fiber.Config{AppName: "test"})
	served := make(chan error, 1)
	go func() { served <- rt.Serve(server) }()
	waitUntilReady(t, fmt.Sprintf("http://127.0.0.1:%d", port))

	var current string
	if err := pool.QueryRow(ctx, `SELECT (SELECT string_agg(id, ',') FROM academic_years WHERE is_current) || '/' ||
		(SELECT string_agg(id, ',') FROM academic_terms WHERE is_current)`).Scan(&current); err != nil {
		t.Fatal(err)
	}
	if current != "chosen/newer" {
		t.Errorf("current year/term = %s, want chosen/newer", current)
	}
	var cleared string
	if err := pool.QueryRow(ctx, `SELECT string_agg(row_kind || ':' || school_id || ':' || row_id || '>' || kept_id, ',' ORDER BY row_kind DESC)
		FROM academic_current_flags_cleared`).Scan(&cleared); err != nil {
		t.Fatal(err)
	}
	if cleared != "year:s:stale>chosen,term:s:older>newer" {
		t.Errorf("cleared IDs kept = %q, want the stale year and the older term", cleared)
	}

	if err := syscall.Kill(syscall.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("Serve: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Serve didn't return after SIGTERM")
	}
}
