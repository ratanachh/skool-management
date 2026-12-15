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
	// Users returns what creates users in the project, as the service account behind token.
	Users(token string, projectID string) domain.UserEnsurer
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
	Seeds         Seeds
	WriteOutput   func(path string, values map[string]string) error
	// Wait pauses between the attempts of a step; nil means time.After.
	Wait func(d time.Duration) <-chan time.Time
}

// DemoDataEnabled reports whether SEED_DEMO_DATA opts in to the demo schools and users. Their passwords
// are in this repository, so anything but an explicit "true" means no.
func DemoDataEnabled(value string) bool {
	return value == "true"
}

// Run sets up Zitadel and the databases. Every step is retried while it fails for a reason that may
// pass (see retry.go) and is safe to run again, so a rerun after a failure at any step completes
// the setup. It returns an error, naming the step, for any failure: the services that wait for this
// run must not start on a half-built setup.
func Run(ctx context.Context, cfg Config, deps Deps) error {
	// The token is asked for until Zitadel can issue one, whatever the error: until it has finished
	// starting it may refuse the service account outright.
	var token string
	err := newRetrier(deps.Wait, func(error) bool { return true }).do(ctx, "authenticate the service user", func(ctx context.Context) error {
		var err error
		token, err = deps.Tokens.Token(ctx)
		return err
	})
	if err != nil {
		return err
	}
	serviceUserID, err := deps.ServiceUserID()
	if err != nil {
		return fmt.Errorf("failed to read service account user id: %w", err)
	}

	retry := newRetrier(deps.Wait, domain.IsTransient)
	z := deps.Zitadel
	steps := []struct {
		name string
		run  func(ctx context.Context) error
	}{
		{"grant the IAM_LOGIN_CLIENT role", func(ctx context.Context) error { return z.EnsureLoginClientRole(ctx, token, serviceUserID) }},
		{"ensure the login-client PAT", func(ctx context.Context) error {
			return z.EnsureLoginClientPAT(ctx, token, serviceUserID, cfg.LoginPATPath)
		}},
		{"enable the loginV2 feature", func(ctx context.Context) error { return z.EnsureLoginV2Feature(ctx, token, cfg.LoginBaseURI) }},
		// Never skipped: a run that cannot lock the login policy down fails.
		{"lock down the login policy", func(ctx context.Context) error {
			return z.EnsureLoginPolicyLockdown(ctx, token, cfg.DefaultRedirectURI)
		}},
		{"disable the password-change email", func(ctx context.Context) error { return z.EnsurePasswordChangeNotificationDisabled(ctx, token) }},
	}
	for _, s := range steps {
		if err := retry.do(ctx, s.name, s.run); err != nil {
			return err
		}
	}

	var projectID, clientID string
	if err := retry.do(ctx, "ensure the project", func(ctx context.Context) error {
		var err error
		projectID, err = z.EnsureProject(ctx, token, projectName)
		return err
	}); err != nil {
		return err
	}
	if err := retry.do(ctx, "ensure the application", func(ctx context.Context) error {
		var err error
		clientID, err = z.EnsureApplication(ctx, token, projectID, appName, cfg.AppRedirectURI)
		return err
	}); err != nil {
		return err
	}

	// Put each user's role in their access token (the web client reads it from there).
	if err := retry.do(ctx, "assert project roles", func(ctx context.Context) error { return z.EnsureProjectRoleAssertion(ctx, token, projectID) }); err != nil {
		return err
	}
	if err := retry.do(ctx, "assert roles in access tokens", func(ctx context.Context) error {
		return z.EnsureAccessTokenRoleAssertion(ctx, token, projectID, appName)
	}); err != nil {
		return err
	}
	for _, role := range rbac.Roles() {
		if err := retry.do(ctx, "ensure role "+string(role), func(ctx context.Context) error {
			return z.EnsureProjectRole(ctx, token, projectID, string(role))
		}); err != nil {
			return err
		}
	}

	users := retryingUsers{users: z.Users(token, projectID), retry: retry}

	// The first super admin of a real deployment. A partial or failed setup stops here rather than
	// finishing with nobody able to sign in.
	admin, err := InitialAdminFromEnv(cfg.Getenv)
	if err != nil {
		return err
	}
	if admin != nil {
		if err := EnsureInitialAdmin(ctx, users, *admin); err != nil {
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
		seeded, err := deps.Seeds.EnsureSeedUsers(ctx, users)
		if err != nil {
			return fmt.Errorf("failed to ensure the demo users: %w", err)
		}
		// The demo school's staff are linked to the logins just ensured, by email.
		if err := retry.do(ctx, "ensure the demo school data", func(ctx context.Context) error {
			return deps.Seeds.EnsureDemoSchoolData(ctx, cfg.AcademicDBURL, cfg.MemberDBURL, seeded)
		}); err != nil {
			return err
		}
	} else {
		log.Printf("bootstrap-service: SEED_DEMO_DATA isn't true: not creating the demo schools and users")
	}

	// Database provisions (Tenants & Platform Settings)
	if cfg.TenantDBURL != "" {
		if err := retry.do(ctx, "prepare the tenant database", func(ctx context.Context) error {
			return deps.Seeds.EnsureTenantDatabase(ctx, cfg.TenantDBURL, demoData)
		}); err != nil {
			return err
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
