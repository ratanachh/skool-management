package domain

import (
	"time"
)

// PlatformSettings represents global SaaS configurations for Super Admins
type PlatformSettings struct {
	ID             string                     `json:"id"`
	General        GeneralConfig              `json:"general"`
	Security       SecurityPolicyConfig       `json:"security"`
	Storage        StorageConfig              `json:"storage"`
	Subscription   SubscriptionDefaultsConfig `json:"subscription"`
	FeatureFlags   map[string]bool            `json:"feature_flags"`
	SMTP           SMTPConfig                 `json:"smtp"`
	SMS            SMSConfig                  `json:"sms"`
	Localization   LocalizationConfig         `json:"localization"`
	Maintenance    MaintenanceConfig          `json:"maintenance"`
	BackupSchedule BackupScheduleConfig       `json:"backup_schedule"`
	UpdatedAt      time.Time                  `json:"updated_at"`
}

// GeneralConfig holds platform branding and contact defaults
type GeneralConfig struct {
	PlatformName      string `json:"platform_name"`
	PlatformTagline   string `json:"platform_tagline"`
	SupportEmail      string `json:"support_email"`
	SupportPhone      string `json:"support_phone"`
	LogoURL           string `json:"logo_url"`
	FaviconURL        string `json:"favicon_url"`
	TermsOfServiceURL string `json:"terms_of_service_url"`
	PrivacyPolicyURL  string `json:"privacy_policy_url"`
}

// SecurityPolicyConfig holds global IAM & password policies
type SecurityPolicyConfig struct {
	MinPasswordLength   int    `json:"min_password_length"`
	RequireUppercase    bool   `json:"require_uppercase"`
	RequireNumbers      bool   `json:"require_numbers"`
	RequireSpecialChars bool   `json:"require_special_chars"`
	MaxLoginAttempts    int    `json:"max_login_attempts"`
	LockoutDurationMins int    `json:"lockout_duration_mins"`
	SessionTimeoutMins  int    `json:"session_timeout_mins"`
	MFAEnforcement      string `json:"mfa_enforcement"` // OPTIONAL, REQUIRED_FOR_ADMINS, REQUIRED_FOR_ALL
}

// StorageConfig holds global asset upload and S3/CDN configuration
type StorageConfig struct {
	Provider         string   `json:"provider"` // LOCAL, S3, MINIO, GCS
	BucketName       string   `json:"bucket_name"`
	Region           string   `json:"region"`
	Endpoint         string   `json:"endpoint,omitempty"`
	AccessKey        string   `json:"access_key,omitempty"`
	SecretKey        string   `json:"secret_key,omitempty"`
	MaxUploadSizeMB  int      `json:"max_upload_size_mb"`
	AllowedMIMETypes []string `json:"allowed_mime_types"`
	CDNEndpoint      string   `json:"cdn_endpoint,omitempty"`
}

// SubscriptionDefaultsConfig holds default limits for new school tenant signups
type SubscriptionDefaultsConfig struct {
	DefaultTrialDays   int    `json:"default_trial_days"`
	GracePeriodDays    int    `json:"grace_period_days"`
	DefaultPlanID      string `json:"default_plan_id"`
	DefaultMaxStudents int    `json:"default_max_students"`
	DefaultMaxTeachers int    `json:"default_max_teachers"`
	DefaultStorageMB   int64  `json:"default_storage_mb"`
}

// SMTPConfig holds outbound email provider details
type SMTPConfig struct {
	Provider        string `json:"provider"` // SENDGRID, RESEND, AWS_SES, CUSTOM_SMTP
	Host            string `json:"host"`
	Port            int    `json:"port"`
	Username        string `json:"username"`
	Password        string `json:"password,omitempty"`
	FromEmail       string `json:"from_email"`
	FromName        string `json:"from_name"`
	Encryption      string `json:"encryption"` // TLS, SSL, NONE
	IsEnabled       bool   `json:"is_enabled"`
	ManagedBySchool bool   `json:"managed_by_school,omitempty"`
}

// SMSConfig holds SMS gateway configurations
type SMSConfig struct {
	Provider   string `json:"provider"` // TWILIO, AWS_SNS, LOCAL_GATEWAY
	AccountSID string `json:"account_sid,omitempty"`
	AuthToken  string `json:"auth_token,omitempty"`
	SenderID   string `json:"sender_id"`
	IsEnabled  bool   `json:"is_enabled"`
}

// LocalizationConfig defines global platform defaults
type LocalizationConfig struct {
	DefaultTimezone    string   `json:"default_timezone"`
	DefaultCurrency    string   `json:"default_currency"` // USD, KHR, EUR, etc.
	DateFormat         string   `json:"date_format"`      // YYYY-MM-DD, DD/MM/YYYY
	DefaultLanguage    string   `json:"default_language"` // en, km
	SupportedLanguages []string `json:"supported_languages"`
}

// MaintenanceConfig controls system maintenance mode
type MaintenanceConfig struct {
	IsActive       bool       `json:"is_active"`
	NoticeMessage  string     `json:"notice_message"`
	EstimatedEndAt *time.Time `json:"estimated_end_at,omitempty"`
	AllowedIPs     []string   `json:"allowed_ips,omitempty"`
}

// BackupScheduleConfig controls automated database snapshots
type BackupScheduleConfig struct {
	IsEnabled     bool   `json:"is_enabled"`
	Frequency     string `json:"frequency"`       // DAILY, WEEKLY, MONTHLY
	BackupTimeUTC string `json:"backup_time_utc"` // e.g. "02:00"
	RetentionDays int    `json:"retention_days"`
	StorageBucket string `json:"storage_bucket"`
}

// UpdatePlatformSettingsDTO represents the mutation payload for PUT /platform/settings
type UpdatePlatformSettingsDTO struct {
	General        *GeneralConfig              `json:"general,omitempty"`
	Security       *SecurityPolicyConfig       `json:"security,omitempty"`
	Storage        *StorageConfig              `json:"storage,omitempty"`
	Subscription   *SubscriptionDefaultsConfig `json:"subscription,omitempty"`
	FeatureFlags   map[string]bool             `json:"feature_flags,omitempty"`
	SMTP           *SMTPConfig                 `json:"smtp,omitempty"`
	SMS            *SMSConfig                  `json:"sms,omitempty"`
	Localization   *LocalizationConfig         `json:"localization,omitempty"`
	Maintenance    *MaintenanceConfig          `json:"maintenance,omitempty"`
	BackupSchedule *BackupScheduleConfig       `json:"backup_schedule,omitempty"`
}

// ToggleMaintenanceDTO represents the payload for PATCH /platform/maintenance
type ToggleMaintenanceDTO struct {
	IsActive       bool       `json:"is_active"`
	NoticeMessage  string     `json:"notice_message"`
	EstimatedEndAt *time.Time `json:"estimated_end_at,omitempty"`
	AllowedIPs     []string   `json:"allowed_ips,omitempty"`
}

// PlatformSettingsAPIResponse represents standard APIResponse envelope
type PlatformSettingsAPIResponse struct {
	Success bool              `json:"success"`
	Message string            `json:"message,omitempty"`
	Data    *PlatformSettings `json:"data,omitempty"`
}

// MaintenanceAPIResponse represents standard maintenance envelope
type MaintenanceAPIResponse struct {
	Success bool               `json:"success"`
	Message string             `json:"message,omitempty"`
	Data    *MaintenanceConfig `json:"data,omitempty"`
}

// PlatformAnalyticsKPIs contains high-level KPIs aggregated across all schools.
type PlatformAnalyticsKPIs struct {
	TotalSchools        int       `json:"total_schools"`
	ActiveSchools       int       `json:"active_schools"`
	TrialSchools        int       `json:"trial_schools"`
	SuspendedSchools    int       `json:"suspended_schools"`
	DeactivatedSchools  int       `json:"deactivated_schools"`
	TotalStudents       int       `json:"total_students"`
	TotalTeachers       int       `json:"total_teachers"`
	TotalParents        int       `json:"total_parents"`
	TotalAdmins         int       `json:"total_admins"`
	DailyActiveUsers    int       `json:"daily_active_users"`
	MonthlyNewSchools   int       `json:"monthly_new_schools"`
	MonthlyNewStudents  int       `json:"monthly_new_students"`
	EnrollmentGrowthPct float64   `json:"enrollment_growth_pct"`
	CalculatedAt        time.Time `json:"calculated_at"`
}

// SystemActivityEvent represents a live audit/activity item on the platform.
type SystemActivityEvent struct {
	ID          string         `json:"id"`
	EventType   string         `json:"event_type"`
	Description string         `json:"description"`
	TenantID    string         `json:"tenant_id,omitempty"`
	ActorID     string         `json:"actor_id,omitempty"`
	ActorName   string         `json:"actor_name,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
}

// PlatformDashboardData combines analytics KPIs with recent activity feed.
type PlatformDashboardData struct {
	KPIs             *PlatformAnalyticsKPIs `json:"kpis"`
	RecentActivities []*SystemActivityEvent `json:"recent_activities"`
	TotalActivities  int64                  `json:"total_activities"`
}

// PlatformAnalyticsAPIResponse represents envelope for GET /platform/analytics
type PlatformAnalyticsAPIResponse struct {
	Success bool                   `json:"success"`
	Message string                 `json:"message,omitempty"`
	Data    *PlatformDashboardData `json:"data,omitempty"`
}

// PaginationMeta represents pagination metadata from API responses.
type PaginationMeta struct {
	Total      int64 `json:"total"`
	Page       int   `json:"page"`
	PageSize   int   `json:"page_size"`
	TotalPages int   `json:"total_pages"`
}

// PlatformActivitiesAPIResponse represents envelope for GET /platform/activities.
type PlatformActivitiesAPIResponse struct {
	Success bool                   `json:"success"`
	Data    []*SystemActivityEvent `json:"data"`
	Meta    *PaginationMeta        `json:"meta,omitempty"`
	Message string                 `json:"message,omitempty"`
}

// PlatformActivitiesData represents paginated activities for view rendering.
type PlatformActivitiesData struct {
	Events     []*SystemActivityEvent
	Page       int
	PageSize   int
	Total      int64
	TotalPages int
}

// ClusterServiceStatus represents the health/latency probe status of an infrastructure component.
type ClusterServiceStatus struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Status      string `json:"status"` // "Healthy", "Degraded", "Offline"
	Latency     string `json:"latency"`
	BadgeType   string `json:"badge_type"` // "success", "warning", "danger"
}
