package domain

// Sections of platform settings a school can override.
const (
	OverrideSectionFeatureFlags = "feature_flags"
	OverrideSectionSecurity     = "security"
	OverrideSectionSMTP         = "smtp"
	OverrideSectionSMS          = "sms"
)

// TenantSettingsOverrides holds the settings a school has in place of the global ones. A nil section
// means the school inherits the global value.
type TenantSettingsOverrides struct {
	FeatureFlags map[string]bool       `json:"feature_flags,omitempty"`
	Security     *SecurityPolicyConfig `json:"security,omitempty"`
	SMTP         *SMTPConfig           `json:"smtp,omitempty"`
	SMS          *SMSConfig            `json:"sms,omitempty"`
}

// TenantSettingsView is GET /platform/tenants/{id}/settings: the school's overrides, what it inherits
// otherwise, and the outcome. Credentials are masked.
type TenantSettingsView struct {
	Overrides TenantSettingsOverrides `json:"overrides"`
	Global    TenantSettingsOverrides `json:"global"`
	Effective TenantSettingsOverrides `json:"effective"`
}

// Where a school's outgoing mail settings come from.
const (
	SMTPSourceGlobal   = "global"
	SMTPSourcePlatform = "platform"
	SMTPSourceSchool   = "school"
)

// SchoolSMTP is what a school admin sees of their mail settings. SMTP is only present for a server the
// school saved itself.
type SchoolSMTP struct {
	Source string      `json:"source"`
	SMTP   *SMTPConfig `json:"smtp,omitempty"`
}
