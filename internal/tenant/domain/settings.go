package domain

import (
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrInvalidColor    = apperr.New("colors must be hex values such as #2563EB")
	ErrInvalidLogoURL  = apperr.New("logo must be an uploaded asset path or an https URL")
	ErrInvalidEmail    = apperr.New("contact email is not a valid email address")
	ErrInvalidTimezone = apperr.New("timezone must be a valid IANA timezone such as Asia/Phnom_Penh")
	ErrInvalidCurrency = apperr.New("currency must be a three-letter ISO 4217 code such as USD")
	ErrInvalidCountry  = apperr.New("country must be a two-letter ISO 3166 code such as KH")
	ErrInvalidLanguage = apperr.New("default language must be en or km")

	ErrNameTooLong           = apperr.Newf("school name must be at most %d characters", MaxNameLength)
	ErrEmailTooLong          = apperr.Newf("contact email must be at most %d characters", MaxEmailLength)
	ErrRegistrationNoTooLong = apperr.Newf("registration number must be at most %d characters", MaxRegistrationNoLength)
)

// The longest values the tenants table holds (VARCHAR(n) counts characters, not bytes).
const (
	MaxNameLength           = 255
	MaxEmailLength          = 255
	MaxRegistrationNoLength = 100
)

var (
	hexColorRegex = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	currencyRegex = regexp.MustCompile(`^[A-Z]{3}$`)
	countryRegex  = regexp.MustCompile(`^[A-Z]{2}$`)
)

// ValidationError marks a settings change rejected because of what the caller sent.
type ValidationError struct {
	Err error
}

func (e *ValidationError) Error() string { return e.Err.Error() }

func (e *ValidationError) Unwrap() error { return e.Err }

// TenantRegional holds a school's regional defaults.
type TenantRegional struct {
	Country         string `json:"country"`
	Currency        string `json:"currency"`
	Timezone        string `json:"timezone"`
	DefaultLanguage string `json:"default_language"`
}

// TenantPolicies holds the access policies a school enforces for its own users.
type TenantPolicies struct {
	RequireStaff2FA        bool `json:"require_staff_2fa"`
	ParentSelfRegistration bool `json:"parent_self_registration"`
}

// TenantSettingsUpdate is a partial change to the settings a school manages itself: a nil field is
// left as it is. Subdomain, status, plan and quotas are deliberately absent because they belong to
// the platform.
type TenantSettingsUpdate struct {
	Name                   *string `json:"name,omitempty"`
	Email                  *string `json:"email,omitempty"`
	Phone                  *string `json:"phone,omitempty"`
	Address                *string `json:"address,omitempty"`
	RegistrationNo         *string `json:"registration_number,omitempty"`
	LogoURL                *string `json:"logo_url,omitempty"`
	PrimaryColor           *string `json:"primary_color,omitempty"`
	AccentColor            *string `json:"accent_color,omitempty"`
	SchoolMotto            *string `json:"school_motto,omitempty"`
	Country                *string `json:"country,omitempty"`
	Currency               *string `json:"currency,omitempty"`
	Timezone               *string `json:"timezone,omitempty"`
	DefaultLanguage        *string `json:"default_language,omitempty"`
	RequireStaff2FA        *bool   `json:"require_staff_2fa,omitempty"`
	ParentSelfRegistration *bool   `json:"parent_self_registration,omitempty"`
}

// ApplySettings merges update into the tenant and validates the result. On error the tenant may be
// partly changed, so callers must not persist it.
func (t *SchoolTenant) ApplySettings(update TenantSettingsUpdate) error {
	setTrimmed := func(target *string, value *string) {
		if value != nil {
			*target = strings.TrimSpace(*value)
		}
	}
	setTrimmed(&t.Name, update.Name)
	setTrimmed(&t.Email, update.Email)
	setTrimmed(&t.Phone, update.Phone)
	setTrimmed(&t.Address, update.Address)
	setTrimmed(&t.RegistrationNo, update.RegistrationNo)
	setTrimmed(&t.Branding.LogoURL, update.LogoURL)
	setTrimmed(&t.Branding.PrimaryColor, update.PrimaryColor)
	setTrimmed(&t.Branding.AccentColor, update.AccentColor)
	setTrimmed(&t.Branding.SchoolMotto, update.SchoolMotto)
	regional, defaulted := t.Regional.fields(), t.defaultedRegional.fields()
	for i, sent := range [4]*string{update.Country, update.Currency, update.Timezone, update.DefaultLanguage} {
		if sent != nil {
			// A value the school sends is its own, even when it equals the default.
			setTrimmed(regional[i], sent)
			*defaulted[i] = ""
		}
	}
	if update.RequireStaff2FA != nil {
		t.Policies.RequireStaff2FA = *update.RequireStaff2FA
	}
	if update.ParentSelfRegistration != nil {
		t.Policies.ParentSelfRegistration = *update.ParentSelfRegistration
	}
	return t.ValidateSettings()
}

// ValidateRegistration checks a school about to be registered with the same rules a settings save
// uses, so a school can't be created with values it could never save again. Regional values left
// empty follow the defaults, as they do once the school is stored.
func (t *SchoolTenant) ValidateRegistration() error {
	if err := t.Validate(); err != nil {
		return &ValidationError{Err: err}
	}
	check := *t
	check.Regional.applyDefaults()
	return check.ValidateSettings()
}

// ValidateSettings checks everything a school manages about itself. A failure is a *ValidationError.
func (t *SchoolTenant) ValidateSettings() error {
	if err := t.validateSettings(); err != nil {
		return &ValidationError{Err: err}
	}
	return nil
}

func (t *SchoolTenant) validateSettings() error {
	if err := t.Validate(); err != nil {
		return err
	}
	if utf8.RuneCountInString(t.Name) > MaxNameLength {
		return ErrNameTooLong
	}
	if utf8.RuneCountInString(t.Email) > MaxEmailLength {
		return ErrEmailTooLong
	}
	if utf8.RuneCountInString(t.RegistrationNo) > MaxRegistrationNoLength {
		return ErrRegistrationNoTooLong
	}
	if _, err := mail.ParseAddress(t.Email); err != nil {
		return ErrInvalidEmail
	}
	for _, color := range []string{t.Branding.PrimaryColor, t.Branding.AccentColor} {
		if color != "" && !hexColorRegex.MatchString(color) {
			return ErrInvalidColor
		}
	}
	if !isSafeLogoURL(t.Branding.LogoURL) {
		return ErrInvalidLogoURL
	}
	if !countryRegex.MatchString(t.Regional.Country) {
		return ErrInvalidCountry
	}
	if !currencyRegex.MatchString(t.Regional.Currency) {
		return ErrInvalidCurrency
	}
	if !isIANATimezone(t.Regional.Timezone) {
		return ErrInvalidTimezone
	}
	if t.Regional.DefaultLanguage != "en" && t.Regional.DefaultLanguage != "km" {
		return ErrInvalidLanguage
	}
	return nil
}

// isIANATimezone accepts only a named IANA zone. time.LoadLocation also takes "" (UTC) and "Local"
// (the server's own zone), which would tie a school's clock to the host it happens to run on.
func isIANATimezone(name string) bool {
	if name == "" || name == "Local" {
		return false
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

// isSafeLogoURL allows an empty logo, a same-origin path, or an https URL. The value is rendered into
// every page of the school, so other schemes (javascript:, data:) and protocol-relative URLs are out.
func isSafeLogoURL(raw string) bool {
	if raw == "" {
		return true
	}
	if strings.HasPrefix(raw, "/") {
		return !strings.HasPrefix(raw, "//") && !strings.Contains(raw, `\`)
	}
	parsed, err := url.Parse(raw)
	return err == nil && parsed.Scheme == "https" && parsed.Host != ""
}

// TimezoneOrEmpty returns the IANA time zone the school saved, or "" when it saved none or the saved
// value is not a named IANA zone, so a caller can apply its own fallback instead of the code default
// or a bad value. A school that saved UTC gets UTC.
func (t *SchoolTenant) TimezoneOrEmpty() string {
	if zone := strings.TrimSpace(t.SavedTimezone()); isIANATimezone(zone) {
		return zone
	}
	return ""
}

// DefaultCurrency is the currency used for a school that has not set one ("USD", the default the
// web money formatter also uses).
const DefaultCurrency = defaultCurrency

// CurrencyOrDefault returns the school's ISO 4217 currency, or DefaultCurrency when none is set.
func (t *SchoolTenant) CurrencyOrDefault() string {
	if currency := strings.TrimSpace(t.Regional.Currency); currency != "" {
		return currency
	}
	return DefaultCurrency
}
