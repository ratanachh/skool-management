// Package config loads each service's settings from the environment and .env files, and refuses to
// start a service whose settings are missing or unsafe.
package config

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/secretbox"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/spf13/viper"
	"github.com/subosito/gotenv"
)

type Config struct {
	AppEnv   string         `mapstructure:"app_env"`
	Port     int            `mapstructure:"port"`
	Database DatabaseConfig `mapstructure:"database"`
	NATS     NATSConfig     `mapstructure:"nats"`
	Zitadel  ZitadelConfig  `mapstructure:"zitadel"`
	Services ServicesConfig `mapstructure:"services"`
	Storage  StorageConfig  `mapstructure:"storage"`
	Proxy    ProxyConfig    `mapstructure:"proxy"`
	Auth     AuthConfig     `mapstructure:"auth"`
	Web      WebConfig      `mapstructure:"web"`
	WebPush  WebPushConfig  `mapstructure:"webpush"`
	Internal InternalConfig `mapstructure:"internal"`
}

// InternalConfig configures authentication between internal services (see pkg/servicetoken).
type InternalConfig struct {
	// ServiceTokenKey is this service's own private key for the tokens it sends when calling another
	// service's /internal routes (env SERVICE_TOKEN_KEY_<SERVICE>, e.g. SERVICE_TOKEN_KEY_AUTH_SERVICE):
	// base64 of an Ed25519 seed. Only services in servicetoken.Callers need one, and each holds only
	// its own.
	ServiceTokenKey string `mapstructure:"-"`
	// ServiceTokenPublicKeys are the calling services' public keys (env SERVICE_TOKEN_PUBLIC_KEYS):
	// comma-separated "service=base64-key". A service that serves /internal routes needs one for each
	// caller servicetoken.AllowedCallers lets in. Public, so the same value can go to every service.
	ServiceTokenPublicKeys string `mapstructure:"service_token_public_keys"`
	// GatewayIdentityPrivateKey signs the gateway's identity assertions (env
	// GATEWAY_IDENTITY_PRIVATE_KEY): base64 of an Ed25519 seed. Only api-gateway may have it.
	GatewayIdentityPrivateKey string `mapstructure:"gateway_identity_private_key"`
	// GatewayIdentityPublicKey verifies those assertions (env GATEWAY_IDENTITY_PUBLIC_KEY): base64
	// of the matching Ed25519 public key. Every service needs it. See pkg/servicetoken/identity.go.
	GatewayIdentityPublicKey string `mapstructure:"gateway_identity_public_key"`
	// SettingsEncryptionKey encrypts credentials kept in platform settings (env
	// SETTINGS_ENCRYPTION_KEY). Only tenant-service, which owns them, needs it. Changing it makes the
	// saved credentials unreadable, so they'd have to be entered again.
	SettingsEncryptionKey string `mapstructure:"settings_encryption_key"`
}

// AuthConfig configures auth-service.
type AuthConfig struct {
	// LoginHintSecret signs the login-hint tokens in account emails' sign-in links (env
	// AUTH_LOGIN_HINT_SECRET). If empty, a random per-process secret is used, so links stop
	// pre-filling after a restart.
	LoginHintSecret string `mapstructure:"login_hint_secret"`
	// SealingKey encrypts the short-lived tokens auth-service hands a client and takes back later
	// (MFA login challenges, parent self-registration) (env AUTH_SEALING_KEY). Only auth-service has
	// it: keyed with the secret every service shares, any service could forge them. Its replicas must
	// share the value, at least MinAuthSealingKeyLength characters. Changing it voids tokens in flight.
	SealingKey string `mapstructure:"sealing_key"`
}

// MinAuthSealingKeyLength is the shortest AUTH_SEALING_KEY accepted (256 bits when random).
const MinAuthSealingKeyLength = 32

// WebConfig locates the end-user web client, for links in emails (password reset, sign in).
type WebConfig struct {
	// BaseURL is the web client's origin, e.g. "http://localhost:3000" (env WEB_BASE_URL).
	BaseURL string `mapstructure:"base_url"`
	// AllowedOrigins lists the browser origins allowed to call the API gateway, comma-separated (env
	// CORS_ALLOWED_ORIGINS). Empty allows only BaseURL.
	AllowedOrigins string `mapstructure:"allowed_origins"`
}

// WebPushConfig holds VAPID credentials and contact subject for Web Push (notification-service
// only, ADR-002). If any field is empty, push notifications start disabled.
type WebPushConfig struct {
	// VAPIDPublicKey is the 65-byte P-256 uncompressed public key in base64url without padding (env
	// WEBPUSH_VAPID_PUBLIC_KEY).
	VAPIDPublicKey string `mapstructure:"vapid_public_key"`
	// VAPIDPrivateKey is the 32-byte P-256 private scalar in base64url without padding (env
	// WEBPUSH_VAPID_PRIVATE_KEY). Never logged or served.
	VAPIDPrivateKey string `mapstructure:"vapid_private_key"`
	// Subject is the owner's https: (or mailto:) contact URL (env WEBPUSH_SUBJECT). Never logged
	// or served.
	Subject string `mapstructure:"subject"`
	// Workers is how many pushes are sent at once (env WEBPUSH_WORKERS, default 8, ADR-002).
	Workers int `mapstructure:"workers"`
}

// String redacts the private key and subject so formatting Config never leaks them to logs.
func (w WebPushConfig) String() string {
	priv := ""
	if w.VAPIDPrivateKey != "" {
		priv = "[REDACTED]"
	}
	subj := ""
	if w.Subject != "" {
		subj = "[REDACTED]"
	}
	return fmt.Sprintf("{VAPIDPublicKey:%s VAPIDPrivateKey:%s Subject:%s Workers:%d}", w.VAPIDPublicKey, priv, subj, w.Workers)
}

// GoString redacts the private key and subject for %#v formatting.
func (w WebPushConfig) GoString() string {
	return "config.WebPushConfig" + w.String()
}

// ProxyConfig tunes how api-gateway forwards to downstream services: a per-request timeout and a
// per-service circuit breaker (see internal/gateway/service.ResilienceService). Zero values fall
// back to the gateway's built-in defaults.
type ProxyConfig struct {
	// TrustedProxies lists the addresses (IPs or CIDRs, comma-separated) allowed to tell the gateway a
	// client's IP in X-Forwarded-For, which means the web client (env TRUSTED_PROXIES). Anyone else
	// could use that header to dodge the per-IP limits. Without the web client here, all its users
	// count as one IP, which is why production requires it.
	TrustedProxies             string        `mapstructure:"trusted_proxies"`
	Timeout                    time.Duration `mapstructure:"timeout"`
	BreakerFailureThreshold    int           `mapstructure:"breaker_failure_threshold"`
	BreakerOpenTimeout         time.Duration `mapstructure:"breaker_open_timeout"`
	BreakerHalfOpenMaxRequests int           `mapstructure:"breaker_half_open_max_requests"`
}

// MaxDirectUploadSize is the largest body of an upload sent through the API gateway, and the default
// of storage.max_small_upload_size. Larger files go straight to storage with a pre-signed URL.
const MaxDirectUploadSize int64 = 10 * 1024 * 1024

// DirectUploadLimit is the limit a configured storage.max_small_upload_size gives. A setting can lower
// the limit but never raise or remove it.
func DirectUploadLimit(configured int64) int64 {
	if configured <= 0 || configured > MaxDirectUploadSize {
		return MaxDirectUploadSize
	}
	return configured
}

type StorageConfig struct {
	Provider              string        `mapstructure:"provider"`
	Endpoint              string        `mapstructure:"endpoint"`
	PublicEndpoint        string        `mapstructure:"public_endpoint"`
	AccessKey             string        `mapstructure:"access_key"`
	SecretKey             string        `mapstructure:"secret_key"`
	UseSSL                bool          `mapstructure:"use_ssl"`
	PublicBucket          string        `mapstructure:"public_bucket"`
	PrivateBucket         string        `mapstructure:"private_bucket"`
	PresignedTTL          time.Duration `mapstructure:"presigned_ttl"`
	EnablePresignedRoutes bool          `mapstructure:"enable_presigned_routes"`
	MaxSmallUploadSize    int64         `mapstructure:"max_small_upload_size"`
	MaxLargeUploadSize    int64         `mapstructure:"max_large_upload_size"`
}

type DatabaseConfig struct {
	URL             string        `mapstructure:"url"`
	MaxConnections  int32         `mapstructure:"max_connections"`
	MinConnections  int32         `mapstructure:"min_connections"`
	MaxConnLifetime time.Duration `mapstructure:"max_conn_lifetime"`
	MaxConnIdleTime time.Duration `mapstructure:"max_conn_idle_time"`
}

type NATSConfig struct {
	URL                string        `mapstructure:"url"`
	OutboxPollInterval time.Duration `mapstructure:"outbox_poll_interval"`
	OutboxBatchSize    int           `mapstructure:"outbox_batch_size"`
}

// ZitadelConfig configures the Zitadel IAM provider (see pkg/zitadel.Client/JWTValidator).
// MachineKeyPath/ClientID/ProjectID are populated by
// cmd/bootstrap-service's output file (deployments/zitadel-bootstrap.env in local dev);
// RedirectURI identifies the Application that bootstrap step creates. MachineKeyPath is required
// by both auth-service (login/provisioning calls) and api-gateway (token-claim enrichment at
// validation time, see pkg/zitadel/jwt.go) — each with its own service-account credentials.
type ZitadelConfig struct {
	URL            string `mapstructure:"url"`
	OrgID          string `mapstructure:"org_id"`
	ProjectID      string `mapstructure:"project_id"`
	ClientID       string `mapstructure:"client_id"`
	RedirectURI    string `mapstructure:"redirect_uri"`
	MachineKeyPath string `mapstructure:"machine_key_path"`
	// HostHeader, if set, overrides the HTTP Host header pkg/zitadel sends on every request to
	// URL. Zitadel resolves which instance a request belongs to by matching the Host header
	// against the instance's registered ExternalDomain — not by whatever docker-network hostname
	// URL actually uses — so any internal (non-localhost) URL needs this set to the registered
	// ExternalDomain value, or every call 404s with "Instance not found" (verified against a live instance). See pkg/zitadel/transport.go's doc comment for the full story.
	HostHeader string `mapstructure:"host_header"`
	// Issuer is the "iss" claim access tokens must carry. Empty derives it from URL (and
	// HostHeader), which is right whenever URL is the instance's external address.
	Issuer string `mapstructure:"issuer"`
	// SMTPHostOverride replaces the SMTP host:port given to Zitadel, for local development only: Zitadel
	// in Docker reaches a mail server at a different address than services running on the host.
	SMTPHostOverride string `mapstructure:"smtp_host_override"`
}

type ServiceEndpoint struct {
	Host string `mapstructure:"host"`
	Port int    `mapstructure:"port"`
	URL  string `mapstructure:"url"`
}

// TargetURL returns the configured base HTTP URL or constructs it from Host and Port
func (e ServiceEndpoint) TargetURL(defaultHost string, defaultPort int) string {
	if e.URL != "" {
		return strings.TrimRight(e.URL, "/")
	}
	host := e.Host
	if host == "" {
		host = defaultHost
	}
	if host == "" {
		host = "127.0.0.1"
	}
	port := e.Port
	if port == 0 {
		port = defaultPort
	}
	return fmt.Sprintf("http://%s:%d", host, port)
}

type ServicesConfig struct {
	APIGateway          ServiceEndpoint `mapstructure:"api_gateway"`
	AuthService         ServiceEndpoint `mapstructure:"auth_service"`
	TenantService       ServiceEndpoint `mapstructure:"tenant_service"`
	AcademicService     ServiceEndpoint `mapstructure:"academic_service"`
	MemberService       ServiceEndpoint `mapstructure:"member_service"`
	AssessmentService   ServiceEndpoint `mapstructure:"assessment_service"`
	NotificationService ServiceEndpoint `mapstructure:"notification_service"`
	FinanceService      ServiceEndpoint `mapstructure:"finance_service"`
	AssetService        ServiceEndpoint `mapstructure:"asset_service"`
	BillingService      ServiceEndpoint `mapstructure:"billing_service"`
	PayrollService      ServiceEndpoint `mapstructure:"payroll_service"`
}

// LoadDotEnv loads .env the same way LoadConfig does (see its own first step), without pulling
// in the rest of LoadConfig's Config-struct/Validate machinery. For standalone tools that don't
// run as one of the services LoadConfig's Validate switches on — e.g. cmd/bootstrap-service,
// whose own handful of ZITADEL_* env vars it reads directly — calling LoadConfig would either
// fail validation outright (it requires fields this tool doesn't use, like a database URL) or
// require inventing a fake service name just to satisfy it. This gives the same "pick up .env
// whether the working directory is the repo root, one level down, or two" behavior on its own.
func LoadDotEnv() {
	loadFirstExisting(".env", "../.env", "../../.env")
}

// loadFirstExisting tries each candidate path in order and loads the first one that opens
// successfully, then stops. gotenv.Load(filenames...) does NOT do this itself — confirmed by reading its source: it opens each given filename in sequence and returns
// immediately on the first one that fails to open, so a candidate list like
// gotenv.Load(".env", "../.env", "../../.env") only ever works if ".env" exists directly in the
// current working directory; every fallback after the first failure is silently never attempted.
// That broke this exact fallback list in practice: an IDE run of a cmd/<service> binary with no
// explicit working directory defaults to the package directory itself, two levels below the repo
// root, where no ".env"/"zitadel-bootstrap.env" exists directly — so nothing ever loaded.
func loadFirstExisting(candidates ...string) {
	for _, candidate := range candidates {
		if gotenv.Load(candidate) == nil {
			return
		}
	}
}

// resolveExistingPath returns the first of path, "../"+path, "../../"+path that actually exists
// on disk, or path unchanged if none do (an absolute path is returned as-is, since prefixing it
// with ".." would never resolve to anything real). This mirrors loadFirstExisting's working-
// directory fallback for any repo-root-relative path read directly by application code (not
// through gotenv), rather than requiring every such path's consumer to know the caller's CWD.
// ResolveExistingPath is used internally by LoadConfig (for ZitadelConfig.MachineKeyPath) and
// exported for standalone tools outside LoadConfig's own flow (e.g. cmd/bootstrap-service) that
// read a repo-root-relative path directly and hit the identical working-directory ambiguity
// LoadConfig's own fields do — see LoadDotEnv's doc comment for why those tools can't just call
// LoadConfig itself.
func ResolveExistingPath(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	for _, candidate := range []string{path, filepath.Join("..", path), filepath.Join("../..", path)} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return path
}

// ResolveWritablePath is ResolveExistingPath's counterpart for a path that doesn't exist yet
// because the caller is about to create it (e.g. cmd/bootstrap-service writing its output env
// file) — os.Stat-ing the path itself would never find anything, so this instead checks each
// candidate's containing directory, since that's what has to already exist for the write to
// succeed. Falls back to path unchanged if no candidate's directory exists either (the eventual
// write error will then point at exactly the path the caller asked for, not a guessed one).
func ResolveWritablePath(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	for _, candidate := range []string{path, filepath.Join("..", path), filepath.Join("../..", path)} {
		if info, err := os.Stat(filepath.Dir(candidate)); err == nil && info.IsDir() {
			return candidate
		}
	}
	return path
}

// LoadConfig loads configuration purely from environment variables and .env file (12-Factor standard)
func LoadConfig(serviceName string) (*Config, error) {
	// 1. Automatically load cmd/bootstrap-service's generated output (ZITADEL_CLIENT_ID/PROJECT_ID —
	// dynamically created at bootstrap time, so they can't be hardcoded in docker-compose.yml), plus
	// .env file if present in root or parent directories. The generated file goes first because
	// gotenv never overwrites a value that's already set: it describes the Zitadel instance that
	// actually exists, while a copy in .env goes stale at the next reset. A real environment
	// variable still overrides both. "/shared/..."
	// is where it lands inside a container (deployments/docker-compose.yml bind-mounts
	// ./zitadel-shared there); the "deployments/zitadel-shared/..." candidates are the same
	// bind-mounted directory seen from the host, for a service run locally (e.g. via an IDE)
	// outside docker-compose. All calls no-op gracefully when their paths don't exist, same as
	// the existing .env candidates already do on a deployment that doesn't have them.
	loadFirstExisting(
		"/shared/bootstrap.env",
		"deployments/zitadel-shared/bootstrap.env",
		"../deployments/zitadel-shared/bootstrap.env",
		"../../deployments/zitadel-shared/bootstrap.env",
		"/shared/zitadel-bootstrap.env",
		"deployments/zitadel-shared/zitadel-bootstrap.env",
		"../deployments/zitadel-shared/zitadel-bootstrap.env",
		// Two levels up: an IDE run config with no explicit working directory defaults to the
		// package directory itself (e.g. cmd/auth-service), which is two levels below the repo
		// root — verified against a live instance (GoLand run of auth-service hit this exact
		// case; the one-level-up candidate above only covers a working directory of the repo
		// root's immediate children, not cmd/<service>).
		"../../deployments/zitadel-shared/zitadel-bootstrap.env",
	)
	loadFirstExisting(".env", "../.env", "../../.env")

	v := viper.New()

	env := os.Getenv("APP_ENV")
	if env == "" {
		env = "development"
	}

	// Support environment variable substitution
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	// Explicit bindings for environment variables from .env
	_ = v.BindEnv("app_env", "APP_ENV")
	_ = v.BindEnv("port", "PORT")
	_ = v.BindEnv("web.allowed_origins", "CORS_ALLOWED_ORIGINS")
	_ = v.BindEnv("proxy.trusted_proxies", "TRUSTED_PROXIES")
	_ = v.BindEnv("database.url", "DATABASE_URL")
	_ = v.BindEnv("database.max_connections", "DATABASE_MAX_CONNECTIONS")
	_ = v.BindEnv("database.min_connections", "DATABASE_MIN_CONNECTIONS")
	_ = v.BindEnv("database.max_conn_lifetime", "DATABASE_MAX_CONN_LIFETIME")
	_ = v.BindEnv("database.max_conn_idle_time", "DATABASE_MAX_CONN_IDLE_TIME")
	_ = v.BindEnv("nats.url", "NATS_URL")
	_ = v.BindEnv("nats.outbox_poll_interval", "OUTBOX_POLL_INTERVAL")
	_ = v.BindEnv("nats.outbox_batch_size", "OUTBOX_BATCH_SIZE")
	_ = v.BindEnv("zitadel.url", "ZITADEL_URL")
	_ = v.BindEnv("zitadel.org_id", "ZITADEL_ORG_ID")
	_ = v.BindEnv("zitadel.project_id", "ZITADEL_PROJECT_ID")
	_ = v.BindEnv("zitadel.client_id", "ZITADEL_CLIENT_ID")
	_ = v.BindEnv("zitadel.redirect_uri", "ZITADEL_REDIRECT_URI")
	_ = v.BindEnv("zitadel.machine_key_path", "ZITADEL_MACHINE_KEY_PATH")
	_ = v.BindEnv("zitadel.host_header", "ZITADEL_HOST_HEADER")
	_ = v.BindEnv("zitadel.issuer", "ZITADEL_ISSUER")
	_ = v.BindEnv("internal.service_token_public_keys", "SERVICE_TOKEN_PUBLIC_KEYS")
	_ = v.BindEnv("internal.gateway_identity_private_key", "GATEWAY_IDENTITY_PRIVATE_KEY")
	_ = v.BindEnv("internal.gateway_identity_public_key", "GATEWAY_IDENTITY_PUBLIC_KEY")
	_ = v.BindEnv("internal.settings_encryption_key", "SETTINGS_ENCRYPTION_KEY")
	_ = v.BindEnv("zitadel.smtp_host_override", "ZITADEL_SMTP_HOST_OVERRIDE")

	// MinIO / S3 Storage bindings
	_ = v.BindEnv("storage.provider", "STORAGE_PROVIDER")
	_ = v.BindEnv("storage.endpoint", "MINIO_ENDPOINT")
	_ = v.BindEnv("storage.public_endpoint", "MINIO_PUBLIC_ENDPOINT")
	// Only the gateway's own key, limited to the two buckets: never the storage's root pair.
	_ = v.BindEnv("storage.access_key", "MINIO_ACCESS_KEY")
	_ = v.BindEnv("storage.secret_key", "MINIO_SECRET_KEY")
	_ = v.BindEnv("storage.use_ssl", "MINIO_USE_SSL")
	_ = v.BindEnv("storage.public_bucket", "MINIO_PUBLIC_BUCKET")
	_ = v.BindEnv("storage.private_bucket", "MINIO_PRIVATE_BUCKET")
	_ = v.BindEnv("storage.presigned_ttl", "STORAGE_PRESIGNED_TTL", "MINIO_PRESIGNED_TTL")
	_ = v.BindEnv("storage.enable_presigned_routes", "STORAGE_ENABLE_PRESIGNED_ROUTES")
	_ = v.BindEnv("storage.max_small_upload_size", "STORAGE_MAX_SMALL_UPLOAD_SIZE", "MAX_UPLOAD_SIZE")
	_ = v.BindEnv("storage.max_large_upload_size", "STORAGE_MAX_LARGE_UPLOAD_SIZE", "MAX_LARGE_UPLOAD_SIZE")
	_ = v.BindEnv("services.auth_service.host", "AUTH_SERVICE_HOST", "SERVICES_AUTH_SERVICE_HOST")
	_ = v.BindEnv("services.auth_service.url", "AUTH_SERVICE_URL", "SERVICES_AUTH_SERVICE_URL")
	_ = v.BindEnv("services.auth_service.port", "AUTH_SERVICE_PORT")
	_ = v.BindEnv("services.tenant_service.host", "TENANT_SERVICE_HOST", "SERVICES_TENANT_SERVICE_HOST")
	_ = v.BindEnv("services.tenant_service.url", "TENANT_SERVICE_URL", "SERVICES_TENANT_SERVICE_URL")
	_ = v.BindEnv("services.tenant_service.port", "TENANT_SERVICE_PORT")
	_ = v.BindEnv("services.academic_service.host", "ACADEMIC_SERVICE_HOST", "SERVICES_ACADEMIC_SERVICE_HOST")
	_ = v.BindEnv("services.academic_service.url", "ACADEMIC_SERVICE_URL", "SERVICES_ACADEMIC_SERVICE_URL")
	_ = v.BindEnv("services.academic_service.port", "ACADEMIC_SERVICE_PORT")
	_ = v.BindEnv("services.member_service.host", "MEMBER_SERVICE_HOST", "SERVICES_MEMBER_SERVICE_HOST")
	_ = v.BindEnv("services.member_service.url", "MEMBER_SERVICE_URL", "SERVICES_MEMBER_SERVICE_URL")
	_ = v.BindEnv("services.member_service.port", "MEMBER_SERVICE_PORT")
	_ = v.BindEnv("services.assessment_service.host", "ASSESSMENT_SERVICE_HOST", "SERVICES_ASSESSMENT_SERVICE_HOST")
	_ = v.BindEnv("services.assessment_service.url", "ASSESSMENT_SERVICE_URL", "SERVICES_ASSESSMENT_SERVICE_URL")
	_ = v.BindEnv("services.assessment_service.port", "ASSESSMENT_SERVICE_PORT")
	_ = v.BindEnv("services.notification_service.host", "NOTIFICATION_SERVICE_HOST", "SERVICES_NOTIFICATION_SERVICE_HOST")
	_ = v.BindEnv("services.notification_service.url", "NOTIFICATION_SERVICE_URL", "SERVICES_NOTIFICATION_SERVICE_URL")
	_ = v.BindEnv("services.notification_service.port", "NOTIFICATION_SERVICE_PORT")
	_ = v.BindEnv("services.finance_service.host", "FINANCE_SERVICE_HOST", "SERVICES_FINANCE_SERVICE_HOST")
	_ = v.BindEnv("services.finance_service.url", "FINANCE_SERVICE_URL", "SERVICES_FINANCE_SERVICE_URL")
	_ = v.BindEnv("services.finance_service.port", "FINANCE_SERVICE_PORT")
	_ = v.BindEnv("services.asset_service.host", "ASSET_SERVICE_HOST", "SERVICES_ASSET_SERVICE_HOST")
	_ = v.BindEnv("services.asset_service.url", "ASSET_SERVICE_URL", "SERVICES_ASSET_SERVICE_URL")
	_ = v.BindEnv("services.asset_service.port", "ASSET_SERVICE_PORT")
	_ = v.BindEnv("services.billing_service.host", "BILLING_SERVICE_HOST", "SERVICES_BILLING_SERVICE_HOST")
	_ = v.BindEnv("services.billing_service.url", "BILLING_SERVICE_URL", "SERVICES_BILLING_SERVICE_URL")
	_ = v.BindEnv("services.billing_service.port", "BILLING_SERVICE_PORT")
	_ = v.BindEnv("services.payroll_service.host", "PAYROLL_SERVICE_HOST", "SERVICES_PAYROLL_SERVICE_HOST")
	_ = v.BindEnv("services.payroll_service.url", "PAYROLL_SERVICE_URL", "SERVICES_PAYROLL_SERVICE_URL")
	_ = v.BindEnv("services.payroll_service.port", "PAYROLL_SERVICE_PORT")
	_ = v.BindEnv("webpush.vapid_public_key", "WEBPUSH_VAPID_PUBLIC_KEY")
	_ = v.BindEnv("webpush.vapid_private_key", "WEBPUSH_VAPID_PRIVATE_KEY")
	_ = v.BindEnv("webpush.subject", "WEBPUSH_SUBJECT")
	_ = v.BindEnv("webpush.workers", "WEBPUSH_WORKERS")

	// Operational Defaults (Pool limits & timeouts)
	v.SetDefault("app_env", env)
	v.SetDefault("port", 8000)
	// 7 services share one Postgres (default max_connections 100) with Zitadel, so 7 x 10 leaves room.
	v.SetDefault("database.max_connections", 10)
	v.SetDefault("webpush.workers", 8)
	v.SetDefault("database.min_connections", 2)
	v.SetDefault("database.max_conn_lifetime", "1h")
	v.SetDefault("database.max_conn_idle_time", "15m")

	// Storage Defaults
	v.SetDefault("auth.login_hint_secret", "")
	v.SetDefault("auth.sealing_key", "")
	v.SetDefault("web.base_url", "http://localhost:3000")
	v.SetDefault("web.allowed_origins", "")

	v.SetDefault("proxy.trusted_proxies", "127.0.0.1,::1")
	v.SetDefault("proxy.timeout", "12s")
	v.SetDefault("proxy.breaker_failure_threshold", 5)
	v.SetDefault("proxy.breaker_open_timeout", "30s")
	v.SetDefault("proxy.breaker_half_open_max_requests", 1)

	v.SetDefault("storage.provider", "minio")
	v.SetDefault("storage.endpoint", "localhost:9000")
	v.SetDefault("storage.use_ssl", false)
	v.SetDefault("storage.public_bucket", "skool-public")
	v.SetDefault("storage.private_bucket", "skool-private")
	v.SetDefault("storage.presigned_ttl", "15m")
	v.SetDefault("storage.max_small_upload_size", MaxDirectUploadSize)
	v.SetDefault("storage.max_large_upload_size", int64(5*1024*1024*1024))

	// Microservice Host & Port Defaults (127.0.0.1 for local host, container names in Docker/K8s)
	v.SetDefault("services.api_gateway.host", "127.0.0.1")
	v.SetDefault("services.api_gateway.port", 8000)
	v.SetDefault("services.auth_service.host", "127.0.0.1")
	v.SetDefault("services.auth_service.port", 8081)
	v.SetDefault("services.tenant_service.host", "127.0.0.1")
	v.SetDefault("nats.url", "nats://localhost:4222")
	v.SetDefault("nats.outbox_poll_interval", "2s")
	v.SetDefault("nats.outbox_batch_size", 100)
	v.SetDefault("services.tenant_service.port", 8082)
	v.SetDefault("services.academic_service.host", "127.0.0.1")
	v.SetDefault("services.academic_service.port", 8083)
	v.SetDefault("services.member_service.host", "127.0.0.1")
	v.SetDefault("services.member_service.port", 8084)
	v.SetDefault("services.assessment_service.host", "127.0.0.1")
	v.SetDefault("services.assessment_service.port", 8085)
	v.SetDefault("services.notification_service.host", "127.0.0.1")
	v.SetDefault("services.notification_service.port", 8086)
	v.SetDefault("services.finance_service.host", "127.0.0.1")
	v.SetDefault("services.finance_service.port", 8087)
	v.SetDefault("services.asset_service.host", "127.0.0.1")
	v.SetDefault("services.asset_service.port", 8088)
	// 8091: 8089 is payroll-service's and 8090 Zitadel's API on the host.
	v.SetDefault("services.billing_service.host", "127.0.0.1")
	v.SetDefault("services.billing_service.port", 8091)
	v.SetDefault("services.payroll_service.host", "127.0.0.1")
	// 8090 is zitadel-api's host port.
	v.SetDefault("services.payroll_service.port", 8089)

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("failed to unmarshal configuration: %w", err)
	}

	// Each service reads only its own service-token key, so one shared .env can hold them all locally.
	cfg.Internal.ServiceTokenKey = os.Getenv(servicetoken.PrivateKeyEnv(serviceName))

	// Service-specific port and database URL overrides helper
	switch serviceName {
	case "auth-service":
		if cfg.Services.AuthService.Port != 0 {
			cfg.Port = cfg.Services.AuthService.Port
		}
		if authDB := os.Getenv("AUTH_DATABASE_URL"); authDB != "" {
			cfg.Database.URL = authDB
		}
	case "tenant-service":
		if cfg.Services.TenantService.Port != 0 {
			cfg.Port = cfg.Services.TenantService.Port
		}
		if tenantDB := os.Getenv("TENANT_DATABASE_URL"); tenantDB != "" {
			cfg.Database.URL = tenantDB
		}
	case "academic-service":
		if cfg.Services.AcademicService.Port != 0 {
			cfg.Port = cfg.Services.AcademicService.Port
		}
		if academicDB := os.Getenv("ACADEMIC_DATABASE_URL"); academicDB != "" {
			cfg.Database.URL = academicDB
		}
	case "member-service":
		if cfg.Services.MemberService.Port != 0 {
			cfg.Port = cfg.Services.MemberService.Port
		}
		if memberDB := os.Getenv("MEMBER_DATABASE_URL"); memberDB != "" {
			cfg.Database.URL = memberDB
		}
	case "assessment-service":
		if cfg.Services.AssessmentService.Port != 0 {
			cfg.Port = cfg.Services.AssessmentService.Port
		}
		if assessDB := os.Getenv("ASSESSMENT_DATABASE_URL"); assessDB != "" {
			cfg.Database.URL = assessDB
		}
	case "notification-service":
		if cfg.Services.NotificationService.Port != 0 {
			cfg.Port = cfg.Services.NotificationService.Port
		}
		if notifDB := os.Getenv("NOTIFICATION_DATABASE_URL"); notifDB != "" {
			cfg.Database.URL = notifDB
		}
	case "finance-service":
		if cfg.Services.FinanceService.Port != 0 {
			cfg.Port = cfg.Services.FinanceService.Port
		}
		if financeDB := os.Getenv("FINANCE_DATABASE_URL"); financeDB != "" {
			cfg.Database.URL = financeDB
		}
	case "asset-service":
		if cfg.Services.AssetService.Port != 0 {
			cfg.Port = cfg.Services.AssetService.Port
		}
	case "billing-service":
		if cfg.Services.BillingService.Port != 0 {
			cfg.Port = cfg.Services.BillingService.Port
		}
		if billingDB := os.Getenv("BILLING_DATABASE_URL"); billingDB != "" {
			cfg.Database.URL = billingDB
		}
	case "payroll-service":
		if cfg.Services.PayrollService.Port != 0 {
			cfg.Port = cfg.Services.PayrollService.Port
		}
		if payrollDB := os.Getenv("PAYROLL_DATABASE_URL"); payrollDB != "" {
			cfg.Database.URL = payrollDB
		}
	}

	// ZITADEL_MACHINE_KEY_PATH is written relative to the repo root (deployments/zitadel-shared/...,
	// the same convention as the zitadel-bootstrap.env candidates above), so it's subject to the
	// exact same working-directory problem: a plain os.ReadFile of it later (pkg/zitadel's
	// readMachineKeyFile) only succeeds if the process's CWD happens to be the repo root. Resolve
	// it the same way here rather than leave that file read to fail downstream.
	if cfg.Zitadel.MachineKeyPath != "" {
		cfg.Zitadel.MachineKeyPath = ResolveExistingPath(cfg.Zitadel.MachineKeyPath)
	}

	// Fail Fast: Validate all required configuration properties
	if err := cfg.Validate(serviceName); err != nil {
		return nil, fmt.Errorf("config validation error for [%s]: %w", serviceName, err)
	}

	return &cfg, nil
}

// Validate checks that all required configuration settings are present and valid
func (c *Config) Validate(serviceName ...string) error {
	var missing []string

	sName := ""
	if len(serviceName) > 0 {
		sName = serviceName[0]
	}

	if c.AppEnv == "" {
		missing = append(missing, "app_env (APP_ENV) is required")
	}
	if c.Port <= 0 || c.Port > 65535 {
		missing = append(missing, fmt.Sprintf("port %d is invalid (must be 1-65535)", c.Port))
	}

	// Database URL is required for stateful microservices: every service but the gateway and
	// asset-service (files only, in object storage) has its own database and won't start until its
	// migrations have been applied there.
	if sName != "api-gateway" && sName != "asset-service" {
		if c.Database.URL == "" {
			missing = append(missing, fmt.Sprintf("database URL is required for [%s]", sName))
		}
	}

	// Every service verifies bearer-token signatures against Zitadel's published keys (see
	// middleware.UserIdentityMiddleware), so all of them need its URL. Only api-gateway
	// (metadata enrichment) and auth-service (admin API calls) need service-account credentials.
	if sName != "" && c.Zitadel.URL == "" {
		missing = append(missing, "zitadel.url (ZITADEL_URL) is required")
	}
	if sName == "api-gateway" || sName == "auth-service" {
		if c.Zitadel.MachineKeyPath == "" {
			missing = append(missing, "zitadel.machine_key_path (ZITADEL_MACHINE_KEY_PATH) is required")
		}
	}
	if sName == "auth-service" {
		if c.Zitadel.ProjectID == "" {
			missing = append(missing, "zitadel.project_id (ZITADEL_PROJECT_ID) is required")
		}
		if c.Zitadel.ClientID == "" {
			missing = append(missing, "zitadel.client_id (ZITADEL_CLIENT_ID) is required")
		}
		if c.Zitadel.RedirectURI == "" {
			missing = append(missing, "zitadel.redirect_uri (ZITADEL_REDIRECT_URI) is required")
		}
	}

	// Services call each other's /internal routes with tokens signed by their own Ed25519 keys
	// (pkg/memberclient, pkg/tenantclient, pkg/platformclient). The gateway signs an identity
	// assertion for every request it proxies with its identity key, and each service verifies it
	// with the public key (middleware.UserIdentityMiddleware). See pkg/servicetoken.
	switch sName {
	case "api-gateway", "auth-service", "tenant-service", "academic-service", "member-service",
		"assessment-service", "notification-service", "finance-service", "asset-service", "payroll-service", "billing-service":
		missing = append(missing, c.identityKeyProblems(sName)...)
		missing = append(missing, c.serviceTokenKeyProblems(sName)...)
	}

	if sName == "auth-service" && len(c.Auth.SealingKey) < MinAuthSealingKeyLength {
		missing = append(missing, fmt.Sprintf("auth.sealing_key (AUTH_SEALING_KEY) is required and must be at least %d characters", MinAuthSealingKeyLength))
	}

	if sName == "tenant-service" && len(c.Internal.SettingsEncryptionKey) < secretbox.MinKeyLength {
		missing = append(missing, fmt.Sprintf("internal.settings_encryption_key (SETTINGS_ENCRYPTION_KEY) is required and must be at least %d characters", secretbox.MinKeyLength))
	}

	if sName == "asset-service" {
		missing = append(missing, c.storagePublicEndpointProblems()...)
	}

	if c.AppEnv == "production" {
		missing = append(missing, c.productionProblems(sName)...)
	}

	if len(missing) > 0 {
		return fmt.Errorf("missing or invalid required properties:\n  • %s", strings.Join(missing, "\n  • "))
	}
	return nil
}

// DevGatewayIdentityPublicKey is the public half of the development identity key pair committed in
// deployments/docker-compose.yml and .env.example. Production refuses it (see productionProblems).
const DevGatewayIdentityPublicKey = "Vgco2sNhxk0KKV108SCMFz+QVFe6Rq1Q+y+z8obwC1o="

// identityKeyProblems checks the gateway identity key a service needs: api-gateway signs
// assertions, so it needs the private key; every other service only verifies them, so it needs
// the public key. (Production also refuses the private key anywhere but the gateway; see
// productionProblems. Locally, `make run` starts every service from one shared .env.)
func (c *Config) identityKeyProblems(service string) []string {
	if service == "api-gateway" {
		if _, err := servicetoken.ParseIdentityPrivateKey(c.Internal.GatewayIdentityPrivateKey); err != nil {
			return []string{fmt.Sprintf("internal.gateway_identity_private_key (GATEWAY_IDENTITY_PRIVATE_KEY) is required: base64 of a 32-byte Ed25519 seed (%v)", err)}
		}
		return nil
	}
	if _, err := servicetoken.ParseIdentityPublicKey(c.Internal.GatewayIdentityPublicKey); err != nil {
		return []string{fmt.Sprintf("internal.gateway_identity_public_key (GATEWAY_IDENTITY_PUBLIC_KEY) is required: base64 of a 32-byte Ed25519 public key (%v)", err)}
	}
	return nil
}

// usesDevIdentityKey reports whether this service's identity key (the public key, or for the
// gateway the public half of its private key) is the committed development pair.
func (c *Config) usesDevIdentityKey() bool {
	if strings.TrimSpace(c.Internal.GatewayIdentityPublicKey) == DevGatewayIdentityPublicKey {
		return true
	}
	private, err := servicetoken.ParseIdentityPrivateKey(c.Internal.GatewayIdentityPrivateKey)
	if err != nil {
		return false
	}
	public, err := servicetoken.ParseIdentityPublicKey(DevGatewayIdentityPublicKey)
	return err == nil && public.Equal(private.Public())
}

// serviceTokenKeyProblems checks the service-token keys a service needs: its own private key if it
// calls another service (servicetoken.Callers), and the public key of every caller
// servicetoken.AllowedCallers lets in if it serves /internal routes.
func (c *Config) serviceTokenKeyProblems(service string) []string {
	var problems []string
	if servicetoken.IsCaller(service) {
		if _, err := servicetoken.ParsePrivateKey(c.Internal.ServiceTokenKey); err != nil {
			problems = append(problems, fmt.Sprintf("%s is required: base64 of a 32-byte Ed25519 seed (%v)", servicetoken.PrivateKeyEnv(service), err))
		}
	}
	callers := servicetoken.AllowedCallers[service]
	if len(callers) == 0 {
		return problems
	}
	keys, err := servicetoken.ParsePublicKeys(c.Internal.ServiceTokenPublicKeys)
	if err != nil {
		return append(problems, fmt.Sprintf("internal.service_token_public_keys (SERVICE_TOKEN_PUBLIC_KEYS) is invalid: %v", err))
	}
	for _, caller := range callers {
		if _, ok := keys[caller]; !ok {
			problems = append(problems, fmt.Sprintf("internal.service_token_public_keys (SERVICE_TOKEN_PUBLIC_KEYS) needs a key for %s, which calls %s", caller, service))
		}
	}
	return problems
}

// DevServiceTokenPublicKeys are the public halves of the development service-token key pairs
// committed in deployments/docker-compose.yml and .env.example. Production refuses them.
var DevServiceTokenPublicKeys = map[string]string{
	"api-gateway":          "chmEOJNnBIQSYRm9xDHjNuovZhjZRMGnGB9ruymkW+8=",
	"academic-service":     "pbpLhZExHZNqDKjrGCnNMLBaIyZqaUpkws24kI5/dZw=",
	"auth-service":         "FNpmclNIszczRXRKFoD14KRXUsC9vwVADoAhfpTsAU8=",
	"tenant-service":       "OQq2D8e2AUzmVh8WVL69fZSprvGDt+Q9WJ4P6+oyn3I=",
	"notification-service": "0NyGxhSpC4OTwETcTiQHYKdajQdhVs20w+CFqOGU2oE=",
	"assessment-service":   "Qy8gdMqyMA8NEC9DPaai+dmCG6/t7VniWVLCPihJkEs=",
	"finance-service":      "qfloIYK5IV1wZMhJNmpGpQO2+S1D3RIzg0MCsMN1/mU=",
	"member-service":       "5nu4FqqaBej/tMHpUfZJiO+2LvfkXIsxTuYES8lgQbk=",
	"asset-service":        "wEwYpe/B3n4K9GYFQyJXrOZRSBF1LS2bWtsSYlQdg5U=",
	"billing-service":      "FcwO7CAiwtf7XIgTKU7vdFtiqBLZ6KrzUAfhAWJ9aAI=",
	"payroll-service":      "ho586jylG15Nv2lX7eoF2MVgDbVvTLXwXWbkuEGT+q0=",
}

// usesDevServiceTokenKey reports whether this service's own service-token key, or any caller key
// it trusts, is a committed development key.
func (c *Config) usesDevServiceTokenKey() bool {
	isDev := func(public ed25519.PublicKey) bool {
		encoded := base64.StdEncoding.EncodeToString(public)
		for _, dev := range DevServiceTokenPublicKeys {
			if encoded == dev {
				return true
			}
		}
		return false
	}
	if private, err := servicetoken.ParsePrivateKey(c.Internal.ServiceTokenKey); err == nil && isDev(private.Public().(ed25519.PublicKey)) {
		return true
	}
	keys, err := servicetoken.ParsePublicKeys(c.Internal.ServiceTokenPublicKeys)
	if err != nil {
		return false
	}
	for _, key := range keys {
		if isDev(key) {
			return true
		}
	}
	return false
}

// storagePublicEndpointProblems refuses a public storage address on the web client's host or a name
// under it. Storage answers with its own headers and none of the gateway's limits, so on the site's
// domain it would serve stored files as the site, with the site's cookies.
func (c *Config) storagePublicEndpointProblems() []string {
	endpoint := strings.TrimSpace(c.Storage.PublicEndpoint)
	if endpoint == "" {
		return nil
	}
	const name = "storage.public_endpoint (MINIO_PUBLIC_ENDPOINT)"
	storageHost := urlHostname(endpoint)
	if storageHost == "" {
		return []string{name + " is not a valid address"}
	}
	siteHost := urlHostname(c.Web.BaseURL)
	if siteHost != "" && (storageHost == siteHost || strings.HasSuffix(storageHost, "."+siteHost)) {
		return []string{name + " must not be on the web client's domain (WEB_BASE_URL)"}
	}
	return nil
}

// urlHostname is the lower-case host name of an address, with or without a scheme, and without its
// port or a trailing dot; empty when there is none.
func urlHostname(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
}

// unsafeStorageCredential reports whether a storage key or secret is absent or publicly known.
func unsafeStorageCredential(value string) bool {
	return strings.TrimSpace(value) == "" || value == "minioadmin" || strings.Contains(value, "change-me")
}

// productionProblems lists settings that work on a developer's machine but must not reach production:
// values that are public in this repository, and defaults that assume everything runs on localhost.
func (c *Config) productionProblems(service string) []string {
	var problems []string
	if c.usesDevServiceTokenKey() {
		problems = append(problems, "a service-token key (SERVICE_TOKEN_KEY_*, SERVICE_TOKEN_PUBLIC_KEYS) is still a development key; run `make service-keys`")
	}
	if strings.Contains(c.Database.URL, ":postgrespassword@") {
		problems = append(problems, "database URL uses the development password")
	}
	if strings.Contains(c.Internal.SettingsEncryptionKey, "dev-only") {
		problems = append(problems, "internal.settings_encryption_key (SETTINGS_ENCRYPTION_KEY) is still the development value")
	}
	if c.usesDevIdentityKey() {
		problems = append(problems, "the gateway identity key pair (GATEWAY_IDENTITY_PRIVATE_KEY, GATEWAY_IDENTITY_PUBLIC_KEY) is still the development pair; run `make identity-keys`")
	}
	// A service holding the gateway's private key could forge identity assertions, which is the
	// one thing the key pair exists to prevent.
	if service != "api-gateway" && c.Internal.GatewayIdentityPrivateKey != "" {
		problems = append(problems, "internal.gateway_identity_private_key (GATEWAY_IDENTITY_PRIVATE_KEY) must be given only to api-gateway")
	}
	if c.Zitadel.SMTPHostOverride != "" {
		problems = append(problems, "zitadel.smtp_host_override (ZITADEL_SMTP_HOST_OVERRIDE) is for local development only")
	}
	switch service {
	case "asset-service":
		if unsafeStorageCredential(c.Storage.AccessKey) || unsafeStorageCredential(c.Storage.SecretKey) {
			problems = append(problems, "storage credentials (MINIO_ACCESS_KEY, MINIO_SECRET_KEY) are missing, the placeholder of .env.example, or the well-known minioadmin")
		}
	case "api-gateway":
		if strings.TrimSpace(c.Proxy.TrustedProxies) == "" || c.Proxy.TrustedProxies == "127.0.0.1,::1" {
			problems = append(problems, "proxy.trusted_proxies (TRUSTED_PROXIES) must name the web client, or all its users share one rate limit")
		}
		if strings.Contains(c.Web.BaseURL, "localhost") {
			problems = append(problems, "web.base_url (WEB_BASE_URL) still points at localhost")
		}
	case "auth-service":
		if c.Auth.LoginHintSecret == "" || strings.Contains(c.Auth.LoginHintSecret, "dev-only") {
			problems = append(problems, "auth.login_hint_secret (AUTH_LOGIN_HINT_SECRET) must be set to a real secret")
		}
		if strings.Contains(c.Auth.SealingKey, "dev-only") {
			problems = append(problems, "auth.sealing_key (AUTH_SEALING_KEY) is still the development value")
		}
		if strings.Contains(c.Web.BaseURL, "localhost") {
			problems = append(problems, "web.base_url (WEB_BASE_URL) still points at localhost")
		}
	case "notification-service":
		if strings.Contains(c.Web.BaseURL, "localhost") {
			problems = append(problems, "web.base_url (WEB_BASE_URL) still points at localhost")
		}
		if strings.Contains(c.WebPush.Subject, "example.invalid") {
			problems = append(problems, "webpush.subject (WEBPUSH_SUBJECT) still uses the local example.invalid placeholder")
		}
	}
	return problems
}
