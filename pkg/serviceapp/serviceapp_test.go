package serviceapp_test

import (
	"context"
	"embed"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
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
)

//go:embed testdata/broken
var brokenFiles embed.FS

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
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").WithOccurrence(2).WithStartupTimeout(30*time.Second)),
	)
	if err != nil {
		testutil.DockerUnavailable(t, err)
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })
	databaseURL, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	broker, err := tcnats.Run(ctx, "nats:2.10-alpine")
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
	t.Setenv("SERVICE_TOKEN_PUBLIC_KEYS", servicetokentest.ServicePublicKeys("assessment-service"))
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
		kept <- []string{c.Params("param"), c.Query("query"), c.Get("X-Value"), c.Cookies("cookie"), c.FormValue("form"), c.Hostname(), c.Path(), string(c.Body())}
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
		req, _ := http.NewRequest(http.MethodPost, "http://"+ln.Addr().String()+"/kept/"+value+"?query="+value, strings.NewReader("form="+value))
		req.Host = value + ".example.com"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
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
	want := []string{"alpha", "alpha", "alpha", "alpha", "alpha", "alpha.example.com", "/kept/alpha", "form=alpha"}
	if strings.Join(first, "|") != strings.Join(want, "|") {
		t.Errorf("later requests changed what the first one read: %q, want %q", first, want)
	}
}
