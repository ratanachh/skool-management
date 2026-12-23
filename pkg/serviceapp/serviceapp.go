// Package serviceapp is the startup and shutdown every service behind the API gateway shares: config,
// logging, Postgres and its migrations, NATS and its streams, the outbox relay, the HTTP middleware
// stack, and an orderly stop. A service's main only wires up its own repositories, services and
// routes. A service without data (Options.Stateless) skips Postgres, NATS and the relay. The API
// gateway has its own startup, so it doesn't use this.
package serviceapp

import (
	"context"
	"embed"
	"fmt"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v2"
	fiberLogger "github.com/gofiber/fiber/v2/middleware/logger"
	"github.com/gofiber/fiber/v2/middleware/recover"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/database"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/health"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/zitadel"
	"github.com/valyala/fasthttp"
	"go.uber.org/zap"
)

const (
	setupTimeout    = 10 * time.Second
	shutdownTimeout = 10 * time.Second

	// bodyLimit is the largest request body a service reads, unless WithRequestLimits grants a larger
	// one to a request that carries a file.
	bodyLimit = 1 << 20
	// maxConnections is how many connections a service serves at once.
	maxConnections = 1024
)

// Stream is a JetStream stream the service publishes to.
type Stream struct {
	Name     string
	Subjects []string
}

// Options describes one service.
type Options struct {
	// Name is the service's name, e.g. "academic-service": its config section, and the audience of
	// the tokens it accepts.
	Name string
	// Title is the human-readable name used in logs, e.g. "Skool Academic Service".
	Title string
	// Migrations holds the service's embedded SQL migrations. They must apply before it starts.
	Migrations embed.FS
	// Streams are ensured to exist before the service starts publishing.
	Streams []Stream
	// Stateless marks a service with no database and no events: Start connects to neither Postgres
	// nor NATS and runs no outbox relay, and Migrations and Streams must be empty.
	Stateless bool
}

// serverOptions are what a ServerOption changes in NewServer.
type serverOptions struct {
	multipartOnly func(c *fiber.Ctx) bool
	requestLimits func(header *fasthttp.RequestHeader) fasthttp.RequestConfig
}

// ServerOption changes NewServer's defaults for a service that takes files.
type ServerOption func(*serverOptions)

// WithMultipart names the requests that must carry a multipart body instead of JSON (see
// middleware.RequireJSON).
func WithMultipart(multipartOnly func(c *fiber.Ctx) bool) ServerOption {
	return func(o *serverOptions) { o.multipartOnly = multipartOnly }
}

// WithRequestLimits decides a request's body limit and timeouts once its headers have arrived, before
// its body has (fasthttp's HeaderReceived). Without it every request gets the default limit. It runs
// outside every recover and before any middleware, so it must not panic or block.
func WithRequestLimits(limits func(header *fasthttp.RequestHeader) fasthttp.RequestConfig) ServerOption {
	return func(o *serverOptions) { o.requestLimits = limits }
}

// Runtime is a started service's shared dependencies.
type Runtime struct {
	Config *config.Config
	DB     *database.DB
	Bus    *eventbus.NATSBus
	Outbox *outbox.Store
	// Ctx lasts until the service is told to stop. Long-running work must end when it does.
	Ctx context.Context
	// SetupCtx bounds startup work. It ends when Serve is called.
	SetupCtx context.Context

	opts        Options
	stop        context.CancelFunc
	cancelSetup context.CancelFunc
	background  sync.WaitGroup
}

// Start loads config and connects everything a service needs. A service must not run when this
// fails, so main should treat an error as fatal. Migrations have been applied and the outbox relay
// is running once it returns.
func Start(opts Options) (*Runtime, error) {
	cfg, err := config.LoadConfig(opts.Name)
	if err != nil {
		return nil, fmt.Errorf("failed to load %s config: %w", opts.Name, err)
	}
	logger.InitLogger(cfg.AppEnv)
	logger.Info("Starting "+opts.Title, zap.Int("port", cfg.Port))

	if opts.Stateless && (len(opts.Streams) > 0 || opts.Migrations != (embed.FS{})) {
		return nil, fmt.Errorf("%s is stateless but declares migrations or streams", opts.Name)
	}
	r := &Runtime{Config: cfg, opts: opts}
	r.Ctx, r.stop = signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	r.SetupCtx, r.cancelSetup = context.WithTimeout(context.Background(), setupTimeout)
	if opts.Stateless {
		return r, nil
	}
	r.Outbox = outbox.NewStore()

	if err := r.connect(); err != nil {
		r.close()
		return nil, err
	}
	relay := outbox.NewRelay(r.DB.Pool, r.Bus, cfg.NATS.OutboxPollInterval, cfg.NATS.OutboxBatchSize)
	r.Go(relay.Run)
	return r, nil
}

func (r *Runtime) connect() error {
	cfg := r.Config
	db, err := database.ConnectPostgres(r.SetupCtx, cfg.Database.URL, database.PoolConfig{
		MaxConns:        cfg.Database.MaxConnections,
		MinConns:        cfg.Database.MinConnections,
		MaxConnLifetime: cfg.Database.MaxConnLifetime,
		MaxConnIdleTime: cfg.Database.MaxConnIdleTime,
	})
	if err != nil {
		return fmt.Errorf("failed to connect to PostgreSQL: %w", err)
	}
	r.DB = db
	if err := database.RunMigrations(cfg.Database.URL, r.opts.Migrations, "."); err != nil {
		return fmt.Errorf("failed to apply database migrations: %w", err)
	}

	bus, err := eventbus.NewNATSBus(cfg.NATS.URL)
	if err != nil {
		return fmt.Errorf("failed to connect to NATS: %w", err)
	}
	r.Bus = bus
	for _, stream := range r.opts.Streams {
		if err := bus.EnsureStream(r.SetupCtx, stream.Name, stream.Subjects); err != nil {
			return fmt.Errorf("failed to ensure stream %s: %w", stream.Name, err)
		}
	}
	return nil
}

// Unstarted is a runtime for opts that connects to nothing, for tests that serve a service's routes
// with NewServer. A service's main uses Start.
func Unstarted(cfg *config.Config, opts Options) *Runtime {
	return &Runtime{Config: cfg, opts: opts}
}

// Go runs fn in the background. Serve waits for it, before closing Postgres and NATS, once ctx ends.
func (r *Runtime) Go(fn func(ctx context.Context)) {
	r.background.Go(func() { fn(r.Ctx) })
}

// NewServer builds the service's HTTP server with the middleware every service runs: panic recovery,
// request logging, identity (see middleware.UserIdentityMiddleware) and the /health and /ready
// probes. Add routes to what it returns, then call Serve.
//
// It sets no CORS headers on purpose: browsers never call a service directly, only through the API
// gateway, so no other origin should be able to read a response from one.
func (r *Runtime) NewServer(fiberConfig fiber.Config, options ...ServerOption) *fiber.App {
	cfg := r.Config
	var opts serverOptions
	for _, option := range options {
		option(&opts)
	}
	// Strings read from a request stay valid after it, also if one is kept by mistake.
	fiberConfig.Immutable = true
	// The same for every service, whatever its own config says.
	fiberConfig.BodyLimit = bodyLimit
	fiberConfig.Concurrency = maxConnections
	// Must stay off: with it on, fasthttp hands out a larger body as a stream instead of refusing it.
	fiberConfig.StreamRequestBody = false
	// A multipart body would otherwise be parsed before the first handler could refuse it.
	fiberConfig.DisablePreParseMultipartForm = true
	server := fiber.New(fiberConfig)
	server.Use(recover.New())
	server.Use(middleware.RefuseContentEncoding)
	server.Use(middleware.RequireJSON(opts.multipartOnly))
	server.Use(fiberLogger.New())
	server.Use(middleware.UserIdentityMiddleware(
		zitadel.NewTokenVerifier(cfg.Zitadel.URL, cfg.Zitadel.Issuer, cfg.Zitadel.ProjectID, cfg.Zitadel.HostHeader),
		r.GatewayIdentityVerifier(),
	))
	if opts.requestLimits != nil {
		server.Server().HeaderReceived = opts.requestLimits
	}
	var checks []health.Check
	if !r.opts.Stateless {
		checks = append(checks, health.PingCheck("postgres", r.DB.Pool), health.PingCheck("nats", r.Bus))
	}
	health.NewHandler(r.opts.Name, checks...).RegisterRoutes(server)
	return server
}

// ServiceTokenVerifier checks tokens addressed to this service, accepting only the callers
// servicetoken.AllowedCallers lets in, each verified against its own public key
// (SERVICE_TOKEN_PUBLIC_KEYS). Unusable keys (Start's config validation normally stops that first)
// give a verifier that rejects every token.
func (r *Runtime) ServiceTokenVerifier() *servicetoken.Verifier {
	keys, err := servicetoken.ParsePublicKeys(r.Config.Internal.ServiceTokenPublicKeys)
	if err != nil {
		logger.Error("Service-token public keys are unusable: every internal call will be rejected", zap.Error(err))
	}
	return servicetoken.NewVerifier(r.opts.Name, servicetoken.TrustedCallers(r.opts.Name, keys))
}

// GatewayIdentityVerifier checks the API gateway's identity assertions addressed to this service,
// against the gateway's public key. A missing or malformed key (Start's config validation
// normally stops that first) gives a verifier that rejects every assertion.
func (r *Runtime) GatewayIdentityVerifier() *servicetoken.IdentityVerifier {
	key, err := servicetoken.ParseIdentityPublicKey(r.Config.Internal.GatewayIdentityPublicKey)
	if err != nil {
		logger.Error("Gateway identity public key is unusable: every identity assertion will be rejected", zap.Error(err))
	}
	return servicetoken.NewIdentityVerifier(key, r.opts.Name)
}

// ServiceTokenSigner mints the tokens this service sends when calling another one, with its own
// private key (SERVICE_TOKEN_KEY_<SERVICE>). An unusable key gives a signer that fails closed.
func (r *Runtime) ServiceTokenSigner() *servicetoken.Signer {
	key, err := servicetoken.ParsePrivateKey(r.Config.Internal.ServiceTokenKey)
	if err != nil {
		logger.Error("Service-token key is unusable: calls to other services will fail", zap.String("env", servicetoken.PrivateKeyEnv(r.opts.Name)), zap.Error(err))
	}
	return servicetoken.NewSigner(key, r.opts.Name)
}

// Serve listens on the configured port until the process is told to stop, and returns only once the
// service has stopped in order: in-flight requests finish, background work ends, and only then do
// NATS and Postgres close, so nothing still running loses a connection it needs.
func (r *Runtime) Serve(server *fiber.App) error {
	r.cancelSetup()
	defer r.close()

	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-r.Ctx.Done()
		logger.Info(r.opts.Title + " shutting down...")
		if err := server.ShutdownWithTimeout(shutdownTimeout); err != nil {
			logger.Error(r.opts.Title+" graceful shutdown failed", zap.Error(err))
		}
	}()

	addr := fmt.Sprintf(":%d", r.Config.Port)
	logger.Info(r.opts.Title+" HTTP listener ready", zap.String("addr", addr))
	err := server.Listen(addr)
	r.stop() // Also ends the goroutine above if the listener failed rather than being shut down.
	<-drained
	r.waitForBackground()

	if err != nil {
		return fmt.Errorf("%s HTTP listener failed: %w", r.opts.Title, err)
	}
	return nil
}

func (r *Runtime) waitForBackground() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.background.Wait()
	}()
	select {
	case <-done:
	case <-time.After(shutdownTimeout):
		logger.Warn(r.opts.Title + ": background work did not stop in time")
	}
}

func (r *Runtime) close() {
	r.stop()
	r.cancelSetup()
	if r.Bus != nil {
		r.Bus.Close()
	}
	if r.DB != nil {
		r.DB.Close()
	}
}
