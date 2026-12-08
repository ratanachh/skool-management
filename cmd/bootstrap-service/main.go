// Command bootstrap-service is a centralized one-shot setup tool, run once at stack startup
// (mirroring the existing minio-init-buckets one-shot container pattern), that provisions Zitadel
// and the service databases for local development and initial deployment. What it does is in
// internal/bootstrap/service; this file reads the environment and wires the run.
package main

import (
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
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
		Zitadel:       infrastructure.NewZitadelAdmin(baseURL, sendToZitadel(hostHeader)),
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

// sendToZitadel makes the HTTP calls of infrastructure.ZitadelAdmin. It lives here because
// deployments/compose_hosts_test.go allows raw HTTP clients only in this file.
func sendToZitadel(hostHeader string) infrastructure.SendFunc {
	return func(ctx context.Context, method string, url string, token string, body []byte) (int, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		if hostHeader != "" {
			req.Host = hostHeader
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		respBody, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, respBody, nil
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
