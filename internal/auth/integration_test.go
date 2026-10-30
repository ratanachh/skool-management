package auth_test

import (
	"context"
	"testing"

	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/infrastructure"
	"github.com/ratanachh/skool-management/internal/auth/service"
	authMigrations "github.com/ratanachh/skool-management/migrations/auth"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestPostgresAuthIntegration_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	pool, cleanup := testutil.SetupTestPostgres(t, authMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	userRepo, err := infrastructure.NewPostgresUserRepository(ctx, pool)
	if err != nil {
		t.Fatalf("Failed to create user repo: %v", err)
	}
	auditRepo, err := infrastructure.NewPostgresAuditLogRepository(ctx, pool)
	if err != nil {
		t.Fatalf("Failed to create audit repo: %v", err)
	}
	cfg := &config.Config{}
	identityClient := newMockIdentityClient()
	authSvc := service.NewAuthServiceWithClient(cfg, identityClient, userRepo, auditRepo, userRepo, outbox.NewStore())

	// 1. Direct Grant Login with real PostgreSQL User Persistence
	req := service.LoginRequestDTO{
		Username:  "sarah.teacher",
		Password:  "TeacherSecret123!",
		TenantID:  "tenant-greenwood-uuid-001",
		Subdomain: "greenwood",
	}

	resp, err := authSvc.LoginWithDirectGrant(ctx, req, "192.168.1.100", "IntegrationTestClient/1.0")
	if err != nil {
		t.Fatalf("LoginWithDirectGrant() failed on real postgres: %v", err)
	}

	if resp.User.Username != "sarah.teacher" {
		t.Errorf("Expected username sarah.teacher, got %s", resp.User.Username)
	}
	if resp.User.Role != domain.RoleTeacher {
		t.Errorf("Expected role TEACHER, got %s", resp.User.Role)
	}

	// 2. Verify Audit Log recorded in PostgreSQL table
	logs, count, err := auditRepo.ListByTenant(ctx, resp.User.TenantID, 0, 10)
	if err != nil || count == 0 || len(logs) == 0 {
		t.Fatalf("Expected audit log in real postgres audit_logs table, got err: %v, count: %d", err, count)
	}
	if logs[0].Action != "USER_LOGIN" {
		t.Errorf("Expected action USER_LOGIN, got %s", logs[0].Action)
	}

	// 3. User Provisioning on real PostgreSQL with ExternalID
	createUserDTO := service.CreateUserDTO{
		TenantID:    "tenant-greenwood-uuid-001",
		Subdomain:   "greenwood",
		Username:    "david.physics",
		Email:       "david.beck@greenwood.edu",
		FirstName:   "David",
		LastName:    "Beck",
		Password:    "PhysicsPass2026!",
		Role:        domain.RoleTeacher,
		Permissions: []string{domain.PermGradesWrite},
	}

	// Login as School Admin to provision user
	adminReq := service.LoginRequestDTO{
		Username:  "greenwood.admin",
		Password:  "AdminSecret123!",
		TenantID:  "tenant-greenwood-uuid-001",
		Subdomain: "greenwood",
	}
	adminResp, err := authSvc.LoginWithDirectGrant(ctx, adminReq, "192.168.1.101", "IntegrationTestClient/1.0")
	if err != nil {
		t.Fatalf("Login as School Admin failed: %v", err)
	}

	provisioned, err := authSvc.ProvisionUser(ctx, createUserDTO, adminResp.User.ID)
	if err != nil {
		t.Fatalf("ProvisionUser() failed on real postgres: %v", err)
	}

	if provisioned.ExternalID == "" {
		t.Errorf("Expected user to have ExternalID")
	}

	// 5. Lookup by ExternalID on real PostgreSQL index
	foundByExternal, err := userRepo.FindByExternalID(ctx, provisioned.ExternalID)
	if err != nil || foundByExternal == nil {
		t.Fatalf("FindByExternalID() failed on real postgres: %v", err)
	}
	if foundByExternal.Username != "david.physics" {
		t.Errorf("Expected username david.physics, got %s", foundByExternal.Username)
	}

	// 6. Grant Custom Permissions on real PostgreSQL (by School Admin)
	updatedUser, err := authSvc.GrantCustomPermissions(ctx, provisioned.ID, []string{domain.PermAttendanceWrite}, adminResp.User.ID)
	if err != nil {
		t.Fatalf("GrantCustomPermissions failed on real postgres: %v", err)
	}
	if !updatedUser.HasPermission(domain.PermAttendanceWrite) {
		t.Errorf("Expected updated user to have PermAttendanceWrite")
	}
}
