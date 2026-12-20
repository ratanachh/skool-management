package domain

import (
	"github.com/ratanachh/skool-management/pkg/settingsfields"
)

// Sections of platform_settings holding a school's own configuration.
const (
	SectionGeneral  = "general"
	SectionBranding = "branding"
	SectionRegional = "regional"
	SectionPolicies = "policies"
)

// ConfigSections lists the sections of platform_settings this package owns.
func ConfigSections() []string {
	return []string{SectionGeneral, SectionBranding, SectionRegional, SectionPolicies}
}

// tenantGeneral is the part of the general section a school has: the same setting the platform has
// globally. A school with no phone gets no row, and doesn't take on the platform's.
type tenantGeneral struct {
	SupportPhone string `json:"support_phone,omitempty"`
}

// What a school has until it saves its own regional settings.
const (
	defaultCountry  = "US"
	defaultCurrency = "USD"
	defaultTimezone = "UTC"
	defaultLanguage = "en"
)

// ConfigFields flattens the school's configuration into stored fields. A regional value the school
// never saved (empty, or a default filled in on load) gets no field, so the school keeps following the
// default instead of having it stored as its own choice.
func (t *SchoolTenant) ConfigFields() ([]settingsfields.Field, error) {
	general, err := settingsfields.Encode(SectionGeneral, tenantGeneral{SupportPhone: t.Phone})
	if err != nil {
		return nil, err
	}
	branding, err := settingsfields.Encode(SectionBranding, t.Branding)
	if err != nil {
		return nil, err
	}
	regional, err := settingsfields.Encode(SectionRegional, t.savedRegional())
	if err != nil {
		return nil, err
	}
	policies, err := settingsfields.Encode(SectionPolicies, t.Policies)
	if err != nil {
		return nil, err
	}

	fields := append(append(general, branding...), policies...)
	for _, field := range regional {
		if field.Value != "" {
			fields = append(fields, field)
		}
	}
	return fields, nil
}

// ApplyConfigFields sets the school's configuration from stored fields, using the defaults for anything
// not stored.
func (t *SchoolTenant) ApplyConfigFields(fields []settingsfields.Field) error {
	var general tenantGeneral
	t.Branding = TenantBranding{}
	t.Regional = TenantRegional{}
	t.Policies = TenantPolicies{}

	bySection := settingsfields.GroupBySection(fields)
	if err := settingsfields.Decode(SectionGeneral, bySection[SectionGeneral], &general); err != nil {
		return err
	}
	t.Phone = general.SupportPhone
	if err := settingsfields.Decode(SectionBranding, bySection[SectionBranding], &t.Branding); err != nil {
		return err
	}
	if err := settingsfields.Decode(SectionRegional, bySection[SectionRegional], &t.Regional); err != nil {
		return err
	}
	if err := settingsfields.Decode(SectionPolicies, bySection[SectionPolicies], &t.Policies); err != nil {
		return err
	}
	t.defaultedRegional = t.Regional.applyDefaults()
	return nil
}

// savedRegional is Regional without the defaults filled in on load: only what the school saved or sent.
func (t *SchoolTenant) savedRegional() TenantRegional {
	saved := t.Regional
	values, defaulted := saved.fields(), t.defaultedRegional.fields()
	for i, value := range values {
		if *defaulted[i] != "" && *value == *defaulted[i] {
			*value = ""
		}
	}
	return saved
}

// fields lists the regional values in a fixed order: country, currency, timezone, default language.
func (r *TenantRegional) fields() [4]*string {
	return [4]*string{&r.Country, &r.Currency, &r.Timezone, &r.DefaultLanguage}
}

// applyDefaults fills every empty value with its default and returns the defaults it filled in.
func (r *TenantRegional) applyDefaults() TenantRegional {
	var filled TenantRegional
	fallbacks := [4]string{defaultCountry, defaultCurrency, defaultTimezone, defaultLanguage}
	values, record := r.fields(), filled.fields()
	for i, value := range values {
		if *value == "" {
			*value = fallbacks[i]
			*record[i] = fallbacks[i]
		}
	}
	return filled
}
