package platform_test

import (
	"context"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/internal/platform/infrastructure"
	"github.com/ratanachh/skool-management/internal/platform/service"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestPostgresPlatformIntegration_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	repo, err := infrastructure.NewPostgresPlatformRepository(ctx, pool)
	if err != nil {
		t.Fatalf("Failed to initialize PostgresPlatformRepository: %v", err)
	}

	cfg := &config.Config{}
	svc := service.NewPlatformService(cfg, repo, repo, outbox.NewStore())

	// 1. Seed initial platform settings on real PostgreSQL
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatalf("SyncInitialPlatformSettings() failed on real postgres: %v", err)
	}

	// 2. Insert sample tenants and users for live KPI aggregation testing
	_, err = pool.Exec(ctx, `
		INSERT INTO tenants (id, name, subdomain, email, status, plan_id, trial_ends_at, created_at, updated_at)
		VALUES 
			('tenant-test-001', 'Alpha High', 'alpha', 'admin@alpha.edu', 'ACTIVE', 'standard', NOW() + INTERVAL '30 days', NOW(), NOW()),
			('tenant-test-002', 'Beta High', 'beta', 'admin@beta.edu', 'TRIAL', 'growth', NOW() + INTERVAL '30 days', NOW(), NOW())
		ON CONFLICT (id) DO NOTHING;

		CREATE TABLE IF NOT EXISTS users (
			id VARCHAR(64) PRIMARY KEY,
			external_id VARCHAR(64) UNIQUE,
			tenant_id VARCHAR(64) NOT NULL,
			subdomain VARCHAR(63) NOT NULL,
			username VARCHAR(100) NOT NULL UNIQUE,
			email VARCHAR(255) NOT NULL,
			full_name VARCHAR(255) NOT NULL,
			role VARCHAR(50) NOT NULL DEFAULT 'STUDENT',
			created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
			last_login_at TIMESTAMP WITH TIME ZONE
		);
	`)
	if err != nil {
		t.Fatalf("Failed to prepare test schema: %v", err)
	}

	_, err = pool.Exec(ctx, `
		INSERT INTO users (id, external_id, tenant_id, subdomain, username, email, full_name, role, created_at, updated_at, last_login_at)
		VALUES 
			('usr-test-001', 'ext-001', 'tenant-test-001', 'alpha', 'student.alpha', 'stu@alpha.edu', 'Stu Alpha', 'STUDENT', NOW(), NOW(), NOW()),
			('usr-test-002', 'ext-002', 'tenant-test-001', 'alpha', 'teacher.alpha', 'tea@alpha.edu', 'Tea Alpha', 'TEACHER', NOW(), NOW(), NOW()),
			('usr-test-003', 'ext-003', 'tenant-test-002', 'beta', 'admin.beta', 'adm@beta.edu', 'Adm Beta', 'SCHOOL_ADMIN', NOW(), NOW(), NOW())
		ON CONFLICT (id) DO NOTHING;
	`)
	if err != nil {
		t.Fatalf("Failed to insert test users: %v", err)
	}

	// 3. Test Live KPI Aggregation from real PostgreSQL tables
	dashboard, err := svc.GetPlatformDashboard(ctx)
	if err != nil {
		t.Fatalf("GetPlatformDashboard() failed: %v", err)
	}

	if dashboard.KPIs.TotalSchools < 2 {
		t.Errorf("Expected at least 2 total schools, got %d", dashboard.KPIs.TotalSchools)
	}
	if dashboard.KPIs.ActiveSchools < 1 {
		t.Errorf("Expected at least 1 active school, got %d", dashboard.KPIs.ActiveSchools)
	}
	if dashboard.KPIs.TotalStudents < 1 {
		t.Errorf("Expected at least 1 student, got %d", dashboard.KPIs.TotalStudents)
	}
	if dashboard.KPIs.TotalTeachers < 1 {
		t.Errorf("Expected at least 1 teacher, got %d", dashboard.KPIs.TotalTeachers)
	}

	// 4. Update Platform Settings on real PostgreSQL
	updateDTO := service.UpdatePlatformSettingsDTO{
		General: &domain.GeneralConfig{
			PlatformName:      "Skool SaaS Global",
			SupportEmail:      "super@skoolsaas.com",
			SupportPhone:      "+1-800-SKOOL-SUPPORT",
			TermsOfServiceURL: "https://skoolsaas.com/terms",
		},
		Security: &domain.SecurityPolicyConfig{
			MinPasswordLength:   10,
			RequireUppercase:    true,
			RequireNumbers:      true,
			RequireSpecialChars: true,
			MaxLoginAttempts:    5,
			SessionTimeoutMins:  45,
			MFAEnforcement:      "REQUIRED_FOR_ADMINS",
		},
		Storage: &domain.StorageConfig{
			Provider:        "S3",
			BucketName:      "skool-saas-prod-storage",
			Region:          "us-east-1",
			MaxUploadSizeMB: 50,
			SecretKey:       "VerySecretKey123!",
		},
		Subscription: &domain.SubscriptionDefaultsConfig{
			DefaultTrialDays:   14,
			DefaultMaxStudents: 1000,
			DefaultMaxTeachers: 100,
		},
		FeatureFlags: map[string]bool{
			"enable_ai_grading": true,
			"enable_khqr_pay":   true,
		},
		SMTP: &domain.SMTPConfig{
			Provider:   "SENDGRID",
			Host:       "smtp.sendgrid.net",
			Port:       587,
			Username:   "apikey",
			Password:   "SG.SecretKey123!",
			FromEmail:  "noreply@skoolmanagement.edu",
			FromName:   "Skool Cloud",
			Encryption: "TLS",
			IsEnabled:  true,
		},
		SMS: &domain.SMSConfig{
			Provider:  "TWILIO",
			SenderID:  "SKOOL_ALERT",
			IsEnabled: true,
		},
		Localization: &domain.LocalizationConfig{
			DefaultTimezone:    "Asia/Phnom_Penh",
			DefaultCurrency:    "USD",
			DateFormat:         "YYYY-MM-DD",
			DefaultLanguage:    "en",
			SupportedLanguages: []string{"en", "km"},
		},
		Maintenance: &domain.MaintenanceConfig{
			IsActive:      false,
			NoticeMessage: "System operational",
		},
		BackupSchedule: &domain.BackupScheduleConfig{
			IsEnabled:     true,
			Frequency:     "DAILY",
			BackupTimeUTC: "02:00",
			RetentionDays: 30,
			StorageBucket: "prod-backups",
		},
	}

	updated, err := svc.UpdateSettings(ctx, updateDTO, "usr-super-admin-001", "Super Administrator")
	if err != nil {
		t.Fatalf("UpdateSettings() failed on real postgres: %v", err)
	}
	if updated.SMTP.Password != "********" {
		t.Errorf("Expected masked password in return value, got %s", updated.SMTP.Password)
	}
	if updated.Storage.SecretKey != "********" {
		t.Errorf("Expected masked storage secret key, got %s", updated.Storage.SecretKey)
	}
	if updated.General.PlatformName != "Skool SaaS Global" {
		t.Errorf("Expected platform name Skool SaaS Global, got %s", updated.General.PlatformName)
	}

	// 5. Test Maintenance Mode Toggle & Live Activity Log creation
	maint, err := svc.ToggleMaintenanceMode(ctx, service.ToggleMaintenanceDTO{
		IsActive:      true,
		NoticeMessage: "Database upgrade in progress",
	}, "usr-super-admin-001", "Super Admin")
	if err != nil || !maint.IsActive {
		t.Fatalf("ToggleMaintenanceMode() failed on real postgres: %v", err)
	}

	// 6. Verify activity feed pagination from PostgreSQL
	activities, total, err := svc.ListActivities(ctx, 1, 10)
	if err != nil {
		t.Fatalf("ListActivities() failed on real postgres: %v", err)
	}
	if total < 2 { // UpdateSettings and ToggleMaintenanceMode should each record an event
		t.Errorf("Expected at least 2 recorded activity events, got %d", total)
	}
	if len(activities) == 0 {
		t.Errorf("Expected non-empty activity list")
	}

	time.Sleep(10 * time.Millisecond)
}
