package domain

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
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

// How a SettingField's Value is written. A string is the plain text; anything else is its JSON form,
// which for a list means text such as ["en","km"].
const (
	SettingTypeString  = "string"
	SettingTypeNumber  = "number"
	SettingTypeBoolean = "boolean"
	SettingTypeJSON    = "json"
)

// SettingField is one stored setting: one row of platform_settings.
type SettingField struct {
	Section string
	Name    string
	Value   string
	Type    string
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

// ToFields flattens the settings into one field per setting, using each section's json tags as the
// field names. A value that encodes to null or is left out by omitempty gets no field, and reads back
// as its zero value.
func (s *PlatformSettings) ToFields() ([]SettingField, error) {
	var fields []SettingField
	for _, section := range s.sections() {
		sectionFields, err := fieldsOf(section.name, section.target)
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
	bySection := groupBySection(fields)
	for _, section := range settings.sections() {
		sectionFields, ok := bySection[section.name]
		if !ok {
			continue
		}
		if err := decodeSection(section.name, sectionFields, section.target); err != nil {
			return nil, err
		}
	}
	if settings.FeatureFlags == nil {
		settings.FeatureFlags = make(map[string]bool)
	}
	return settings, nil
}

func groupBySection(fields []SettingField) map[string][]SettingField {
	bySection := make(map[string][]SettingField)
	for _, field := range fields {
		bySection[field.Section] = append(bySection[field.Section], field)
	}
	return bySection
}

// fieldsOf splits one section into fields. Names are sorted so the result is stable.
func fieldsOf(section string, value any) ([]SettingField, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("failed to encode settings section %s: %w", section, err)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &document); err != nil {
		return nil, fmt.Errorf("settings section %s is not an object: %w", section, err)
	}
	fields := make([]SettingField, 0, len(document))
	for _, name := range slices.Sorted(maps.Keys(document)) {
		field, ok, err := fieldFromJSON(section, name, document[name])
		if err != nil {
			return nil, err
		}
		if ok {
			fields = append(fields, field)
		}
	}
	return fields, nil
}

// fieldFromJSON builds one field from its JSON value. ok is false for null.
func fieldFromJSON(section string, name string, raw json.RawMessage) (field SettingField, ok bool, err error) {
	field = SettingField{Section: section, Name: name, Value: string(raw)}
	switch raw[0] {
	case 'n':
		return SettingField{}, false, nil
	case '"':
		field.Type = SettingTypeString
		if err := json.Unmarshal(raw, &field.Value); err != nil {
			return SettingField{}, false, fmt.Errorf("failed to read setting %s.%s: %w", section, name, err)
		}
	case 't', 'f':
		field.Type = SettingTypeBoolean
	case '[', '{':
		field.Type = SettingTypeJSON
	default:
		field.Type = SettingTypeNumber
	}
	return field, true, nil
}

// decodeSection fills target from a section's fields. Its errors name the field but never the value,
// which may be a credential.
func decodeSection(section string, fields []SettingField, target any) error {
	document := make(map[string]json.RawMessage, len(fields))
	for _, field := range fields {
		raw, err := field.jsonValue()
		if err != nil {
			return err
		}
		document[field.Name] = raw
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return fmt.Errorf("failed to read settings section %s: %w", section, err)
	}
	if err := json.Unmarshal(encoded, target); err != nil {
		return fmt.Errorf("settings section %s holds a value of the wrong type: %w", section, err)
	}
	return nil
}

func (f SettingField) jsonValue() (json.RawMessage, error) {
	if f.Type == SettingTypeString {
		raw, err := json.Marshal(f.Value)
		if err != nil {
			return nil, fmt.Errorf("failed to read setting %s.%s: %w", f.Section, f.Name, err)
		}
		return raw, nil
	}
	if !json.Valid([]byte(f.Value)) {
		return nil, fmt.Errorf("setting %s.%s is not a valid %s value", f.Section, f.Name, f.Type)
	}
	return json.RawMessage(f.Value), nil
}
