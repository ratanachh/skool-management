package service_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/bootstrap/domain"
	"github.com/ratanachh/skool-management/internal/bootstrap/service"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

func TestDemoDataEnabled(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]bool{"true": true, "": false, "false": false, "TRUE": false, "1": false, "yes": false} {
		if got := service.DemoDataEnabled(value); got != want {
			t.Errorf("DemoDataEnabled(%q) = %v, want %v", value, got, want)
		}
	}
}

// fakeRun records every step Run takes, in order, and fails the step named in failStep.
type fakeRun struct {
	mu          sync.Mutex
	steps       []string
	failStep    string
	tokenErrors int // the first tokenErrors token requests fail
	output      map[string]string
	users       []string
	tenantDemo  *bool
	schoolUsers domain.SeededUsers // the users EnsureDemoSchoolData was given
}

func (f *fakeRun) step(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.steps = append(f.steps, name)
	if name == f.failStep {
		return errors.New(name + " broke")
	}
	return nil
}

func (f *fakeRun) Token(context.Context) (string, error) {
	if f.tokenErrors > 0 {
		f.tokenErrors--
		return "", errors.New("zitadel is still starting")
	}
	return "svc-token", f.step("token")
}

func (f *fakeRun) EnsureLoginClientRole(context.Context, string, string) error {
	return f.step("login client role")
}
func (f *fakeRun) EnsureLoginClientPAT(context.Context, string, string, string) error {
	return f.step("login client PAT")
}
func (f *fakeRun) EnsureLoginV2Feature(context.Context, string, string) error {
	return f.step("login v2")
}
func (f *fakeRun) EnsureLoginPolicyLockdown(context.Context, string, string) error {
	return f.step("login policy")
}
func (f *fakeRun) EnsurePasswordChangeNotificationDisabled(context.Context, string) error {
	return f.step("password change email")
}
func (f *fakeRun) EnsureProject(context.Context, string, string) (string, error) {
	return "proj-1", f.step("project")
}
func (f *fakeRun) EnsureApplication(context.Context, string, string, string, string) (string, error) {
	return "client-1", f.step("application")
}
func (f *fakeRun) EnsureProjectRoleAssertion(context.Context, string, string) error {
	return f.step("project role assertion")
}
func (f *fakeRun) EnsureAccessTokenRoleAssertion(context.Context, string, string, string) error {
	return f.step("access token role assertion")
}
func (f *fakeRun) EnsureProjectRole(context.Context, string, string, string) error {
	return f.step("role")
}
func (f *fakeRun) EnsureSeedUsers(context.Context, domain.UserEnsurer) (domain.SeededUsers, error) {
	seeded := domain.SeededUsers{}
	seeded.Add("tenant-1", "Teacher@School.test", "user-teacher")
	return seeded, f.step("seed users")
}
func (f *fakeRun) EnsureDemoSchoolData(_ context.Context, _ string, _ string, users domain.SeededUsers) error {
	f.mu.Lock()
	f.schoolUsers = users
	f.mu.Unlock()
	return f.step("demo school data")
}
func (f *fakeRun) EnsureTenantDatabase(_ context.Context, _ string, demoData bool) error {
	f.tenantDemo = &demoData
	return f.step("tenant database")
}
func (f *fakeRun) EnsureUser(_ context.Context, username string, _ string, _ string, _ string, _ string, _ string, _ map[string]any) (string, error) {
	f.users = append(f.users, username)
	return "user-1", f.step("user")
}

func (f *fakeRun) deps() service.Deps {
	return service.Deps{
		Tokens:        f,
		ServiceUserID: func() (string, error) { return "sa-1", nil },
		Zitadel:       f,
		Users:         func(string) domain.UserEnsurer { return f },
		Seeds:         f,
		WriteOutput: func(_ string, values map[string]string) error {
			f.output = values
			return f.step("output")
		},
		Wait: func(time.Duration) <-chan time.Time {
			ch := make(chan time.Time, 1)
			ch <- time.Time{}
			return ch
		},
	}
}

func env(values map[string]string) func(key string) string {
	return func(key string) string { return values[key] }
}

func baseConfig() service.Config {
	return service.Config{TenantDBURL: "postgres://tenant", Getenv: env(nil)}
}

func TestRun(t *testing.T) {
	t.Parallel()
	zitadelSteps := []string{"token", "login client role", "login client PAT", "login v2", "login policy",
		"password change email", "project", "application", "project role assertion", "access token role assertion"}
	for range rbac.Roles() {
		zitadelSteps = append(zitadelSteps, "role")
	}
	admin := map[string]string{"INITIAL_ADMIN_USERNAME": "root", "INITIAL_ADMIN_EMAIL": "root@x.io", "INITIAL_ADMIN_PASSWORD": "S3cret!pass"}

	tests := []struct {
		name      string
		config    func(cfg *service.Config)
		failStep  string
		wantSteps []string
		wantErr   string
	}{
		{
			name:      "a real deployment sets up Zitadel and the tenant database, without demo data",
			wantSteps: append(slices.Clone(zitadelSteps), "tenant database", "output"),
		},
		{
			name:      "the initial admin is created after the roles",
			config:    func(cfg *service.Config) { cfg.Getenv = env(admin) },
			wantSteps: append(slices.Clone(zitadelSteps), "user", "tenant database", "output"),
		},
		{
			name:      "demo data seeds the demo users and schools",
			config:    func(cfg *service.Config) { cfg.SeedDemoData = "true" },
			wantSteps: append(slices.Clone(zitadelSteps), "seed users", "demo school data", "tenant database", "output"),
		},
		{
			name:      "no tenant database URL skips the database",
			config:    func(cfg *service.Config) { cfg.TenantDBURL = "" },
			wantSteps: append(slices.Clone(zitadelSteps), "output"),
		},
		{
			name:      "demo data in production is refused before anything is seeded",
			config:    func(cfg *service.Config) { cfg.SeedDemoData, cfg.AppEnv = "true", "production" },
			wantSteps: zitadelSteps,
			wantErr:   "refusing SEED_DEMO_DATA=true in production",
		},
		{
			name:      "an incomplete initial admin stops the run",
			config:    func(cfg *service.Config) { cfg.Getenv = env(map[string]string{"INITIAL_ADMIN_USERNAME": "root"}) },
			wantSteps: zitadelSteps,
			wantErr:   "INITIAL_ADMIN_USERNAME, INITIAL_ADMIN_EMAIL and INITIAL_ADMIN_PASSWORD must be set together",
		},
		{
			name:      "a failed Zitadel step stops the run",
			failStep:  "project",
			wantSteps: zitadelSteps[:7],
			wantErr:   "failed to ensure project: project broke",
		},
		{
			name:      "failed seeds are only logged",
			config:    func(cfg *service.Config) { cfg.SeedDemoData = "true" },
			failStep:  "demo school data",
			wantSteps: append(slices.Clone(zitadelSteps), "seed users", "demo school data", "tenant database", "output"),
		},
		{
			name:      "a failed output file fails the run",
			failStep:  "output",
			wantSteps: append(slices.Clone(zitadelSteps), "tenant database", "output"),
			wantErr:   "failed to write output file: output broke",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := baseConfig()
			if tt.config != nil {
				tt.config(&cfg)
			}
			f := &fakeRun{failStep: tt.failStep}

			err := service.Run(context.Background(), cfg, f.deps())

			if tt.wantErr == "" && err != nil {
				t.Fatalf("Run: %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
			if !slices.Equal(f.steps, tt.wantSteps) {
				t.Errorf("steps = %v\nwant    %v", f.steps, tt.wantSteps)
			}
		})
	}
}

// The demo school's records are seeded with the user IDs of the demo logins just ensured, so its
// staff can be linked to them.
func TestRun_PassesTheSeededUsersToTheDemoSchool(t *testing.T) {
	t.Parallel()
	cfg := baseConfig()
	cfg.SeedDemoData = "true"
	f := &fakeRun{}
	if err := service.Run(context.Background(), cfg, f.deps()); err != nil {
		t.Fatal(err)
	}
	if got := f.schoolUsers.ForTenant("tenant-1")["teacher@school.test"]; got != "user-teacher" {
		t.Errorf("demo school data got %v, want teacher@school.test linked to user-teacher", f.schoolUsers)
	}
}

func TestRun_WritesTheProjectAndClientIDs(t *testing.T) {
	t.Parallel()
	f := &fakeRun{}
	cfg := baseConfig()
	cfg.SeedDemoData = "true"
	if err := service.Run(context.Background(), cfg, f.deps()); err != nil {
		t.Fatal(err)
	}
	if f.output["ZITADEL_PROJECT_ID"] != "proj-1" || f.output["ZITADEL_CLIENT_ID"] != "client-1" {
		t.Errorf("output = %v", f.output)
	}
	if f.tenantDemo == nil || !*f.tenantDemo {
		t.Errorf("the tenant database wasn't told to seed the demo school")
	}
}

func TestRun_TokenRetries(t *testing.T) {
	t.Parallel()
	t.Run("waits for Zitadel to start", func(t *testing.T) {
		t.Parallel()
		f := &fakeRun{tokenErrors: 3}
		if err := service.Run(context.Background(), baseConfig(), f.deps()); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("gives up after 30 attempts", func(t *testing.T) {
		t.Parallel()
		f := &fakeRun{tokenErrors: 30}
		err := service.Run(context.Background(), baseConfig(), f.deps())
		if err == nil || !strings.Contains(err.Error(), "failed to authenticate service user: gave up after 30 attempts") {
			t.Fatalf("err = %v", err)
		}
		if len(f.steps) != 0 {
			t.Errorf("steps after a failed login: %v", f.steps)
		}
	})
	t.Run("stops when the context ends", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		f := &fakeRun{tokenErrors: 1}
		deps := f.deps()
		deps.Wait = func(time.Duration) <-chan time.Time { return nil }
		if err := service.Run(ctx, baseConfig(), deps); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
	})
}
