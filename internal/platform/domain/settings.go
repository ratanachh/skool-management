package domain

import (
	"regexp"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // timezone validation must not depend on the host having zoneinfo installed

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrInvalidSMTPConfig         = apperr.New("invalid SMTP configuration: host, port, and sender email are required")
	ErrInvalidSMTPEncryption     = apperr.New("invalid SMTP configuration: encryption must be TLS, SSL or NONE")
	ErrInvalidLocalization       = apperr.New("invalid localization configuration: timezone and currency are required")
	ErrInvalidBackupSchedule     = apperr.New("invalid backup schedule: frequency must be DAILY, WEEKLY, or MONTHLY")
	ErrInvalidSecurityPolicy     = apperr.New("invalid security policy: minimum password length must be at least 8")
	ErrInvalidSecurityLimits     = apperr.New("invalid security policy: login attempts, lockout and session limits can't be negative")
	ErrInvalidMFAEnforcement     = apperr.New("invalid security policy: MFA enforcement must be OPTIONAL, REQUIRED_FOR_ADMINS or REQUIRED_FOR_ALL")
	ErrInvalidStorageConfig      = apperr.New("invalid storage configuration: max file upload size must be positive")
	ErrInvalidSubscriptionConfig = apperr.New("invalid subscription configuration: trial days must be at least 1")
	ErrSettingsNotFound          = apperr.New("platform settings not found")
	ErrInvalidTimezone           = apperr.New("invalid localization configuration: timezone must be an IANA zone such as Asia/Phnom_Penh")
	ErrInvalidCurrency           = apperr.New("invalid localization configuration: currency must be a 3-letter ISO 4217 code such as USD")
	ErrInvalidDefaultLanguage    = apperr.New("invalid localization configuration: default language must be one of the supported languages")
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

// How an SMTP connection is secured: SMTPEncryptionTLS upgrades with STARTTLS, SMTPEncryptionSSL uses
// TLS from the start (usually port 465).
const (
	SMTPEncryptionTLS  = "TLS"
	SMTPEncryptionSSL  = "SSL"
	SMTPEncryptionNone = "NONE"
)

// SMTPConfig holds outbound email provider details. Stored, Password is encrypted (see
// PlatformService.GetSMTPForDelivery).
type SMTPConfig struct {
	Provider   string `json:"provider"` // SENDGRID, RESEND, AWS_SES, CUSTOM_SMTP
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	Password   string `json:"password,omitempty"`
	FromEmail  string `json:"from_email"`
	FromName   string `json:"from_name"`
	Encryption string `json:"encryption"` // TLS, SSL, NONE
	IsEnabled  bool   `json:"is_enabled"`
	// ManagedBySchool marks a server a school admin chose. It's only ever set by the service, and it
	// limits where mail may connect (see PlatformService.GetSMTPForDelivery).
	ManagedBySchool bool `json:"managed_by_school,omitempty"`
}

// SMSConfig holds SMS gateway configurations. Stored, AuthToken is encrypted.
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

// Validate validates global settings structure
func (s *PlatformSettings) Validate() error {
	if err := s.Security.Validate(); err != nil {
		return err
	}
	if err := validateFeatureFlagNames(s.FeatureFlags); err != nil {
		return err
	}
	if s.Storage.MaxUploadSizeMB < 0 {
		return ErrInvalidStorageConfig
	}
	if s.Subscription.DefaultTrialDays < 0 {
		return ErrInvalidSubscriptionConfig
	}
	if err := s.SMTP.Validate(); err != nil {
		return err
	}
	if err := s.Localization.Validate(); err != nil {
		return err
	}
	if s.BackupSchedule.IsEnabled {
		freq := strings.ToUpper(strings.TrimSpace(s.BackupSchedule.Frequency))
		if freq != "DAILY" && freq != "WEEKLY" && freq != "MONTHLY" {
			return ErrInvalidBackupSchedule
		}
	}
	return nil
}

// Validate checks the minimum password length, when one is set, and the values auth-service acts on.
func (c SecurityPolicyConfig) Validate() error {
	if c.MinPasswordLength > 0 && c.MinPasswordLength < 8 {
		return ErrInvalidSecurityPolicy
	}
	if c.MaxLoginAttempts < 0 || c.LockoutDurationMins < 0 || c.SessionTimeoutMins < 0 {
		return ErrInvalidSecurityLimits
	}
	switch c.MFAEnforcement {
	case "", "OPTIONAL", "REQUIRED_FOR_ADMINS", "REQUIRED_FOR_ALL":
		return nil
	}
	return ErrInvalidMFAEnforcement
}

// Validate checks what's needed to send mail. Disabled settings can be incomplete.
func (c SMTPConfig) Validate() error {
	if !c.IsEnabled {
		return nil
	}
	if strings.TrimSpace(c.Host) == "" || c.Port <= 0 || strings.TrimSpace(c.FromEmail) == "" {
		return ErrInvalidSMTPConfig
	}
	switch c.Encryption {
	case SMTPEncryptionTLS, SMTPEncryptionSSL, SMTPEncryptionNone:
		return nil
	}
	return ErrInvalidSMTPEncryption
}

var currencyCodePattern = regexp.MustCompile(`^[A-Z]{3}$`)

// Validate checks that the timezone is a real IANA zone, the currency is an ISO 4217-shaped code,
// and the default language is among the supported languages (when any are listed).
func (l LocalizationConfig) Validate() error {
	timezone := strings.TrimSpace(l.DefaultTimezone)
	currency := strings.TrimSpace(l.DefaultCurrency)
	if timezone == "" || currency == "" {
		return ErrInvalidLocalization
	}
	if _, err := time.LoadLocation(timezone); err != nil || timezone == "Local" {
		return ErrInvalidTimezone
	}
	if !currencyCodePattern.MatchString(currency) {
		return ErrInvalidCurrency
	}
	if l.DefaultLanguage != "" && len(l.SupportedLanguages) > 0 && !slices.Contains(l.SupportedLanguages, l.DefaultLanguage) {
		return ErrInvalidDefaultLanguage
	}
	return nil
}
