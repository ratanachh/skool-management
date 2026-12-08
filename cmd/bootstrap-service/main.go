// Command bootstrap-service is a centralized one-shot setup tool, run once at stack startup
// (mirroring the existing minio-init-buckets one-shot container pattern), that provisions Zitadel
// and the service databases for local development and initial deployment. What it does is in
// internal/bootstrap/service; this file reads the environment and wires the run.
package main

import (
	"context"
	"log"
	"os"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/internal/bootstrap/domain"
	"github.com/ratanachh/skool-management/internal/bootstrap/infrastructure"
	"github.com/ratanachh/skool-management/internal/bootstrap/service"
	"github.com/ratanachh/skool-management/pkg/config"
	zitadelClient "github.com/ratanachh/skool-management/pkg/zitadel"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	config.LoadDotEnv()

	baseURL := strings.TrimRight(mustEnv("ZITADEL_URL"), "/")
	machineKeyPath := config.ResolveExistingPath(mustEnv("ZITADEL_MACHINE_KEY_PATH"))
	hostHeader := envOr("ZITADEL_HOST_HEADER", "")

	cfg := service.Config{
		OutputPath:         config.ResolveWritablePath(envOr("BOOTSTRAP_OUTPUT_PATH", envOr("ZITADEL_BOOTSTRAP_OUTPUT_PATH", "/shared/zitadel-bootstrap.env"))),
		LoginPATPath:       config.ResolveWritablePath(envOr("ZITADEL_LOGIN_PAT_OUTPUT_PATH", "/shared/login-client.pat")),
		LoginBaseURI:       envOr("ZITADEL_LOGIN_BASE_URI", "http://localhost:5001/ui/v2/login"),
		DefaultRedirectURI: envOr("ZITADEL_DEFAULT_REDIRECT_URI", "http://localhost:8090/ui/console"),
		AppRedirectURI:     envOr("ZITADEL_APP_REDIRECT_URI", "http://auth-service:8081/internal/zitadel/callback"),
		SeedDemoData:       os.Getenv("SEED_DEMO_DATA"),
		AppEnv:             os.Getenv("APP_ENV"),
		AcademicDBURL:      envOr("ACADEMIC_DATABASE_URL", ""),
		MemberDBURL:        envOr("MEMBER_DATABASE_URL", ""),
		TenantDBURL:        envOr("TENANT_DATABASE_URL", ""),
		Getenv:             os.Getenv, // INITIAL_ADMIN_USERNAME, _EMAIL, _PASSWORD, _FIRST_NAME, _LAST_NAME
	}
	deps := service.Deps{
		Tokens:        zitadelClient.NewServiceAccountTokenSource(baseURL, machineKeyPath, hostHeader),
		ServiceUserID: func() (string, error) { return zitadelClient.MachineKeyUserID(machineKeyPath) },
		Zitadel:       infrastructure.NewZitadelAdmin(baseURL, infrastructure.NewHTTPSend(hostHeader)),
		Users: func(projectID string) domain.UserEnsurer {
			tokens := zitadelClient.NewServiceAccountTokenSource(baseURL, machineKeyPath, hostHeader)
			return zitadelClient.NewClient(baseURL, "", projectID, "", "", tokens, hostHeader)
		},
		Seeds:       infrastructure.Seeds{},
		WriteOutput: infrastructure.WriteOutputEnvFile,
	}
	if err := service.Run(ctx, cfg, deps); err != nil {
		log.Fatalf("bootstrap-service: %v", err)
	}
}

func mustEnv(key string) string {
	v := os.Getenv(key)
	if v == "" {
		log.Fatalf("bootstrap-service: required env var %s is not set", key)
	}
	return v
}

func envOr(key string, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
