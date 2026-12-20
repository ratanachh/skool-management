package service_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/internal/platform/infrastructure"
	"github.com/ratanachh/skool-management/internal/platform/service"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/secretbox"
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

	svc := service.NewPlatformService(repo, repo, outbox.NewStore(), mustSecrets(t))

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

func TestUpdateSettings_PartialUpdateOnPostgres(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()
	ctx := context.Background()
	repo, err := infrastructure.NewPostgresPlatformRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	svc := service.NewPlatformService(repo, repo, outbox.NewStore(), mustSecrets(t))
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	before := storedSettings(t, repo)

	// Exactly what the web client's General Branding tab sends.
	dto := service.UpdatePlatformSettingsDTO{General: &domain.GeneralConfig{
		PlatformName: "Skool Cloud", PlatformTagline: "Run your school", SupportEmail: "support@skool.example",
	}}
	if _, err := svc.UpdateSettings(ctx, dto, "usr-super-admin-001", "Super Administrator"); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}

	after := storedSettings(t, repo)
	if after.General.PlatformName != "Skool Cloud" || after.General.PlatformTagline != "Run your school" {
		t.Errorf("general = %+v", after.General)
	}
	if after.Localization.DefaultTimezone != before.Localization.DefaultTimezone || after.Localization.DefaultCurrency != before.Localization.DefaultCurrency {
		t.Errorf("localization = %+v, want %+v", after.Localization, before.Localization)
	}
	if after.Security != before.Security || after.BackupSchedule != before.BackupSchedule {
		t.Error("other sections changed")
	}
}

func TestStorageSecret_RealColumn(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()
	repo, err := infrastructure.NewPostgresPlatformRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	svc := service.NewPlatformService(repo, repo, outbox.NewStore(), mustSecrets(t))
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	storage := domain.StorageConfig{Provider: "S3", SecretKey: "storage-s3cret", MaxUploadSizeMB: 10}
	if _, err := svc.UpdateSettings(ctx, service.UpdatePlatformSettingsDTO{Storage: &storage}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	var column string
	if err := pool.QueryRow(ctx, `SELECT field_value FROM platform_settings WHERE tenant_id IS NULL AND section = 'storage' AND field_name = 'secret_key'`).Scan(&column); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(column, "storage-s3cret") || !strings.HasPrefix(column, "enc:v1:") {
		t.Errorf("stored key = %s", column)
	}
}

// Against real Postgres: what's in the column, not just what the service returns.
func TestSMTPPassword_RealColumnHasNoReadablePassword(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()
	repo, err := infrastructure.NewPostgresPlatformRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	box, err := secretbox.New(testSecretsKey)
	if err != nil {
		t.Fatal(err)
	}
	svc := service.NewPlatformService(repo, repo, outbox.NewStore(), box)
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateSettings(ctx, smtpDTO(smtpTestPassword), "u1", "Root"); err != nil {
		t.Fatal(err)
	}

	var column string
	if err := pool.QueryRow(ctx, `SELECT field_value FROM platform_settings WHERE tenant_id IS NULL AND section = 'smtp' AND field_name = 'password'`).Scan(&column); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(column, smtpTestPassword) || !strings.Contains(column, "enc:v1:") {
		t.Errorf("stored password = %s", column)
	}
	smtp, err := svc.GetSMTPForDelivery(ctx, "")
	if err != nil || smtp.Password != smtpTestPassword {
		t.Errorf("password = %+v, err = %v", smtp, err)
	}

	wrongKey, err := secretbox.New("a-completely-different-key-0123456789")
	if err != nil {
		t.Fatal(err)
	}
	other := service.NewPlatformService(repo, repo, outbox.NewStore(), wrongKey)
	if _, err := other.GetSMTPForDelivery(ctx, ""); err == nil {
		t.Error("a wrong key must be an error rather than a garbled password")
	}
}
