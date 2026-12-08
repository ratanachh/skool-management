package service_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/internal/platform/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/secretbox"
)

// mockTxRunner runs fn directly against the wrapped mockPlatformRepository with a nil pgx.Tx —
// the mock has no real transaction, and mockOutboxAppender below never dereferences the tx it's
// given, so this is safe for these in-memory unit tests.
type mockTxRunner struct {
	repo domain.PlatformRepository
}

func (r *mockTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.PlatformRepository, tx pgx.Tx) error) error {
	return fn(ctx, r.repo, nil)
}

// mockOutboxAppender records every event a service method appends.
type mockOutboxAppender struct {
	mu       sync.Mutex
	appended []eventbus.Event
}

func (o *mockOutboxAppender) Append(_ context.Context, _ pgx.Tx, evt eventbus.Event) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.appended = append(o.appended, evt)
	return nil
}

const testSecretsKey = "platform-settings-test-key-0123456789"

// newPlatformServiceForTest wires a PlatformService against an in-memory repo with no-frills
// tx/outbox mocks, for tests that only care about repository-visible side effects.
func newPlatformServiceForTest(repo domain.PlatformRepository) *service.PlatformService {
	secrets, err := secretbox.New(testSecretsKey)
	if err != nil {
		panic(err)
	}
	return service.NewPlatformService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{}, secrets)
}

type mockPlatformRepository struct {
	mu         sync.RWMutex
	settings   *domain.PlatformSettings
	activities []*domain.SystemActivityEvent
	tenants    map[string]*domain.TenantSettingsOverrides
}

func (m *mockPlatformRepository) TenantExists(ctx context.Context, tenantID string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.tenants[tenantID]
	return ok, nil
}

func (m *mockPlatformRepository) GetTenantOverrides(ctx context.Context, tenantID string) (*domain.TenantSettingsOverrides, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	stored, ok := m.tenants[tenantID]
	if !ok {
		return &domain.TenantSettingsOverrides{}, nil
	}
	cpy := *stored
	return &cpy, nil
}

func (m *mockPlatformRepository) SaveTenantOverrides(ctx context.Context, tenantID string, overrides *domain.TenantSettingsOverrides) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cpy := *overrides
	m.tenants[tenantID] = &cpy
	return nil
}

func (m *mockPlatformRepository) GetSettings(ctx context.Context) (*domain.PlatformSettings, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.settings == nil {
		return nil, domain.ErrSettingsNotFound
	}
	cpy := *m.settings
	return &cpy, nil
}

func (m *mockPlatformRepository) SaveSettings(ctx context.Context, settings *domain.PlatformSettings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cpy := *settings
	m.settings = &cpy
	return nil
}

func (m *mockPlatformRepository) GetAnalyticsKPIs(ctx context.Context) (*domain.PlatformAnalyticsKPIs, error) {
	return &domain.PlatformAnalyticsKPIs{
		TotalSchools:        12,
		ActiveSchools:       10,
		TrialSchools:        2,
		SuspendedSchools:    0,
		DeactivatedSchools:  0,
		TotalStudents:       4500,
		TotalTeachers:       320,
		TotalParents:        4100,
		TotalAdmins:         24,
		DailyActiveUsers:    2850,
		MonthlyNewSchools:   3,
		MonthlyNewStudents:  450,
		EnrollmentGrowthPct: 11.11,
		CalculatedAt:        time.Now(),
	}, nil
}

func (m *mockPlatformRepository) RecordActivity(ctx context.Context, event *domain.SystemActivityEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.activities = append(m.activities, event)
	return nil
}

func (m *mockPlatformRepository) ListActivities(ctx context.Context, offset, limit int) ([]*domain.SystemActivityEvent, int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	total := int64(len(m.activities))
	if offset >= len(m.activities) {
		return []*domain.SystemActivityEvent{}, total, nil
	}
	end := min(offset+limit, len(m.activities))
	return m.activities[offset:end], total, nil
}

func newMockPlatformRepository() *mockPlatformRepository {
	return &mockPlatformRepository{
		activities: make([]*domain.SystemActivityEvent, 0),
		tenants:    make(map[string]*domain.TenantSettingsOverrides),
	}
}

func TestPlatformSettingsLifecycle(t *testing.T) {
	repo := newMockPlatformRepository()
	svc := newPlatformServiceForTest(repo)
	ctx := context.Background()

	// 1. Initial Sync / Seeding
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatalf("SyncInitialPlatformSettings() failed: %v", err)
	}

	// 2. Get Settings & Verify Masking
	settings, err := svc.GetSettings(ctx)
	if err != nil {
		t.Fatalf("GetSettings() failed: %v", err)
	}
	if settings.Localization.DefaultTimezone != "Asia/Phnom_Penh" {
		t.Errorf("Expected Asia/Phnom_Penh, got %s", settings.Localization.DefaultTimezone)
	}
	if settings.Localization.DefaultCurrency != "USD" {
		t.Errorf("Expected USD, got %s", settings.Localization.DefaultCurrency)
	}

	// 3. Update Settings Valid
	updateDTO := service.UpdatePlatformSettingsDTO{
		SMTP: &domain.SMTPConfig{
			Provider:   "AWS_SES",
			Host:       "email-smtp.us-east-1.amazonaws.com",
			Port:       587,
			Username:   "AKIAIOSFODNN7EXAMPLE",
			Password:   "SecretPass123!",
			FromEmail:  "noreply@schoolmanagement.edu",
			FromName:   "School Cloud",
			Encryption: "TLS",
			IsEnabled:  true,
		},
		SMS: &domain.SMSConfig{
			Provider:  "TWILIO",
			SenderID:  "SCHOOL_SMS",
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
			BackupTimeUTC: "03:00",
			RetentionDays: 60,
			StorageBucket: "prod-backups",
		},
	}

	updated, err := svc.UpdateSettings(ctx, updateDTO, "usr-super-admin-001", "Super Administrator")
	if err != nil {
		t.Fatalf("UpdateSettings() failed: %v", err)
	}
	if updated.SMTP.Provider != "AWS_SES" {
		t.Errorf("Expected AWS_SES provider, got %s", updated.SMTP.Provider)
	}
	if updated.SMTP.Password != "********" {
		t.Errorf("Expected masked password in GetSettings, got %s", updated.SMTP.Password)
	}
}

func TestPlatformSettingsValidation_UnhappyFlows(t *testing.T) {
	repo := newMockPlatformRepository()
	svc := newPlatformServiceForTest(repo)
	ctx := context.Background()

	_ = svc.SyncInitialPlatformSettings(ctx)

	t.Run("invalid SMTP when enabled (missing host & sender)", func(t *testing.T) {
		invalidDTO := service.UpdatePlatformSettingsDTO{
			SMTP: &domain.SMTPConfig{
				IsEnabled: true,
				Host:      "", // Empty host
				Port:      0,  // Invalid port
			},
			Localization: &domain.LocalizationConfig{
				DefaultTimezone: "Asia/Phnom_Penh",
				DefaultCurrency: "USD",
			},
		}
		_, err := svc.UpdateSettings(ctx, invalidDTO, "admin", "Admin")
		if !errors.Is(err, domain.ErrInvalidSMTPConfig) {
			t.Errorf("Expected ErrInvalidSMTPConfig, got %v", err)
		}
	})

	t.Run("invalid localization (missing timezone & currency)", func(t *testing.T) {
		invalidDTO := service.UpdatePlatformSettingsDTO{
			SMTP: &domain.SMTPConfig{IsEnabled: false},
			Localization: &domain.LocalizationConfig{
				DefaultTimezone: "",
				DefaultCurrency: "",
			},
		}
		_, err := svc.UpdateSettings(ctx, invalidDTO, "admin", "Admin")
		if !errors.Is(err, domain.ErrInvalidLocalization) {
			t.Errorf("Expected ErrInvalidLocalization, got %v", err)
		}
	})

	t.Run("invalid backup schedule frequency", func(t *testing.T) {
		invalidDTO := service.UpdatePlatformSettingsDTO{
			SMTP: &domain.SMTPConfig{IsEnabled: false},
			Localization: &domain.LocalizationConfig{
				DefaultTimezone: "Asia/Phnom_Penh",
				DefaultCurrency: "USD",
			},
			BackupSchedule: &domain.BackupScheduleConfig{
				IsEnabled: true,
				Frequency: "HOURLY_NOT_SUPPORTED",
			},
		}
		_, err := svc.UpdateSettings(ctx, invalidDTO, "admin", "Admin")
		if !errors.Is(err, domain.ErrInvalidBackupSchedule) {
			t.Errorf("Expected ErrInvalidBackupSchedule, got %v", err)
		}
	})

	t.Run("invalid security policy (password length < 8)", func(t *testing.T) {
		invalidDTO := service.UpdatePlatformSettingsDTO{
			Security: &domain.SecurityPolicyConfig{
				MinPasswordLength: 4, // Invalid (< 8)
			},
			Localization: &domain.LocalizationConfig{
				DefaultTimezone: "Asia/Phnom_Penh",
				DefaultCurrency: "USD",
			},
		}
		_, err := svc.UpdateSettings(ctx, invalidDTO, "admin", "Admin")
		if !errors.Is(err, domain.ErrInvalidSecurityPolicy) {
			t.Errorf("Expected ErrInvalidSecurityPolicy, got %v", err)
		}
	})

	t.Run("invalid storage config (negative upload size)", func(t *testing.T) {
		invalidDTO := service.UpdatePlatformSettingsDTO{
			Storage: &domain.StorageConfig{
				MaxUploadSizeMB: -5,
			},
			Localization: &domain.LocalizationConfig{
				DefaultTimezone: "Asia/Phnom_Penh",
				DefaultCurrency: "USD",
			},
		}
		_, err := svc.UpdateSettings(ctx, invalidDTO, "admin", "Admin")
		if !errors.Is(err, domain.ErrInvalidStorageConfig) {
			t.Errorf("Expected ErrInvalidStorageConfig, got %v", err)
		}
	})

	t.Run("invalid subscription config (negative trial days)", func(t *testing.T) {
		invalidDTO := service.UpdatePlatformSettingsDTO{
			Subscription: &domain.SubscriptionDefaultsConfig{
				DefaultTrialDays: -1,
			},
			Localization: &domain.LocalizationConfig{
				DefaultTimezone: "Asia/Phnom_Penh",
				DefaultCurrency: "USD",
			},
		}
		_, err := svc.UpdateSettings(ctx, invalidDTO, "admin", "Admin")
		if !errors.Is(err, domain.ErrInvalidSubscriptionConfig) {
			t.Errorf("Expected ErrInvalidSubscriptionConfig, got %v", err)
		}
	})
}

func TestPlatformDashboardAndActivities(t *testing.T) {
	repo := newMockPlatformRepository()
	svc := newPlatformServiceForTest(repo)
	ctx := context.Background()

	// Seed activity event
	_ = svc.RecordActivity(ctx, "SCHOOL_REGISTERED", "Oakridge High registered", "tenant-oakridge-001", "usr-super-admin-001", "Super Admin", nil)

	dashboard, err := svc.GetPlatformDashboard(ctx)
	if err != nil {
		t.Fatalf("GetPlatformDashboard() failed: %v", err)
	}

	if dashboard.KPIs.TotalSchools != 12 {
		t.Errorf("Expected 12 total schools, got %d", dashboard.KPIs.TotalSchools)
	}
	if dashboard.KPIs.TotalStudents != 4500 {
		t.Errorf("Expected 4500 total students, got %d", dashboard.KPIs.TotalStudents)
	}
	if len(dashboard.RecentActivities) != 1 {
		t.Errorf("Expected 1 recent activity, got %d", len(dashboard.RecentActivities))
	}
}

func TestMaintenanceModeToggle(t *testing.T) {
	repo := newMockPlatformRepository()
	svc := newPlatformServiceForTest(repo)
	ctx := context.Background()

	_ = svc.SyncInitialPlatformSettings(ctx)

	// Activate maintenance mode
	toggleDTO := service.ToggleMaintenanceDTO{
		IsActive:      true,
		NoticeMessage: "System upgrading to v2.0",
		AllowedIPs:    []string{"127.0.0.1"},
	}

	maint, err := svc.ToggleMaintenanceMode(ctx, toggleDTO, "usr-super-admin-001", "Super Admin")
	if err != nil {
		t.Fatalf("ToggleMaintenanceMode(true) failed: %v", err)
	}
	if !maint.IsActive {
		t.Errorf("Expected maintenance to be active")
	}

	// Public check
	status, err := svc.GetMaintenanceStatus(ctx)
	if err != nil || !status.IsActive {
		t.Errorf("Expected public status to return active maintenance")
	}

	// Deactivate
	toggleDTO.IsActive = false
	maint, err = svc.ToggleMaintenanceMode(ctx, toggleDTO, "usr-super-admin-001", "Super Admin")
	if err != nil || maint.IsActive {
		t.Errorf("Expected maintenance to be deactivated")
	}
}

// storedSettings reads the raw (unmasked) settings straight from the repository.
func storedSettings(t *testing.T, repo domain.PlatformRepository) *domain.PlatformSettings {
	t.Helper()
	s, err := repo.GetSettings(context.Background())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	return s
}

// TestUpdateSettings_OnlyChangesSentSections covers the settings page, which saves one tab at a
// time and sends only that tab's section.
func TestUpdateSettings_OnlyChangesSentSections(t *testing.T) {
	tests := []struct {
		name  string
		dto   service.UpdatePlatformSettingsDTO
		check func(t *testing.T, before *domain.PlatformSettings, after *domain.PlatformSettings)
	}{
		{
			name: "general tab only",
			dto:  service.UpdatePlatformSettingsDTO{General: &domain.GeneralConfig{PlatformName: "Renamed", SupportEmail: "help@example.com"}},
			check: func(t *testing.T, before *domain.PlatformSettings, after *domain.PlatformSettings) {
				if after.General.PlatformName != "Renamed" || after.General.SupportEmail != "help@example.com" {
					t.Errorf("general = %+v", after.General)
				}
				if after.Localization.DefaultTimezone != before.Localization.DefaultTimezone || after.Localization.DefaultCurrency != before.Localization.DefaultCurrency {
					t.Errorf("localization changed: %+v -> %+v", before.Localization, after.Localization)
				}
				if after.Security != before.Security || after.Storage.BucketName != before.Storage.BucketName || after.SMTP.Host != before.SMTP.Host {
					t.Error("another section changed")
				}
			},
		},
		{
			name: "security tab only",
			dto:  service.UpdatePlatformSettingsDTO{Security: &domain.SecurityPolicyConfig{MinPasswordLength: 12, MaxLoginAttempts: 3}},
			check: func(t *testing.T, before *domain.PlatformSettings, after *domain.PlatformSettings) {
				if after.Security.MinPasswordLength != 12 || after.Security.MaxLoginAttempts != 3 {
					t.Errorf("security = %+v", after.Security)
				}
				if after.General.PlatformName != before.General.PlatformName {
					t.Error("general changed")
				}
			},
		},
		{
			name: "smtp tab with masked password keeps the stored password",
			dto:  service.UpdatePlatformSettingsDTO{SMTP: &domain.SMTPConfig{Encryption: "TLS", IsEnabled: true, Host: "smtp.example.com", Port: 587, FromEmail: "no-reply@example.com", Password: "********"}},
			check: func(t *testing.T, before *domain.PlatformSettings, after *domain.PlatformSettings) {
				plain, err := mustSecrets(t).Open(after.SMTP.Password)
				if err != nil {
					t.Fatal(err)
				}
				if after.SMTP.Host != "smtp.example.com" || plain != before.SMTP.Password {
					t.Errorf("smtp = %+v, want stored password %q kept", after.SMTP, before.SMTP.Password)
				}
			},
		},
		{
			name: "feature flags only",
			dto:  service.UpdatePlatformSettingsDTO{FeatureFlags: map[string]bool{"enable_khqr_payments": true}},
			check: func(t *testing.T, before *domain.PlatformSettings, after *domain.PlatformSettings) {
				if len(after.FeatureFlags) != 1 || !after.FeatureFlags["enable_khqr_payments"] {
					t.Errorf("flags = %v", after.FeatureFlags)
				}
				if after.Localization.DefaultCurrency != before.Localization.DefaultCurrency {
					t.Error("localization changed")
				}
			},
		},
		{
			name: "empty payload changes nothing",
			dto:  service.UpdatePlatformSettingsDTO{},
			check: func(t *testing.T, before *domain.PlatformSettings, after *domain.PlatformSettings) {
				if after.General != before.General || after.Localization.DefaultTimezone != before.Localization.DefaultTimezone || after.SMTP != before.SMTP {
					t.Error("settings changed")
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMockPlatformRepository()
			svc := newPlatformServiceForTest(repo)
			ctx := context.Background()
			if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
				t.Fatal(err)
			}
			// Give the stored SMTP config a real password to check it survives.
			seeded := storedSettings(t, repo)
			seeded.SMTP.Password = "stored-secret"
			if err := repo.SaveSettings(ctx, seeded); err != nil {
				t.Fatal(err)
			}
			before := storedSettings(t, repo)

			if _, err := svc.UpdateSettings(ctx, tt.dto, "admin", "Admin"); err != nil {
				t.Fatalf("UpdateSettings: %v", err)
			}
			tt.check(t, before, storedSettings(t, repo))
		})
	}
}

func TestUpdateSettings_ValidatesMergedResult(t *testing.T) {
	ctx := context.Background()

	t.Run("sent section that is invalid is rejected and nothing is saved", func(t *testing.T) {
		repo := newMockPlatformRepository()
		svc := newPlatformServiceForTest(repo)
		_ = svc.SyncInitialPlatformSettings(ctx)
		before := storedSettings(t, repo)

		_, err := svc.UpdateSettings(ctx, service.UpdatePlatformSettingsDTO{Localization: &domain.LocalizationConfig{}}, "admin", "Admin")
		if !errors.Is(err, domain.ErrInvalidLocalization) {
			t.Fatalf("err = %v, want ErrInvalidLocalization", err)
		}
		if after := storedSettings(t, repo); after.Localization.DefaultTimezone != before.Localization.DefaultTimezone {
			t.Error("invalid update was saved")
		}
	})

	t.Run("first save with nothing stored still needs localization", func(t *testing.T) {
		repo := newMockPlatformRepository()
		svc := newPlatformServiceForTest(repo)
		_, err := svc.UpdateSettings(ctx, service.UpdatePlatformSettingsDTO{General: &domain.GeneralConfig{PlatformName: "X"}}, "admin", "Admin")
		if !errors.Is(err, domain.ErrInvalidLocalization) {
			t.Fatalf("err = %v, want ErrInvalidLocalization", err)
		}
	})
}

func TestUpdateSettings_LocalizationTab(t *testing.T) {
	ctx := context.Background()
	repo := newMockPlatformRepository()
	svc := newPlatformServiceForTest(repo)
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	before := storedSettings(t, repo)

	loc := &domain.LocalizationConfig{DefaultTimezone: "Asia/Bangkok", DefaultCurrency: "THB", DateFormat: "DD/MM/YYYY", DefaultLanguage: "km", SupportedLanguages: []string{"km", "en"}}
	if _, err := svc.UpdateSettings(ctx, service.UpdatePlatformSettingsDTO{Localization: loc}, "admin", "Admin"); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	after := storedSettings(t, repo)
	if after.Localization.DefaultTimezone != "Asia/Bangkok" || after.Localization.DefaultCurrency != "THB" || after.Localization.DefaultLanguage != "km" {
		t.Errorf("localization = %+v", after.Localization)
	}
	if after.General != before.General {
		t.Error("general changed")
	}

	bad := *loc
	bad.DefaultTimezone = "Not/AZone"
	if _, err := svc.UpdateSettings(ctx, service.UpdatePlatformSettingsDTO{Localization: &bad}, "admin", "Admin"); !errors.Is(err, domain.ErrInvalidTimezone) {
		t.Fatalf("err = %v, want ErrInvalidTimezone", err)
	}
	if got := storedSettings(t, repo).Localization.DefaultTimezone; got != "Asia/Bangkok" {
		t.Errorf("rejected update was saved: timezone = %s", got)
	}
}

func seededService(t *testing.T) (*service.PlatformService, *mockPlatformRepository) {
	t.Helper()
	repo := newMockPlatformRepository()
	svc := newPlatformServiceForTest(repo)
	if err := svc.SyncInitialPlatformSettings(context.Background()); err != nil {
		t.Fatal(err)
	}
	return svc, repo
}

func TestStorageSecretKey_IsEncrypted(t *testing.T) {
	ctx := context.Background()
	svc, repo := seededService(t)
	const secret = "storage-s3cret"
	storage := domain.StorageConfig{Provider: "S3", SecretKey: secret, MaxUploadSizeMB: 10}
	updated, err := svc.UpdateSettings(ctx, service.UpdatePlatformSettingsDTO{Storage: &storage}, "u1", "Root")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Storage.SecretKey != domain.SecretMask {
		t.Errorf("returned key = %q, want the mask", updated.Storage.SecretKey)
	}
	stored, err := repo.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored.Storage.SecretKey, secret) || !strings.HasPrefix(stored.Storage.SecretKey, "enc:v1:") {
		t.Errorf("stored key = %q", stored.Storage.SecretKey)
	}

	sealed := stored.Storage.SecretKey
	for _, resend := range []string{domain.SecretMask, ""} {
		storage.SecretKey = resend
		if _, err := svc.UpdateSettings(ctx, service.UpdatePlatformSettingsDTO{Storage: &storage}, "u1", "Root"); err != nil {
			t.Fatal(err)
		}
		again, err := repo.GetSettings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if again.Storage.SecretKey != sealed {
			t.Errorf("resending %q changed the stored key", resend)
		}
	}
}

func TestGetSettings_FirstReadIsMasked(t *testing.T) {
	ctx := context.Background()
	// A read that finds nothing seeds first. The seeded values have no secrets today, so the stored one
	// is planted between the reads the service makes.
	first := &secretAfterSeedRepo{mockPlatformRepository: newMockPlatformRepository()}
	svc := service.NewPlatformService(first, &mockTxRunner{repo: first}, &mockOutboxAppender{}, mustSecrets(t))
	settings, err := svc.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if settings.SMTP.Password != domain.SecretMask {
		t.Errorf("password on the first read = %q, want the mask", settings.SMTP.Password)
	}
}

// secretAfterSeedRepo reports nothing stored once, then settings holding a password.
type secretAfterSeedRepo struct {
	*mockPlatformRepository
	reads int
}

func (r *secretAfterSeedRepo) GetSettings(context.Context) (*domain.PlatformSettings, error) {
	r.reads++
	if r.reads <= 2 {
		return nil, domain.ErrSettingsNotFound
	}
	return &domain.PlatformSettings{SMTP: domain.SMTPConfig{Password: "plain-password"}}, nil
}

func TestMaintenance_EndTimeDoesNotCarryOver(t *testing.T) {
	ctx := context.Background()
	svc, _ := seededService(t)
	end := time.Date(2030, 1, 2, 3, 0, 0, 0, time.UTC)
	if _, err := svc.ToggleMaintenanceMode(ctx, service.ToggleMaintenanceDTO{IsActive: true, EstimatedEndAt: &end}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	off, err := svc.ToggleMaintenanceMode(ctx, service.ToggleMaintenanceDTO{IsActive: false}, "u1", "Root")
	if err != nil {
		t.Fatal(err)
	}
	if off.EstimatedEndAt != nil {
		t.Errorf("end time after ending maintenance = %v", off.EstimatedEndAt)
	}
}

const smtpTestPassword = "sendgrid-s3cret"

func mustSecrets(t *testing.T) *secretbox.Box {
	t.Helper()
	box, err := secretbox.New(testSecretsKey)
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func smtpDTO(password string) service.UpdatePlatformSettingsDTO {
	return service.UpdatePlatformSettingsDTO{SMTP: &domain.SMTPConfig{
		Provider: "CUSTOM_SMTP", Host: "smtp.x.io", Port: 587, Username: "u", Password: password,
		FromEmail: "a@x.io", FromName: "X", Encryption: "TLS", IsEnabled: true,
	}}
}

func TestSMTPPassword_IsEncryptedAndOnlyReadableForDelivery(t *testing.T) {
	ctx := context.Background()
	repo := newMockPlatformRepository()
	svc := newPlatformServiceForTest(repo)
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	stored := func(t *testing.T) string {
		t.Helper()
		settings, err := repo.GetSettings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return settings.SMTP.Password
	}
	delivered := func(t *testing.T) string {
		t.Helper()
		smtp, err := svc.GetSMTPForDelivery(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		return smtp.Password
	}

	if _, err := svc.UpdateSettings(ctx, smtpDTO(smtpTestPassword), "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	first := stored(t)
	if !strings.HasPrefix(first, "enc:v1:") || strings.Contains(first, smtpTestPassword) {
		t.Fatalf("stored = %q, want it encrypted", first)
	}
	if got := delivered(t); got != smtpTestPassword {
		t.Errorf("delivered = %q", got)
	}
	settings, err := svc.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if settings.SMTP.Password != "********" {
		t.Errorf("the settings API returned %q, want the mask", settings.SMTP.Password)
	}

	for name, password := range map[string]string{"the mask": "********", "an empty field": ""} {
		if _, err := svc.UpdateSettings(ctx, smtpDTO(password), "u1", "Root"); err != nil {
			t.Fatal(err)
		}
		if got := stored(t); got != first {
			t.Errorf("saving %s changed the stored password", name)
		}
		if got := delivered(t); got != smtpTestPassword {
			t.Errorf("after saving %s: delivered = %q, must not be encrypted twice", name, got)
		}
	}

	if _, err := svc.UpdateSettings(ctx, smtpDTO("a-new-password"), "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	if got := delivered(t); got != "a-new-password" {
		t.Errorf("after changing it: delivered = %q", got)
	}
}

func TestSMTPPassword_FromBeforeEncryption(t *testing.T) {
	ctx := context.Background()
	repo := newMockPlatformRepository()
	svc := newPlatformServiceForTest(repo)
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	settings, err := repo.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.SMTP = domain.SMTPConfig{Host: "smtp.x.io", Port: 587, FromEmail: "a@x.io", Encryption: "TLS", IsEnabled: true, Password: "legacy-plain"}
	if err := repo.SaveSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}

	smtp, err := svc.GetSMTPForDelivery(ctx, "")
	if err != nil || smtp.Password != "legacy-plain" {
		t.Fatalf("password = %v, err = %v: an old row must keep working", smtp, err)
	}
	if _, err := svc.UpdateSettings(ctx, smtpDTO("********"), "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	settings, err = repo.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(settings.SMTP.Password, "enc:v1:") {
		t.Errorf("stored = %q, want it encrypted on next save", settings.SMTP.Password)
	}
	if smtp, err = svc.GetSMTPForDelivery(ctx, ""); err != nil || smtp.Password != "legacy-plain" {
		t.Errorf("password = %+v, err = %v", smtp, err)
	}
}

func TestSMTPSettings_RejectsUnknownEncryption(t *testing.T) {
	ctx := context.Background()
	svc := newPlatformServiceForTest(newMockPlatformRepository())
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	dto := smtpDTO("p")
	dto.SMTP.Encryption = "ROT13"
	if _, err := svc.UpdateSettings(ctx, dto, "u1", "Root"); err == nil {
		t.Error("expected an error")
	}
}

// failingReadRepo stands in for a database that can't read the settings it has.
type failingReadRepo struct {
	*mockPlatformRepository
	saves int
}

func (r *failingReadRepo) GetSettings(context.Context) (*domain.PlatformSettings, error) {
	return nil, errors.New("a stored value can't be read")
}

func (r *failingReadRepo) SaveSettings(context.Context, *domain.PlatformSettings) error {
	r.saves++
	return nil
}

func TestSyncInitialPlatformSettings_NeverOverwritesAfterAFailedRead(t *testing.T) {
	repo := &failingReadRepo{mockPlatformRepository: newMockPlatformRepository()}
	if err := newPlatformServiceForTest(repo).SyncInitialPlatformSettings(context.Background()); err == nil {
		t.Error("expected the read failure to be returned")
	}
	if repo.saves != 0 {
		t.Errorf("saved defaults %d time(s) over settings that exist", repo.saves)
	}
}

func TestGetSMTPForDelivery_ChoosesTheSchoolsSettings(t *testing.T) {
	svc, _, _ := overrideFixture(t)
	ctx := context.Background()
	if _, err := svc.UpdateTenantOverrides(ctx, schoolA, domain.TenantSettingsOverrides{SMTP: schoolSMTP(schoolSMTPPassword)}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name         string
		tenantID     string
		wantHost     string
		wantPassword string
	}{
		{name: "a school with an override", tenantID: schoolA, wantHost: "mail.school.edu", wantPassword: schoolSMTPPassword},
		{name: "a school without one inherits", tenantID: schoolB, wantHost: "smtp.x.io", wantPassword: globalSMTPPassword},
		{name: "no school means global", tenantID: "", wantHost: "smtp.x.io", wantPassword: globalSMTPPassword},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := svc.GetSMTPForDelivery(ctx, tt.tenantID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Host != tt.wantHost || got.Password != tt.wantPassword {
				t.Errorf("got host %q password %q", got.Host, got.Password)
			}
		})
	}
}

func TestGlobalSMSToken_IsEncrypted(t *testing.T) {
	svc, repo, _ := overrideFixture(t)
	ctx := context.Background()
	update := service.UpdatePlatformSettingsDTO{SMS: &domain.SMSConfig{Provider: "TWILIO", AuthToken: "sms-token"}}
	view, err := svc.UpdateSettings(ctx, update, "u1", "Root")
	if err != nil {
		t.Fatal(err)
	}
	if view.SMS.AuthToken != domain.SecretMask {
		t.Errorf("response token = %q", view.SMS.AuthToken)
	}
	stored := repo.settings.SMS.AuthToken
	if !strings.HasPrefix(stored, "enc:v1:") {
		t.Fatalf("stored token = %q", stored)
	}
	update.SMS.AuthToken = domain.SecretMask
	if _, err := svc.UpdateSettings(ctx, update, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	if repo.settings.SMS.AuthToken != stored {
		t.Error("saving the mask encrypted the token a second time")
	}
}
