package domain

import (
	"github.com/ratanachh/skool-management/pkg/settingsfields"
)

// Settings sections, named as the API and the platform_settings.section column name them.
const (
	SectionGeneral        = "general"
	SectionSecurity       = "security"
	SectionStorage        = "storage"
	SectionSubscription   = "subscription"
	SectionFeatureFlags   = "feature_flags"
	SectionSMTP           = "smtp"
	SectionSMS            = "sms"
	SectionLocalization   = "localization"
	SectionMaintenance    = "maintenance"
	SectionBackupSchedule = "backup_schedule"
)

// How a SettingField's Value is written.
const (
	SettingTypeString  = settingsfields.TypeString
	SettingTypeNumber  = settingsfields.TypeNumber
	SettingTypeBoolean = settingsfields.TypeBoolean
	SettingTypeJSON    = settingsfields.TypeJSON
)

// SettingField is one stored setting: one row of platform_settings.
type SettingField = settingsfields.Field

// GlobalSections lists the sections of the global settings.
func GlobalSections() []string {
	return []string{
		SectionGeneral, SectionSecurity, SectionStorage, SectionSubscription, SectionFeatureFlags,
		SectionSMTP, SectionSMS, SectionLocalization, SectionMaintenance, SectionBackupSchedule,
	}
}

// OverridableSections lists the sections a school can have its own value for. A school's rows can hold
// other sections too, such as its branding, which belong to the tenant package.
func OverridableSections() []string {
	return []string{SectionFeatureFlags, SectionSecurity, SectionSMTP, SectionSMS}
}

// settingsSection pairs a section's name with where its value lives.
type settingsSection struct {
	name   string
	target any
}

func (s *PlatformSettings) sections() []settingsSection {
	return []settingsSection{
		{SectionGeneral, &s.General},
		{SectionSecurity, &s.Security},
		{SectionStorage, &s.Storage},
		{SectionSubscription, &s.Subscription},
		{SectionFeatureFlags, &s.FeatureFlags},
		{SectionSMTP, &s.SMTP},
		{SectionSMS, &s.SMS},
		{SectionLocalization, &s.Localization},
		{SectionMaintenance, &s.Maintenance},
		{SectionBackupSchedule, &s.BackupSchedule},
	}
}

// ToFields flattens the settings into one field per setting.
func (s *PlatformSettings) ToFields() ([]SettingField, error) {
	var fields []SettingField
	for _, section := range s.sections() {
		sectionFields, err := settingsfields.Encode(section.name, section.target)
		if err != nil {
			return nil, err
		}
		fields = append(fields, sectionFields...)
	}
	return fields, nil
}

// SettingsFromFields rebuilds settings from stored fields. A section it doesn't know is ignored, so a
// row added by a newer version doesn't stop this one reading the rest.
func SettingsFromFields(fields []SettingField) (*PlatformSettings, error) {
	settings := &PlatformSettings{}
	bySection := settingsfields.GroupBySection(fields)
	for _, section := range settings.sections() {
		sectionFields, ok := bySection[section.name]
		if !ok {
			continue
		}
		if err := settingsfields.Decode(section.name, sectionFields, section.target); err != nil {
			return nil, err
		}
	}
	if settings.FeatureFlags == nil {
		settings.FeatureFlags = make(map[string]bool)
	}
	return settings, nil
}
