// Package service runs bootstrap-service's one-shot setup of a Skool cluster, in order:
//
//  1. Zitadel Identity Provider: Project + Application matching the "skool-backend" client,
//     IAM roles, service account IAM_LOGIN_CLIENT permissions, Login V2 baseUri, lockdown policies,
//     the initial super admin and, with SEED_DEMO_DATA=true, the demo users.
//  2. Multi-tenant School Database: with SEED_DEMO_DATA=true, the demo school tenants (Greenwood,
//     Oakridge) and their academic and member data.
//  3. Platform Settings Database: the default platform settings (storage, SMTP, maintenance,
//     localization) in the platform_settings table.
package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/ratanachh/skool-management/internal/bootstrap/domain"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

const (
	projectName = "skool-management"
	appName     = "skool-backend"

	tokenAttempts      = 30
	tokenRetryInterval = 2 * time.Second
)

// Config is what the run is told by its environment. Empty database URLs are skipped.
type Config struct {
	OutputPath         string // BOOTSTRAP_OUTPUT_PATH, else ZITADEL_BOOTSTRAP_OUTPUT_PATH
	LoginPATPath       string // ZITADEL_LOGIN_PAT_OUTPUT_PATH
	LoginBaseURI       string // ZITADEL_LOGIN_BASE_URI
	DefaultRedirectURI string // ZITADEL_DEFAULT_REDIRECT_URI
	AppRedirectURI     string // ZITADEL_APP_REDIRECT_URI
	SeedDemoData       string // SEED_DEMO_DATA
	AppEnv             string // APP_ENV
	AcademicDBURL      string // ACADEMIC_DATABASE_URL
	MemberDBURL        string // MEMBER_DATABASE_URL
	TenantDBURL        string // TENANT_DATABASE_URL
	// Getenv reads INITIAL_ADMIN_*. They are read only once Zitadel is set up, as before.
	Getenv func(key string) string
}

// TokenSource issues the service account's access tokens. Satisfied by
// *zitadel.ServiceAccountTokenSource.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// Zitadel sets up the IdP instance. Satisfied by *infrastructure.ZitadelAdmin.
type Zitadel interface {
	EnsureLoginClientRole(ctx context.Context, token string, userID string) error
	EnsureLoginClientPAT(ctx context.Context, token string, userID string, outputPath string) error
	EnsureLoginV2Feature(ctx context.Context, token string, baseURI string) error
	EnsureLoginPolicyLockdown(ctx context.Context, token string, defaultRedirectURI string) error
	EnsurePasswordChangeNotificationDisabled(ctx context.Context, token string) error
	EnsureProject(ctx context.Context, token string, name string) (string, error)
	EnsureApplication(ctx context.Context, token string, projectID string, name string, redirectURI string) (string, error)
	EnsureProjectRoleAssertion(ctx context.Context, token string, projectID string) error
	EnsureAccessTokenRoleAssertion(ctx context.Context, token string, projectID string, name string) error
	EnsureProjectRole(ctx context.Context, token string, projectID string, roleKey string) error
}

// Seeds writes seed data. Satisfied by infrastructure.Seeds.
type Seeds interface {
	EnsureSeedUsers(ctx context.Context, users domain.UserEnsurer) (domain.SeededUsers, error)
	EnsureDemoSchoolData(ctx context.Context, academicDBURL string, memberDBURL string, users domain.SeededUsers) error
	EnsureTenantDatabase(ctx context.Context, dbURL string, demoData bool) error
}

// Deps are the run's collaborators, wired by cmd/bootstrap-service.
type Deps struct {
	Tokens        TokenSource
	ServiceUserID func() (string, error)
	Zitadel       Zitadel
	// Users returns a client that creates users in the given project.
	Users       func(projectID string) domain.UserEnsurer
	Seeds       Seeds
	WriteOutput func(path string, values map[string]string) error
	// Wait pauses between token attempts; nil means time.After.
	Wait func(d time.Duration) <-chan time.Time
}

// DemoDataEnabled reports whether SEED_DEMO_DATA opts in to the demo schools and users. Their passwords
// are in this repository, so anything but an explicit "true" means no.
func DemoDataEnabled(value string) bool {
	return value == "true"
}

// Run sets up Zitadel and the databases. It returns an error for a failure the cluster can't start
// without; a failed seed is only logged.
func Run(ctx context.Context, cfg Config, deps Deps) error {
	token, err := retryToken(ctx, deps)
	if err != nil {
		return fmt.Errorf("failed to authenticate service user: %w", err)
	}
	serviceUserID, err := deps.ServiceUserID()
	if err != nil {
		return fmt.Errorf("failed to read service account user id: %w", err)
	}
	z := deps.Zitadel
	if err := z.EnsureLoginClientRole(ctx, token, serviceUserID); err != nil {
		return fmt.Errorf("failed to grant IAM_LOGIN_CLIENT role: %w", err)
	}
	if err := z.EnsureLoginClientPAT(ctx, token, serviceUserID, cfg.LoginPATPath); err != nil {
		return fmt.Errorf("failed to ensure login-client PAT: %w", err)
	}
	if err := z.EnsureLoginV2Feature(ctx, token, cfg.LoginBaseURI); err != nil {
		return fmt.Errorf("failed to enable loginV2 feature: %w", err)
	}
	if err := z.EnsureLoginPolicyLockdown(ctx, token, cfg.DefaultRedirectURI); err != nil {
		return fmt.Errorf("failed to lock down the login policy: %w", err)
	}
	if err := z.EnsurePasswordChangeNotificationDisabled(ctx, token); err != nil {
		return fmt.Errorf("failed to disable Zitadel's password-change email: %w", err)
	}
	projectID, err := z.EnsureProject(ctx, token, projectName)
	if err != nil {
		return fmt.Errorf("failed to ensure project: %w", err)
	}
	clientID, err := z.EnsureApplication(ctx, token, projectID, appName, cfg.AppRedirectURI)
	if err != nil {
		return fmt.Errorf("failed to ensure application: %w", err)
	}

	// Put each user's role in their access token (the web client reads it from there).
	if err := z.EnsureProjectRoleAssertion(ctx, token, projectID); err != nil {
		return err
	}
	if err := z.EnsureAccessTokenRoleAssertion(ctx, token, projectID, appName); err != nil {
		return err
	}
	for _, role := range rbac.Roles() {
		if err := z.EnsureProjectRole(ctx, token, projectID, string(role)); err != nil {
			return fmt.Errorf("failed to ensure role %s: %w", role, err)
		}
	}

	// The first super admin of a real deployment. A partial or failed setup stops here rather than
	// finishing with nobody able to sign in.
	admin, err := InitialAdminFromEnv(cfg.Getenv)
	if err != nil {
		return err
	}
	if admin != nil {
		if err := EnsureInitialAdmin(ctx, deps.Users(projectID), *admin); err != nil {
			return err
		}
		log.Printf("bootstrap-service: ensured initial admin %s", admin.Username)
	}

	// Demo schools and their users, whose passwords are public. Only ever with an explicit opt-in.
	demoData := DemoDataEnabled(cfg.SeedDemoData)
	if demoData && cfg.AppEnv == "production" {
		return errors.New("refusing SEED_DEMO_DATA=true in production: the demo users' passwords are public")
	}
	if demoData {
		seeded, err := deps.Seeds.EnsureSeedUsers(ctx, deps.Users(projectID))
		if err != nil {
			log.Printf("bootstrap-service: warning: failed to ensure seed users: %v", err)
		}
		// The demo school's staff are linked to the logins just ensured, by email.
		if err := deps.Seeds.EnsureDemoSchoolData(ctx, cfg.AcademicDBURL, cfg.MemberDBURL, seeded); err != nil {
			log.Printf("bootstrap-service: warning: failed to ensure demo school data: %v", err)
		}
	} else {
		log.Printf("bootstrap-service: SEED_DEMO_DATA isn't true: not creating the demo schools and users")
	}

	// Database provisions (Tenants & Platform Settings)
	if cfg.TenantDBURL != "" {
		if err := deps.Seeds.EnsureTenantDatabase(ctx, cfg.TenantDBURL, demoData); err != nil {
			log.Printf("bootstrap-service: warning: failed to prepare tenant database: %v", err)
		}
	}

	output := map[string]string{
		"ZITADEL_CLIENT_ID":  clientID,
		"ZITADEL_PROJECT_ID": projectID,
	}
	if err := deps.WriteOutput(cfg.OutputPath, output); err != nil {
		return fmt.Errorf("failed to write output file: %w", err)
	}
	log.Printf("bootstrap-service: done. Wrote %s (client_id=%s, project_id=%s)", cfg.OutputPath, clientID, projectID)
	return nil
}

// retryToken waits for Zitadel to issue the service account a token, which it can't until it has
// finished starting.
func retryToken(ctx context.Context, deps Deps) (string, error) {
	wait := deps.Wait
	if wait == nil {
		wait = time.After
	}
	var lastErr error
	for attempt := 1; attempt <= tokenAttempts; attempt++ {
		token, err := deps.Tokens.Token(ctx)
		if err == nil {
			return token, nil
		}
		lastErr = err
		log.Printf("bootstrap-service: service user auth attempt %d/%d failed, retrying: %v", attempt, tokenAttempts, err)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-wait(tokenRetryInterval):
		}
	}
	return "", fmt.Errorf("gave up after %d attempts: %w", tokenAttempts, lastErr)
}
