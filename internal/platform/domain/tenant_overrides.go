package domain

import (
	"maps"

	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/settingsfields"
)

// SecretMask is what the API shows, and accepts back, in place of a stored credential.
const SecretMask = "********"

const maxFeatureFlagNameLength = 128

var (
	ErrSMTPHostNotAllowed     = apperr.New("the mail server must be a public host name or address that can be found")
	ErrSMTPPortNotAllowed     = apperr.New("the mail server port must be 25, 465, 587 or 2525")
	ErrSMTPEncryptionRequired = apperr.New("the mail server must use TLS or SSL encryption")
	ErrSMTPPasswordRequired   = apperr.New("enter the password again: it's needed whenever the server or username changes")
	ErrInvalidSMTPSender      = apperr.New("enter a valid sender email and a sender name on a single line")
	ErrTenantNotFound         = apperr.New("school not found")
	ErrSectionNotOverridable  = apperr.New("this settings section can't be overridden for a school")
	ErrEmptyTenantOverride    = apperr.New("at least one settings section is required")
	ErrInvalidFeatureFlagName = apperr.New("invalid feature flag: its name must be 1 to 128 characters")
	ErrTenantIdentityRequired = apperr.New("this account doesn't belong to a school")
)

// TenantSettingsOverrides holds the settings one school has in place of the global ones. A nil section,
// or a nil feature flag map, means the school inherits the global value.
type TenantSettingsOverrides struct {
	FeatureFlags map[string]bool       `json:"feature_flags,omitempty"`
	Security     *SecurityPolicyConfig `json:"security,omitempty"`
	SMTP         *SMTPConfig           `json:"smtp,omitempty"`
	SMS          *SMSConfig            `json:"sms,omitempty"`
}

// IsOverridableSection reports whether a school may have its own value for section.
func IsOverridableSection(section string) bool {
	switch section {
	case SectionFeatureFlags, SectionSecurity, SectionSMTP, SectionSMS:
		return true
	}
	return false
}

// Validate checks the sections that are set.
func (o *TenantSettingsOverrides) Validate() error {
	if err := validateFeatureFlagNames(o.FeatureFlags); err != nil {
		return err
	}
	if o.Security != nil {
		if err := o.Security.Validate(); err != nil {
			return err
		}
	}
	if o.SMTP != nil {
		if err := o.SMTP.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func validateFeatureFlagNames(flags map[string]bool) error {
	for name := range flags {
		if name == "" || len(name) > maxFeatureFlagNameLength {
			return ErrInvalidFeatureFlagName
		}
	}
	return nil
}

// Apply returns global with these overrides in effect, leaving global unchanged. Feature flags combine
// key by key. Every other section is replaced whole and never merged by field: combining a school's
// SMTP host with the global password would send that password to the school's server.
func (o *TenantSettingsOverrides) Apply(global *PlatformSettings) *PlatformSettings {
	effective := *global
	effective.FeatureFlags = maps.Clone(global.FeatureFlags)
	if effective.FeatureFlags == nil {
		effective.FeatureFlags = make(map[string]bool, len(o.FeatureFlags))
	}
	maps.Copy(effective.FeatureFlags, o.FeatureFlags)
	if o.Security != nil {
		effective.Security = *o.Security
	}
	if o.SMTP != nil {
		effective.SMTP = *o.SMTP
	}
	if o.SMS != nil {
		effective.SMS = *o.SMS
	}
	return &effective
}

// WithoutSection returns a copy with one section back to inheriting the global value.
func (o *TenantSettingsOverrides) WithoutSection(section string) *TenantSettingsOverrides {
	remaining := *o
	switch section {
	case SectionFeatureFlags:
		remaining.FeatureFlags = nil
	case SectionSecurity:
		remaining.Security = nil
	case SectionSMTP:
		remaining.SMTP = nil
	case SectionSMS:
		remaining.SMS = nil
	}
	return &remaining
}

// ToFields flattens the sections that are set, as PlatformSettings.ToFields does.
func (o *TenantSettingsOverrides) ToFields() ([]SettingField, error) {
	var fields []SettingField
	for _, section := range []settingsSection{
		{SectionFeatureFlags, o.FeatureFlags},
		{SectionSecurity, o.Security},
		{SectionSMTP, o.SMTP},
		{SectionSMS, o.SMS},
	} {
		sectionFields, err := settingsfields.Encode(section.name, section.target)
		if err != nil {
			return nil, err
		}
		fields = append(fields, sectionFields...)
	}
	return fields, nil
}

// TenantOverridesFromFields rebuilds overrides from stored fields. A section with no fields stays nil,
// and fields in a section a school can't override are ignored, so a stray row can't take effect.
func TenantOverridesFromFields(fields []SettingField) (*TenantSettingsOverrides, error) {
	overrides := &TenantSettingsOverrides{}
	bySection := settingsfields.GroupBySection(fields)
	if sectionFields, ok := bySection[SectionFeatureFlags]; ok {
		if err := settingsfields.Decode(SectionFeatureFlags, sectionFields, &overrides.FeatureFlags); err != nil {
			return nil, err
		}
	}
	if sectionFields, ok := bySection[SectionSecurity]; ok {
		overrides.Security = &SecurityPolicyConfig{}
		if err := settingsfields.Decode(SectionSecurity, sectionFields, overrides.Security); err != nil {
			return nil, err
		}
	}
	if sectionFields, ok := bySection[SectionSMTP]; ok {
		overrides.SMTP = &SMTPConfig{}
		if err := settingsfields.Decode(SectionSMTP, sectionFields, overrides.SMTP); err != nil {
			return nil, err
		}
	}
	if sectionFields, ok := bySection[SectionSMS]; ok {
		overrides.SMS = &SMSConfig{}
		if err := settingsfields.Decode(SectionSMS, sectionFields, overrides.SMS); err != nil {
			return nil, err
		}
	}
	return overrides, nil
}
