package platform_test

import (
	"context"
	"errors"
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

func newMockPlatformRepository() *mockPlatformRepository {
	return &mockPlatformRepository{
		activities: make([]*domain.SystemActivityEvent, 0),
		tenants:    make(map[string]*domain.TenantSettingsOverrides),
	}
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
