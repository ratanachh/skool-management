package domain

import (
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"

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
	setTrimmed(&t.Regional.Country, update.Country)
	setTrimmed(&t.Regional.Currency, update.Currency)
	setTrimmed(&t.Regional.Timezone, update.Timezone)
	setTrimmed(&t.Regional.DefaultLanguage, update.DefaultLanguage)
	if update.RequireStaff2FA != nil {
		t.Policies.RequireStaff2FA = *update.RequireStaff2FA
	}
	if update.ParentSelfRegistration != nil {
		t.Policies.ParentSelfRegistration = *update.ParentSelfRegistration
	}
	if err := t.validateSettings(); err != nil {
		return &ValidationError{Err: err}
	}
	return nil
}

func (t *SchoolTenant) validateSettings() error {
	if err := t.Validate(); err != nil {
		return err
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
	if _, err := time.LoadLocation(t.Regional.Timezone); err != nil || t.Regional.Timezone == "" {
		return ErrInvalidTimezone
	}
	if t.Regional.DefaultLanguage != "en" && t.Regional.DefaultLanguage != "km" {
		return ErrInvalidLanguage
	}
	return nil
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
